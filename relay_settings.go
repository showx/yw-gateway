package main

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	defaultChatGPTOutputKiB = 256
	maxChatGPTOutputKiB     = 16 << 10 // same 16 MiB ceiling as explicit output byte limits
)

// Each setting has one row only while the console overrides config.yaml.
type relaySetting struct {
	ID     uint64 `gorm:"primaryKey;autoIncrement:false"`
	MaxMiB int    `gorm:"not null"`
}

type chatGPTOutputSetting struct {
	ID     uint64 `gorm:"primaryKey;autoIncrement:false"`
	MaxKiB int    `gorm:"not null"`
}

type relayLimits struct {
	saveMu       sync.Mutex
	responsesMiB atomic.Int32        // zero follows the startup configuration
	chatGPTKiB   atomic.Pointer[int] // nil follows config, zero explicitly disables clipping
}

type responsesLimitView struct {
	MaxMiB     int  `json:"max_mib"`
	ConfigMiB  int  `json:"config_mib"`
	Overridden bool `json:"overridden"`
}

func (a *App) responsesBodyLimit() responsesLimitView {
	configured := a.cfg.ResponsesMaxMiB
	if configured == 0 {
		configured = defaultBodyMiB
	}
	value := int(a.relayLimits.responsesMiB.Load())
	if value == 0 {
		return responsesLimitView{MaxMiB: configured, ConfigMiB: configured}
	}
	return responsesLimitView{MaxMiB: value, ConfigMiB: configured, Overridden: true}
}

type chatGPTOutputLimitView struct {
	MaxKiB     int  `json:"max_kib"`
	ConfigKiB  int  `json:"config_kib"`
	Overridden bool `json:"overridden"`
}

func (a *App) chatGPTOutputLimit() chatGPTOutputLimitView {
	value := a.cfg.ChatGPTOutputKiB
	override := a.relayLimits.chatGPTKiB.Load()
	if override != nil {
		value = *override
	}
	return chatGPTOutputLimitView{MaxKiB: value, ConfigKiB: a.cfg.ChatGPTOutputKiB, Overridden: override != nil}
}

func (a *App) loadRelaySetting() error {
	var setting relaySetting
	if err := a.db.Where("id = 1").Limit(1).Find(&setting).Error; err != nil {
		return err
	}
	if setting.ID != 0 && (setting.MaxMiB < 1 || setting.MaxMiB > maxResponsesMiB) {
		return errors.New("请求体上限超出允许范围")
	}
	var output chatGPTOutputSetting
	if err := a.db.Where("id = 1").Limit(1).Find(&output).Error; err != nil {
		return err
	}
	if output.MaxKiB < 0 || output.MaxKiB > maxChatGPTOutputKiB {
		return errors.New("ChatGPT 默认回复上限超出允许范围")
	}
	a.relayLimits.responsesMiB.Store(int32(setting.MaxMiB))
	if output.ID == 0 {
		a.relayLimits.chatGPTKiB.Store(nil)
	} else {
		a.relayLimits.chatGPTKiB.Store(&output.MaxKiB)
	}
	return nil
}

func (a *App) configureResponses(c *gin.Context) {
	var body struct {
		MaxMiB    *int `json:"max_mib"`
		UseConfig bool `json:"use_config"`
	}
	if !bind(c, &body) {
		return
	}
	value := 0
	switch {
	case body.UseConfig && body.MaxMiB == nil:
		// Clear the override, including on subsequent restarts.
	case !body.UseConfig && body.MaxMiB != nil && *body.MaxMiB >= 1 && *body.MaxMiB <= maxResponsesMiB:
		value = *body.MaxMiB
	default:
		fail(c, 400, fmt.Sprintf("请填写 1 至 %d 的整数，或选择使用配置文件", maxResponsesMiB))
		return
	}

	// Serialize the commit and publication. Readers never wait for MySQL.
	a.relayLimits.saveMu.Lock()
	defer a.relayLimits.saveMu.Unlock()
	if !a.saveRelaySetting(c, &relaySetting{ID: 1, MaxMiB: value}, body.UseConfig) {
		return
	}
	a.relayLimits.responsesMiB.Store(int32(value))
	c.JSON(200, a.responsesBodyLimit())
}

func (a *App) configureChatGPTOutput(c *gin.Context) {
	var body struct {
		MaxKiB    *int `json:"max_kib"`
		UseConfig bool `json:"use_config"`
	}
	if !bind(c, &body) {
		return
	}
	row := chatGPTOutputSetting{ID: 1}
	switch {
	case body.UseConfig && body.MaxKiB == nil:
		// Deleting the override is distinct from disabling the limit.
	case !body.UseConfig && body.MaxKiB != nil && *body.MaxKiB >= 0 && *body.MaxKiB <= maxChatGPTOutputKiB:
		row.MaxKiB = *body.MaxKiB
	default:
		fail(c, 400, fmt.Sprintf("请填写 0 至 %d 的整数，或选择使用配置文件", maxChatGPTOutputKiB))
		return
	}
	a.relayLimits.saveMu.Lock()
	defer a.relayLimits.saveMu.Unlock()
	if !a.saveRelaySetting(c, &row, body.UseConfig) {
		return
	}
	a.relayLimits.chatGPTKiB.Store(body.MaxKiB)
	c.JSON(200, a.chatGPTOutputLimit())
}

func (a *App) saveRelaySetting(c *gin.Context, row any, restore bool) bool {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Second)
	defer cancel()
	db := a.db.WithContext(ctx)
	if restore {
		return checked(c, db.Delete(row).Error)
	}
	return checked(c, db.Save(row).Error)
}
