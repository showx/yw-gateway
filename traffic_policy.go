package main

import (
	"errors"
	"math"

	"github.com/gin-gonic/gin"
)

// A nil employee RPM inherits this policy. Zero disables the RPM and alert
// checks individually. The per-account concurrency limit is always positive.
type trafficPolicy struct {
	ID                 uint64  `gorm:"primaryKey;autoIncrement:false" json:"-"`
	ChatGPTConcurrency int     `gorm:"column:chatgpt_concurrency;not null;default:2" json:"chatgpt_concurrency"`
	RPM                int     `gorm:"not null" json:"rpm"`
	TokenLimit         int64   `gorm:"not null" json:"token_limit"`
	CostLimit          float64 `gorm:"type:decimal(9,2);not null" json:"cost_limit"`
}

func (p trafficPolicy) valid() bool {
	return p.ChatGPTConcurrency >= 1 && p.ChatGPTConcurrency <= 512 &&
		p.RPM >= 0 && p.RPM <= 100000 &&
		p.TokenLimit >= 0 && p.TokenLimit <= 1_000_000_000 &&
		p.CostLimit >= 0 && p.CostLimit <= 1_000_000 &&
		math.Round(p.CostLimit*100)/100 == p.CostLimit
}

func (a *App) currentTrafficPolicy() trafficPolicy {
	if p := a.trafficPolicy.Load(); p != nil {
		return *p
	}
	return trafficPolicy{ID: 1, ChatGPTConcurrency: 2, RPM: 60, TokenLimit: 500_000, CostLimit: 5}
}

func (a *App) defaultRPM() int { return a.currentTrafficPolicy().RPM }

func (a *App) loadTrafficPolicy() error {
	var row trafficPolicy
	if err := a.db.Where("id = 1").Limit(1).Find(&row).Error; err != nil {
		return err
	}
	if row.ID == 0 {
		a.trafficPolicy.Store(nil)
	} else if !row.valid() {
		return errors.New("请求限制或用量告警阈值超出范围")
	} else {
		a.trafficPolicy.Store(&row)
	}
	return nil
}

func (a *App) configureTraffic(c *gin.Context) {
	var body struct {
		ChatGPTConcurrency *int     `json:"chatgpt_concurrency"`
		RPM                *int     `json:"rpm"`
		TokenLimit         *int64   `json:"token_limit"`
		CostLimit          *float64 `json:"cost_limit"`
	}
	if !bind(c, &body) {
		return
	}
	if body.RPM == nil || body.TokenLimit == nil || body.CostLimit == nil {
		fail(c, 400, "请填写每分钟请求上限、Token 和费用告警阈值")
		return
	}
	a.relayLimits.saveMu.Lock()
	defer a.relayLimits.saveMu.Unlock()
	// Older consoles omit the account limit. Preserve the latest saved value.
	p := a.currentTrafficPolicy()
	p.RPM, p.TokenLimit, p.CostLimit = *body.RPM, *body.TokenLimit, *body.CostLimit
	if body.ChatGPTConcurrency != nil {
		p.ChatGPTConcurrency = *body.ChatGPTConcurrency
	}
	if !p.valid() {
		fail(c, 400, "每个 ChatGPT 账号的并发上限为 1–512，每分钟请求数范围为 0–100000，Token 范围为 0–10 亿，费用范围为 0–100 万美元，最多两位小数")
		return
	}
	if !a.saveRelaySetting(c, &p, false) {
		return
	}
	a.trafficPolicy.Store(&p)
	c.JSON(200, p)
}
