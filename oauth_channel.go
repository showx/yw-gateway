package main

import (
	"context"
	"encoding/json"
	"errors"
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
	errProfileAccount   = errors.New("无法确认渠道登录状态，请检查本机 Codex CLI 和网络后重试")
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

func checkProfileAccount(p profileCaller) error {
	var current struct{ Account json.RawMessage }
	if p.Call("account/read", map[string]bool{"refreshToken": false}, &current) != nil {
		return errProfileAccount
	}
	if string(current.Account) == "null" {
		return errProfileSignedOut
	}
	var account struct{ Type string }
	if json.Unmarshal(current.Account, &account) != nil {
		return errProfileAccount
	}
	switch account.Type {
	case "chatgpt":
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
	if err = checkProfileAccount(p); err != nil {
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
	if err := checkProfileAccount(p); err != nil {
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

func (s *WindowState) recordProfileResult(ctx context.Context, sample Limits, err error) {
	if err != nil {
		s.Error, s.NeedsReauth = profileIssue(ctx, err)
		return
	}
	*s = WindowState{Limits: sample}
}

func (a *App) profileLimits(c *gin.Context, ch Channel) {
	id := c.Param("id")
	if _, busy := a.windowJobs.LoadOrStore(id, true); busy {
		fail(c, 429, "当前账号正在查询，请稍后刷新")
		return
	}
	defer a.windowJobs.Delete(id)
	ctx, cancel := context.WithTimeout(c.Request.Context(), 29*time.Second)
	defer cancel()
	started := time.Now().UTC()
	sample, err := profileSample(ctx, ch.ChatProfile)
	if c.Request.Context().Err() != nil {
		return
	}
	last, dbErr := a.updateProfileQuota(c.Request.Context(), ch.ID, ch.ChatProfile, func(s *WindowState) bool {
		// A notification may have arrived during a slow, failed read.
		if err != nil && s.UpdatedAt != nil && s.UpdatedAt.After(started) {
			return false
		}
		if err == nil && s.UpdatedAt != nil && sample.UpdatedAt != nil && s.UpdatedAt.After(*sample.UpdatedAt) {
			return false
		}
		s.recordProfileResult(ctx, sample, err)
		return true
	})
	if errors.Is(dbErr, gorm.ErrRecordNotFound) {
		fail(c, 409, "渠道授权已更改，请刷新页面")
		return
	}
	if checked(c, dbErr) {
		c.JSON(200, last)
	}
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

// Notifications are optional and can arrive out of order across concurrent
// requests. Never advance timestamps for windows not present in an update.
func (a *App) observeProfileQuota(r Route, sample Limits) {
	if r.ChannelID == 0 || r.ChatProfile == "" || !sample.valid() || sample.UpdatedAt == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	_, _ = a.updateProfileQuota(ctx, r.ChannelID, r.ChatProfile, func(s *WindowState) bool {
		if s.NeedsReauth || (s.UpdatedAt != nil && !sample.UpdatedAt.After(*s.UpdatedAt)) ||
			(s.Five != nil && sample.Five == nil) || (s.Seven != nil && sample.Seven == nil) {
			return false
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
	})
}
