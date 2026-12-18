package main

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/gin-gonic/gin"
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
		return "上游未提供 5 小时或 7 天用量，请确认当前套餐是否支持", false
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
	last := ch.windowView()
	sample, err := profileSample(ctx, ch.ChatProfile)
	if c.Request.Context().Err() != nil {
		return
	}
	last.recordProfileResult(ctx, sample, err)
	b, err := json.Marshal(last.WindowState)
	if !checked(c, err) {
		return
	}
	const match = "id = ? AND auth_type = 'chatgpt' AND chat_profile = ?"
	res := a.db.Model(&Channel{}).Where(match, ch.ID, ch.ChatProfile).Update("window_data", string(b))
	if !checked(c, res.Error) {
		return
	}
	if res.RowsAffected == 0 {
		// MySQL reports no changed rows for identical repeated failures.
		var n int64
		if !checked(c, a.db.Model(&Channel{}).Where(match, ch.ID, ch.ChatProfile).Count(&n).Error) {
			return
		}
		if n == 0 {
			fail(c, 409, "渠道授权已更改，请刷新页面")
			return
		}
	}
	c.JSON(200, last)
}
