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
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

const transcriptDays = 7

type transcriptTypes []string

var allTranscriptTypes = transcriptTypes{
	"user", "assistant", "history", "instructions", "tool_call", "tool", "code", "image", "video",
}

func (types transcriptTypes) has(name string) bool {
	return slices.Contains(types.withDefaults(), name)
}

func (types transcriptTypes) valid() bool {
	hasMessages := false
	for i, name := range types {
		if !allTranscriptTypes.has(name) || types[:i].has(name) {
			return false
		}
		// Code and media modify the selected messages.
		if name != "code" && name != "image" && name != "video" {
			hasMessages = true
		}
	}
	return hasMessages
}

// New installations and settings saved before type selection have no list.
func (types transcriptTypes) withDefaults() transcriptTypes {
	if types == nil {
		return allTranscriptTypes
	}
	return types
}

// Keep the opt-in and ciphertext out of Call, list queries, CSV and backups.
type transcriptSetting struct {
	ID      uint64          `gorm:"primaryKey;autoIncrement:false"`
	Enabled bool            `gorm:"not null;default:false"`
	Types   transcriptTypes `gorm:"serializer:json;type:json"`
}

type transcriptRecord struct {
	RequestID string    `gorm:"primaryKey;size:64" json:"-"`
	ExpiresAt time.Time `gorm:"index;not null" json:"-"`
	Payload   []byte    `gorm:"type:mediumblob;not null" json:"-"`
}

// Each setting change invalidates requests started under the previous policy.
// Published type lists are immutable so in-flight requests keep their snapshot.
type transcriptControl struct {
	mu         sync.RWMutex
	enabled    bool
	types      transcriptTypes
	generation uint64
}

func (s *transcriptControl) snapshot() (uint64, transcriptTypes) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.enabled {
		return 0, s.types.withDefaults()
	}
	return s.generation, s.types.withDefaults()
}

func (s *transcriptControl) current() uint64 {
	generation, _ := s.snapshot()
	return generation
}

func (a *App) loadTranscriptSetting() error {
	var setting transcriptSetting
	if err := a.db.Where("id = 1").Limit(1).Find(&setting).Error; err != nil {
		return err
	}
	a.transcripts.types = setting.Types.withDefaults()
	if setting.Enabled {
		a.transcripts.enabled = true
		a.transcripts.generation = 1
	}
	return nil
}

func (a *App) transcriptSettings(c *gin.Context) {
	generation, types := a.transcripts.snapshot()
	c.JSON(200, gin.H{"enabled": generation != 0, "retention_days": transcriptDays, "types": types})
}

func (a *App) configureTranscripts(c *gin.Context) {
	var body struct {
		Enabled *bool           `json:"enabled"`
		Types   json.RawMessage `json:"types"`
	}
	if !bind(c, &body) {
		return
	}
	if body.Enabled == nil && body.Types == nil {
		fail(c, 400, "请指定对话记录开关或记录类型")
		return
	}
	var types transcriptTypes
	if body.Types != nil && (json.Unmarshal(body.Types, &types) != nil || !types.valid()) {
		fail(c, 400, "请至少选择一种消息类型，不能包含未知或重复的记录类型")
		return
	}
	s := &a.transcripts
	s.mu.Lock()
	defer s.mu.Unlock()
	next := transcriptSetting{ID: 1, Enabled: s.enabled, Types: s.types.withDefaults()}
	if body.Enabled != nil {
		next.Enabled = *body.Enabled
	}
	if types != nil {
		next.Types = types
	}
	enabledChanged := next.Enabled != s.enabled
	if enabledChanged || !slices.Equal(next.Types, s.types.withDefaults()) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Second)
		defer cancel()
		if !checked(c, a.db.WithContext(ctx).Save(&next).Error) {
			return
		}
		s.generation++
		s.enabled, s.types = next.Enabled, next.Types
	}
	change := "types"
	if enabledChanged || types == nil {
		change = "disable"
		if s.enabled {
			change = "enable"
		}
	}
	c.Set("audit.change", change)
	c.JSON(200, gin.H{"enabled": next.Enabled, "retention_days": transcriptDays, "types": next.Types})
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
		text = generatedURL.ReplaceAllLiteralString(text, "[图片链接已隐藏]")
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
func (a *App) cleanExpiredData(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Minute)
	defer ticker.Stop()
	for {
		if err := a.deleteExpiredTranscripts(ctx); err != nil && ctx.Err() == nil {
			log.Print("过期对话记录清理失败，将在下次重试")
		}
		if err := a.deleteExpiredAlerts(ctx); err != nil && ctx.Err() == nil {
			log.Print("过期用量告警清理失败，将在下次重试")
		}
		if err := a.db.WithContext(ctx).Where("expires_at <= ?", a.db.NowFunc()).Delete(&portalSession{}).Error; err != nil && ctx.Err() == nil {
			log.Print("过期登录会话清理失败，将在下次重试")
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
