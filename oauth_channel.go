package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type profileCaller interface {
	Call(string, any, any) error
}

var (
	errProfileSignedOut = errors.New("该渠道未登录 ChatGPT，请重新授权")
	errProfileRejected  = errors.New("ChatGPT 渠道授权失效，请重新授权")
	errProfileAccount   = errors.New("无法确认渠道登录状态，请检查本机 Codex CLI 和网络后重试")
	errProfileMismatch  = errors.New("当前登录账号与渠道不一致，请核对渠道并重新授权")
	errProfileQuery     = errors.New("用量查询失败，请检查网络后重试")
)

// Return only known messages. Unexpected CLI failures must not be stored or
// reported as an expired login, even if the error mentions authentication.
func profileIssue(ctx context.Context, err error) (string, bool) {
	switch {
	case ctx.Err() == context.DeadlineExceeded || errors.Is(err, context.DeadlineExceeded):
		return "查询超时，请检查网络后重试", false
	case errors.Is(err, errMissingProfile):
		return errMissingProfile.Error(), true
	case errors.Is(err, errProfileSignedOut):
		return errProfileSignedOut.Error(), true
	case errors.Is(err, errProfileRejected):
		return errProfileRejected.Error(), true
	case errors.Is(err, errProfileMismatch):
		return errProfileMismatch.Error(), true
	case errors.Is(err, errProfileAccount):
		return errProfileAccount.Error(), false
	case errors.Is(err, errProfileQuery):
		return errProfileQuery.Error(), false
	case errors.Is(err, errMissingWindows):
		return "上游未提供用量窗口、点数或重置次数，请确认当前套餐是否支持", false
	default:
		return "本机 Codex CLI 不可用，请检查安装、版本和目录权限", false
	}
}

func checkProfileAccount(p profileCaller, expectedEmail string) error {
	var current struct{ Account json.RawMessage }
	if p.Call("account/read", map[string]bool{"refreshToken": false}, &current) != nil {
		return errProfileAccount
	}
	return validateProfileAccount(current.Account, expectedEmail)
}

func validateProfileAccount(raw json.RawMessage, expectedEmail string) error {
	if string(raw) == "null" {
		return errProfileSignedOut
	}
	var account struct{ Type, Email string }
	if json.Unmarshal(raw, &account) != nil {
		return errProfileAccount
	}
	switch account.Type {
	case "chatgpt":
		if expectedEmail != "" && account.Email != expectedEmail {
			return errProfileMismatch
		}
		return nil
	case "apiKey", "amazonBedrock":
		return errProfileSignedOut
	default:
		return errProfileAccount
	}
}

func (a *App) profileModels(c *gin.Context, ch Channel) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Second)
	defer cancel()
	p, err := openCodex(ctx, ch.ChatProfile)
	if err != nil {
		msg, _ := profileIssue(ctx, err)
		fail(c, 502, msg)
		return
	}
	defer p.Close()
	if err = checkProfileAccount(p, ""); err != nil {
		msg, _ := profileIssue(ctx, err)
		fail(c, 502, msg)
		return
	}
	params := map[string]any{"limit": 100, "includeHidden": false}
	names := []string{}
	for i := 0; i < 20; i++ {
		var page struct {
			Data []struct {
				Model, ID string
				Hidden    bool
			}
			NextCursor string
		}
		if err = p.Call("model/list", params, &page); err != nil {
			fail(c, 502, "获取 ChatGPT 模型失败，请检查授权或网络")
			return
		}
		for _, m := range page.Data {
			name := m.Model
			if name == "" {
				name = m.ID
			}
			if !m.Hidden && modelName(name) {
				names = append(names, name)
			}
		}
		if page.NextCursor == "" {
			break
		}
		params["cursor"] = page.NextCursor
	}
	slices.Sort(names)
	c.JSON(200, gin.H{"models": slices.Compact(names)})
}

func profileSample(ctx context.Context, profile string) (Limits, error) {
	p, err := openCodex(ctx, profile)
	if err != nil {
		return Limits{}, err
	}
	defer p.Close()
	return readProfileSample(p)
}

func readProfileSample(p profileCaller) (Limits, error) {
	if err := checkProfileAccount(p, ""); err != nil {
		return Limits{}, err
	}
	return readVerifiedLimits(p)
}

func readVerifiedLimits(p profileCaller) (Limits, error) {
	var raw json.RawMessage
	if p.Call("account/rateLimits/read", nil, &raw) != nil {
		return Limits{}, errProfileQuery
	}
	sample, err := parseCodex(raw, time.Now().UTC())
	if err != nil && !errors.Is(err, errMissingWindows) {
		return Limits{}, errProfileQuery
	}
	return sample, err
}

func (s *WindowState) recordProfileResult(ctx context.Context, sample Limits, err error) bool {
	if err != nil {
		msg, reauth := profileIssue(ctx, err)
		// An inconclusive refresh cannot disprove an earlier confirmed failure.
		if s.NeedsReauth && !reauth {
			return false
		}
		s.Error, s.NeedsReauth = msg, reauth
		return true
	}
	*s = WindowState{Limits: sample}
	return true
}

// Manual reads, scheduled reads and reset confirmations share one channel lock.
func (a *App) tryChannelWindow(id uint64) (func(), bool) {
	key := fmt.Sprintf("ch-%d", id)
	if _, busy := a.windowJobs.LoadOrStore(key, true); busy {
		return nil, false
	}
	return func() { a.windowJobs.Delete(key) }, true
}

func (a *App) profileLimits(c *gin.Context, ch Channel) {
	release, ok := a.tryChannelWindow(ch.ID)
	if !ok {
		fail(c, 429, "当前账号正在查询，请稍后刷新")
		return
	}
	defer release()
	last, err := a.refreshProfileQuota(c.Request.Context(), ch, profileSample)
	if c.Request.Context().Err() != nil {
		return
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, 409, "渠道授权已更改，请刷新页面")
		return
	}
	if checked(c, err) {
		c.JSON(200, last)
	}
}

type profileSampler func(context.Context, string) (Limits, error)

func (a *App) refreshProfileQuota(parent context.Context, ch Channel, read profileSampler) (WindowView, error) {
	ctx, cancel := context.WithTimeout(parent, 29*time.Second)
	defer cancel()
	started := time.Now().UTC()
	sample, err := read(ctx, ch.ChatProfile)
	if parent.Err() != nil {
		return WindowView{}, parent.Err()
	}
	return a.updateProfileQuota(parent, ch.ID, ch.ChatProfile, func(s *WindowState) bool {
		// A notification may have arrived during a slow, failed read.
		if s.AuthCheckedAt != nil && !started.After(*s.AuthCheckedAt) {
			return false
		}
		if err != nil && s.UpdatedAt != nil && s.UpdatedAt.After(started) {
			return false
		}
		if err == nil && s.UpdatedAt != nil && sample.UpdatedAt != nil && s.UpdatedAt.After(*sample.UpdatedAt) {
			return false
		}
		if !s.recordProfileResult(ctx, sample, err) {
			return false
		}
		if err == nil || s.NeedsReauth {
			s.AuthCheckedAt = &started
		}
		return true
	})
}

// Serialize only the cache write, never the CLI call. Matching the isolated
// profile inside the lock prevents late replies updating a replacement grant.
func (a *App) updateProfileQuota(ctx context.Context, id uint64, profile string, change func(*WindowState) bool) (WindowView, error) {
	var view WindowView
	err := a.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var ch Channel
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id", "name", "window_data").
			Where("id = ? AND auth_type = 'chatgpt' AND chat_profile = ?", id, profile).First(&ch).Error; err != nil {
			return err
		}
		view = ch.windowView()
		if !change(&view.WindowState) {
			return nil
		}
		raw, err := json.Marshal(view.WindowState)
		if err != nil {
			return err
		}
		return tx.Model(&ch).Update("window_data", string(raw)).Error
	})
	return view, err
}

// A nonzero start means we actually contacted Codex, not just served a
// cached image or rejected the employee's request before forwarding.
type profileObservation struct {
	started time.Time
	failure string
}

func (o *profileObservation) reject(ctx context.Context, err error) {
	if ctx.Err() == nil {
		if msg, reauth := profileIssue(ctx, err); reauth {
			o.failure = msg
		}
	}
}

// A passive quota notification by itself says nothing about login health.
func (a *App) observeProfileQuota(r Route, sample Limits) {
	a.observeProfileUsage(Usage{Route: r, quota: &sample})
}

func (a *App) observeProfileUsage(u Usage) {
	r := u.Route
	if r.ChannelID == 0 || r.ChatProfile == "" || (!u.hasProfileResult() && (u.quota == nil || !u.quota.valid() || u.quota.UpdatedAt == nil)) {
		return
	}
	timeout := 500 * time.Millisecond
	if u.profile.failure != "" {
		timeout = 2 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	_, err := a.updateProfileQuota(ctx, r.ChannelID, r.ChatProfile, func(s *WindowState) bool {
		return s.mergeProfileUsage(u)
	})
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) && u.profile.failure != "" {
		log.Printf("渠道 #%d 的 ChatGPT 重新授权提醒保存失败，请查询该渠道用量", r.ChannelID)
	}
}

func (u *Usage) hasProfileResult() bool {
	return !u.profile.started.IsZero() && (u.profile.failure != "" || u.Status == 200)
}

func (s *WindowState) mergeProfileUsage(u Usage) bool {
	changed := false
	if u.hasProfileResult() {
		// Order by start, not completion: an older long stream must not
		// dismiss a newer sign-out, or restore it after a successful call.
		if s.AuthCheckedAt != nil && !u.profile.started.After(*s.AuthCheckedAt) {
			return false
		}
		s.AuthCheckedAt = &u.profile.started
		if u.profile.failure != "" || s.NeedsReauth {
			s.NeedsReauth, s.Error = u.profile.failure != "", u.profile.failure
		}
		changed = true
	}
	if s.NeedsReauth || u.quota == nil || !u.quota.valid() || u.quota.UpdatedAt == nil {
		return changed
	}
	// Never advance timestamps for windows not present in an update.
	sample := *u.quota
	if (s.UpdatedAt != nil && !sample.UpdatedAt.After(*s.UpdatedAt)) ||
		(s.Five != nil && sample.Five == nil) || (s.Seven != nil && sample.Seven == nil) {
		return changed
	}
	s.PreviousCredits = s.Credits != "" && sample.Credits == ""
	s.PreviousResets = s.Resets != nil && sample.Resets == nil
	if s.PreviousCredits {
		sample.Credits = s.Credits
	}
	if s.PreviousResets {
		sample.Resets = s.Resets
	}
	if sample.Plan == "" {
		sample.Plan = s.Plan
	}
	s.Limits, s.Error = sample, ""
	return true
}
