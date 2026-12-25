package main

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type resetSession interface {
	profileCaller
	Close()
}

// Bind confirmation to the account and exact quota sample shown in the dialog.
type resetConfirmation struct {
	Confirm   bool      `json:"confirm"`
	UpdatedAt time.Time `json:"updated_at"`
	Resets    int       `json:"resets"`
	Email     string    `json:"email"`
	Name      string    `json:"name"`
}

func (r resetConfirmation) matches(s WindowState, now time.Time) bool {
	return s.UpdatedAt != nil && s.UpdatedAt.Equal(r.UpdatedAt) &&
		!s.UpdatedAt.After(now) && now.Sub(*s.UpdatedAt) <= 15*time.Minute &&
		s.Error == "" && !s.NeedsReauth && !s.PreviousResets &&
		s.Resets != nil && *s.Resets == r.Resets && r.Resets > 0
}

const (
	resetStale       = "渠道账号或用量已变化，请刷新页面并重新核对"
	resetUnconfirmed = "重置结果未确认，请先查询用量并核对该账号的重置记录，勿重复使用"
	resetPending     = "正在核对重置结果，请勿重复使用。若长时间未更新，请查询用量并核对重置记录"
)

func (a *App) useChannelReset(c *gin.Context) {
	a.channelReset(c, func(ctx context.Context, profile string) (resetSession, error) {
		return openCodex(ctx, profile)
	})
}

func (a *App) channelReset(c *gin.Context, open func(context.Context, string) (resetSession, error)) {
	id := idParam(c)
	var req resetConfirmation
	if id == 0 || !bind(c, &req) {
		return
	}
	if !req.Confirm || req.Resets < 1 || req.UpdatedAt.IsZero() || req.Name == "" || strings.TrimSpace(req.Email) == "" {
		fail(c, 400, "请核对渠道、账号和可用次数，并确认使用一张重置卡")
		return
	}
	release, ok := a.tryChannelWindow(id)
	if !ok {
		fail(c, 429, "渠道正在查询或重置，请等待完成后核对用量")
		return
	}
	defer release()
	ctx := c.Request.Context()
	var ch Channel
	if !checked(c, a.db.WithContext(ctx).Omit("Secret").First(&ch, id).Error) {
		return
	}
	if ch.AuthType != "chatgpt" || ch.ChatProfile == "" {
		fail(c, 409, "仅已授权的 ChatGPT 渠道可以使用重置卡")
		return
	}
	if req.Name != ch.Name || req.Email != ch.Email || !req.matches(cachedWindowState(ch.WindowData), time.Now()) {
		fail(c, 409, resetStale)
		return
	}
	// The same account can be authorized on multiple channels.
	accountJob := "reset-" + digest(strings.ToLower(ch.Email))
	if _, busy := a.windowJobs.LoadOrStore(accountJob, true); busy {
		fail(c, 429, "该账号正在重置，请等待完成后核对用量")
		return
	}
	defer a.windowJobs.Delete(accountJob)

	// A browser disconnect after submission must not cancel the result read.
	// Before submission we still check the request context and current grant.
	rpcCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 50*time.Second)
	defer cancel()
	started := time.Now().UTC()
	p, err := open(rpcCtx, ch.ChatProfile)
	var live Limits
	if err == nil {
		defer p.Close()
		err = checkProfileAccount(p, ch.Email)
		if err == nil {
			live, err = readVerifiedLimits(p)
		}
	}
	if err != nil {
		msg, reauth := profileIssue(rpcCtx, err)
		_, _ = a.updateProfileQuota(ctx, id, ch.ChatProfile, func(s *WindowState) bool {
			if !req.matches(*s, time.Now()) || s.AuthCheckedAt != nil && !started.After(*s.AuthCheckedAt) {
				return false
			}
			if reauth {
				s.AuthCheckedAt = &started
			}
			s.Error, s.NeedsReauth = msg, reauth
			return true
		})
		fail(c, 502, msg)
		return
	}

	// Claim this snapshot once, before the irreversible call. The row lock
	// covers only the cache change. A late reply cannot follow a new login.
	claimed := false
	_, err = a.updateProfileQuota(ctx, id, ch.ChatProfile, func(s *WindowState) bool {
		if !req.matches(*s, time.Now()) {
			return false
		}
		if s.AuthCheckedAt == nil || started.After(*s.AuthCheckedAt) {
			s.AuthCheckedAt = &started
		}
		*s = WindowState{Limits: live, AuthCheckedAt: s.AuthCheckedAt}
		if live.Resets != nil && *live.Resets == req.Resets && ctx.Err() == nil && rpcCtx.Err() == nil {
			s.PreviousResets, s.Error = true, resetPending
			claimed = true
		}
		return true
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, 409, resetStale)
		return
	}
	if !checked(c, err) {
		return
	}
	if !claimed {
		if live.Resets != nil && *live.Resets == 0 {
			c.Set("audit.change", "reset_empty")
			fail(c, 409, "该账号已无可用重置卡，请查询最新用量")
			return
		}
		fail(c, 409, resetStale)
		return
	}
	if ctx.Err() != nil || rpcCtx.Err() != nil {
		fail(c, 408, "操作已取消，请重新查询用量")
		return
	}
	a.redeemReset(c, p, ch, req.Resets)
}

// A confirmed snapshot can be claimed only once. The server chooses the
// next eligible card. Never retry a timeout with a fresh idempotency key.
func consumeReset(p profileCaller) (outcome, change, msg string) {
	uuid := requestUUID()
	var result struct{ Outcome string }
	err := p.Call("account/rateLimitResetCredit/consume", map[string]string{"idempotencyKey": uuid}, &result)
	if err != nil {
		result.Outcome = ""
	}
	switch result.Outcome {
	case "reset":
		return result.Outcome, "reset_used", ""
	case "alreadyRedeemed":
		return result.Outcome, "reset_duplicate", ""
	case "noCredit":
		return result.Outcome, "reset_empty", "该账号没有可用重置卡，请查询最新用量"
	case "nothingToReset":
		return result.Outcome, "reset_ineligible", "当前没有符合重置条件的额度，未消耗重置卡"
	default:
		return "", "reset_unknown", resetUnconfirmed
	}
}

// A failed refresh must never turn a completed redemption into a failure.
func (a *App) redeemReset(c *gin.Context, p profileCaller, ch Channel, before int) {
	outcome, change, msg := consumeReset(p)
	c.Set("audit.change", change)
	var sample Limits
	var err error
	if change != "reset_unknown" {
		sample, err = readVerifiedLimits(p)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	view, saveErr := a.updateProfileQuota(ctx, ch.ID, ch.ChatProfile, func(s *WindowState) bool {
		// A concurrent relay may have discovered a sign-out after preflight.
		if s.NeedsReauth {
			return false
		}
		if change == "reset_unknown" {
			s.PreviousResets, s.Error = true, resetUnconfirmed
			return true
		}
		if err != nil {
			s.PreviousResets, s.Error = true, "重置后用量未更新，请查询最新用量"
			return true
		}
		if s.UpdatedAt != nil && s.UpdatedAt.After(*sample.UpdatedAt) {
			return false
		}
		*s = WindowState{Limits: sample, AuthCheckedAt: s.AuthCheckedAt}
		if (msg == "" && (sample.Resets == nil || *sample.Resets >= before)) ||
			(change == "reset_empty" && sample.Resets != nil && *sample.Resets > 0) {
			s.PreviousResets, s.Error = true, "重置次数尚未更新，请稍后查询，勿重复使用"
		}
		return true
	})
	if change == "reset_unknown" {
		fail(c, 502, msg)
		return
	}
	if msg != "" {
		fail(c, 409, msg)
		return
	}
	reply := gin.H{"outcome": outcome}
	if saveErr != nil {
		reply["warning"] = "未能保存最新用量，请刷新页面并核对账号，勿重复使用"
	} else {
		reply["window"] = view
		if view.Error != "" || view.PreviousResets {
			reply["warning"] = "用量尚未同步，请稍后查询，勿重复使用"
		}
	}
	c.JSON(200, reply)
}
