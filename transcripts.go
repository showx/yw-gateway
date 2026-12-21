package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

const transcriptDays = 7

// Keep the opt-in and ciphertext out of Call, list queries, CSV and backups.
type transcriptSetting struct {
	ID      uint64 `gorm:"primaryKey;autoIncrement:false"`
	Enabled bool   `gorm:"not null;default:false"`
}

type transcriptRecord struct {
	RequestID string    `gorm:"primaryKey;size:64" json:"-"`
	ExpiresAt time.Time `gorm:"index;not null" json:"-"`
	Payload   []byte    `gorm:"type:mediumblob;not null" json:"-"`
}

// Only one gateway holds the MySQL instance lock. Each opt-in gets a fresh
// generation so a request spanning disable/re-enable cannot be saved later.
type transcriptControl struct {
	mu         sync.RWMutex
	enabled    bool
	generation uint64
}

func (s *transcriptControl) current() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.enabled {
		return 0
	}
	return s.generation
}

func (a *App) loadTranscriptSetting() error {
	var setting transcriptSetting
	if err := a.db.Where("id = 1").Limit(1).Find(&setting).Error; err != nil {
		return err
	}
	if setting.Enabled {
		a.transcripts.enabled = true
		a.transcripts.generation = 1
	}
	return nil
}

func (a *App) transcriptSettings(c *gin.Context) {
	c.JSON(200, gin.H{"enabled": a.transcripts.current() != 0, "retention_days": transcriptDays})
}

func (a *App) configureTranscripts(c *gin.Context) {
	var body struct {
		Enabled *bool `json:"enabled" binding:"required"`
	}
	if !bind(c, &body) {
		return
	}
	s := &a.transcripts
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.enabled != *body.Enabled {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Second)
		defer cancel()
		if !checked(c, a.db.WithContext(ctx).Save(&transcriptSetting{ID: 1, Enabled: *body.Enabled}).Error) {
			return
		}
		s.generation++
		s.enabled = *body.Enabled
	}
	change := "disable"
	if s.enabled {
		change = "enable"
	}
	c.Set("audit.change", change)
	c.JSON(200, gin.H{"enabled": s.enabled, "retention_days": transcriptDays})
}

// Apply redaction to assembled messages, including credentials split over SSE
// chunks. Arbitrary text and tool results may still contain sensitive data.
var transcriptSecret = regexp.MustCompile(`(?i)\b(?:sk-[a-z0-9_-]{12,}|bearer[ \t]+[^\s"',;]+|(?:api[_-]?key|access[_-]?token|refresh[_-]?token|password|client_secret)["']?\s*[:=]\s*["']?[^\s"'&,;}]+)`)

func redactTranscript(messages []transcriptMessage, secrets []string) {
	for i, m := range messages {
		text := m.Text
		for _, key := range secrets {
			if key != "" {
				text = strings.ReplaceAll(text, key, "*")
			}
		}
		messages[i].Text = transcriptSecret.ReplaceAllLiteralString(text, "[已隐藏]")
	}
}

// Binding the request and deadline prevents a copied blob from being read
// under a different call or with a later expiry.
func (r *transcriptRecord) associatedData() []byte {
	return []byte("yw-transcript-v1/" + r.RequestID + "/" + strconv.FormatInt(r.ExpiresAt.Unix(), 10))
}

func (a *App) encodeTranscript(r *transcriptRecord, t *callTranscript) error {
	var buf bytes.Buffer
	w, err := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	if err != nil {
		return err
	}
	if err = json.NewEncoder(w).Encode(t); err != nil {
		return err
	}
	if err = w.Close(); err != nil {
		return err
	}
	nonce := random(a.box.NonceSize())
	r.Payload = a.box.Seal(nonce, nonce, buf.Bytes(), r.associatedData())
	return nil
}

func (a *App) decodeTranscript(r *transcriptRecord, t *callTranscript) error {
	n := a.box.NonceSize()
	if len(r.Payload) < n {
		return errors.New("对话记录格式无效")
	}
	data, err := a.box.Open(nil, r.Payload[:n], r.Payload[n:], r.associatedData())
	if err != nil {
		return err
	}
	reader, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return err
	}
	defer reader.Close()
	// Includes room for JSON escaping of the two 256 KiB text budgets.
	plain, err := io.ReadAll(io.LimitReader(reader, 4<<20))
	if err != nil {
		return err
	}
	return json.Unmarshal(plain, t)
}

// Billing and the response are independent of optional transcript storage.
func (a *App) saveTranscript(id string, generation uint64, t *callTranscript, secrets ...string) {
	if t == nil || generation == 0 || generation != a.transcripts.current() {
		return
	}
	t.finalize()
	if len(t.Input) == 0 && len(t.Output) == 0 {
		return
	}
	redactTranscript(t.Input, secrets)
	redactTranscript(t.Output, secrets)
	record := transcriptRecord{RequestID: id, ExpiresAt: a.db.NowFunc().Truncate(time.Second).AddDate(0, 0, transcriptDays)}
	if err := a.encodeTranscript(&record, t); err != nil {
		log.Printf("请求 %s 对话记录编码失败", id)
		return
	}
	s := &a.transcripts
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.enabled || generation != s.generation {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if a.db.WithContext(ctx).Create(&record).Error != nil {
		log.Printf("请求 %s 对话记录保存失败", id)
	}
}

func (a *App) viewTranscript(c *gin.Context) {
	id := idParam(c)
	if id == 0 {
		return
	}
	var record transcriptRecord
	db := a.db.WithContext(c.Request.Context())
	q := db.Joins("JOIN calls ON calls.request_id = transcript_records.request_id").
		Where("calls.id = ? AND transcript_records.expires_at > ?", id, db.NowFunc()).
		Limit(1).Find(&record)
	if !checked(c, q.Error) {
		return
	}
	if q.RowsAffected == 0 {
		c.JSON(200, gin.H{"available": false})
		return
	}
	var t callTranscript
	if err := a.decodeTranscript(&record, &t); err != nil {
		fail(c, 500, "对话记录无法解密或已损坏")
		return
	}
	c.JSON(200, gin.H{
		"available": true, "expires_at": record.ExpiresAt,
		"input": t.Input, "output": t.Output,
		"input_truncated": t.InputTruncated, "output_truncated": t.OutputTruncated,
	})
}

// Enforce expiry on read even if the gateway was offline during cleanup.
func (a *App) cleanTranscripts(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Minute)
	defer ticker.Stop()
	for {
		if err := a.deleteExpiredTranscripts(ctx); err != nil && ctx.Err() == nil {
			log.Print("过期对话记录清理失败，将在下次重试")
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			return
		}
	}
}

func (a *App) deleteExpiredTranscripts(ctx context.Context) error {
	db := a.db.WithContext(ctx)
	now := db.NowFunc()
	for {
		q := db.Exec("DELETE FROM transcript_records WHERE expires_at <= ? LIMIT 100", now)
		if q.Error != nil || q.RowsAffected < 100 {
			return q.Error
		}
	}
}
