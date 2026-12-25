package main

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type channelQuotaSetting struct {
	ID      uint64 `gorm:"primaryKey;autoIncrement:false" json:"-"`
	Enabled bool   `gorm:"not null" json:"enabled"`
}

type channelQuotaSchedule struct {
	mu      sync.Mutex
	enabled bool
	cancel  context.CancelFunc
}

func (s *channelQuotaSchedule) setEnabled(enabled bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.enabled == enabled {
		return
	}
	s.enabled = enabled
	if s.cancel != nil {
		s.cancel() // interrupt both the current batch and the wait for the next one
	}
}

func (a *App) loadChannelQuotaSetting() error {
	var row channelQuotaSetting
	if err := a.db.Where("id = 1").Limit(1).Find(&row).Error; err != nil {
		return err
	}
	// New installations and upgrades without an explicit preference start enabled.
	a.quotaRefresh.setEnabled(row.ID == 0 || row.Enabled)
	return nil
}

func (a *App) channelQuotaSettings(c *gin.Context) {
	a.quotaRefresh.mu.Lock()
	enabled := a.quotaRefresh.enabled
	a.quotaRefresh.mu.Unlock()
	c.JSON(200, channelQuotaSetting{Enabled: enabled})
}

func (a *App) configureChannelQuota(c *gin.Context) {
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if !bind(c, &req) {
		return
	}
	if req.Enabled == nil {
		fail(c, 400, "请选择是否自动刷新渠道用量")
		return
	}
	row := channelQuotaSetting{ID: 1, Enabled: *req.Enabled}
	a.relayLimits.saveMu.Lock()
	defer a.relayLimits.saveMu.Unlock()
	if !a.saveRelaySetting(c, &row, false) {
		return
	}
	a.quotaRefresh.setEnabled(row.Enabled)
	if row.Enabled {
		c.Set("audit.change", "enable")
	} else {
		c.Set("audit.change", "disable")
	}
	c.JSON(200, row)
}

// Run immediately at startup or on enable. A slow batch cannot overlap the
// next one. While disabled the only wakeups are a setting change or shutdown.
func (s *channelQuotaSchedule) run(ctx context.Context, refresh func(context.Context)) {
	for ctx.Err() == nil {
		round, cancel := context.WithCancel(ctx)
		s.mu.Lock()
		s.cancel = cancel
		enabled := s.enabled
		s.mu.Unlock()

		var next <-chan time.Time
		if enabled {
			next = time.After(3 * time.Minute)
			refresh(round)
		}
		select {
		case <-round.Done():
		case <-next:
		}
		cancel()
	}
}

const scheduledChannels = "enabled = true AND auth_type = 'chatgpt' AND chat_profile <> ''"

func (a *App) refreshChannelQuotas(ctx context.Context, read profileSampler) {
	var ids []uint64
	if err := a.db.WithContext(ctx).Model(&Channel{}).Where(scheduledChannels).Order("id").Pluck("id", &ids).Error; err != nil {
		if ctx.Err() == nil {
			log.Print("自动刷新用量时无法读取渠道列表，下一轮将重试")
		}
		return
	}
	// Limit simultaneous Codex processes even for a large channel list.
	jobs := make(chan uint64)
	var workers sync.WaitGroup
	for range min(2, len(ids)) {
		workers.Go(func() {
			for id := range jobs {
				err := a.refreshScheduledChannel(ctx, id, read)
				if err != nil && ctx.Err() == nil && !errors.Is(err, gorm.ErrRecordNotFound) {
					log.Printf("渠道 #%d 自动刷新用量时读写失败，下一轮将重试", id)
				}
			}
		})
	}
send:
	for _, id := range ids {
		select {
		case jobs <- id:
		case <-ctx.Done():
			break send
		}
	}
	close(jobs)
	workers.Wait()
}

func (a *App) refreshScheduledChannel(ctx context.Context, id uint64, read profileSampler) error {
	release, ok := a.tryChannelWindow(id)
	if !ok {
		return nil
	}
	defer release()
	// A channel can be disabled, unbound or reauthorized while queued.
	var ch Channel
	if err := a.db.WithContext(ctx).Select("id", "chat_profile", "window_data").
		Where(scheduledChannels).First(&ch, id).Error; err != nil {
		return err
	}
	if cachedWindowState(ch.WindowData).NeedsReauth {
		return nil
	}
	_, err := a.refreshProfileQuota(ctx, ch, read)
	return err
}
