package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

type loginState struct {
	ID        string    `json:"id"`
	Status    string    `json:"status"`
	AuthURL   string    `json:"auth_url,omitempty"`
	Email     string    `json:"email,omitempty"`
	Plan      string    `json:"plan,omitempty"`
	ExpiresAt time.Time `json:"expires_at"`
	Error     string    `json:"error,omitempty"`
}
type pendingLogin struct {
	state          loginState
	owner, profile string
	target         loginTarget
	authURL        string
	cancel         context.CancelFunc
	done           chan struct{}
	timer          *time.Timer
}

// An editor keeps only its random attempt ID across page reloads. A grant
// for adding a channel (zero) cannot be applied to an existing channel.
type loginTarget struct {
	ChannelID uint64 `json:"channel_id"`
	Attempt   string `json:"attempt"`
}

func (t loginTarget) valid() bool {
	if len(t.Attempt) != 32 {
		return false
	}
	_, err := hex.DecodeString(t.Attempt)
	return err == nil
}

type oauthManager struct {
	sync.Mutex
	jobs map[string]*pendingLogin
}

func loginOwner(c *gin.Context) string { v, _ := c.Cookie(cookie); return digest(v) }
func validLoginURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.User == nil && (u.Host == "auth.openai.com" || u.Host == "chatgpt.com")
}
func (m *oauthManager) drop(id, owner string) bool {
	m.Lock()
	j := m.jobs[id]
	if j == nil || owner != "" && j.owner != owner {
		m.Unlock()
		return false
	}
	delete(m.jobs, id)
	if j.timer != nil {
		j.timer.Stop()
	}
	m.Unlock()
	j.cancel()
	<-j.done
	discardProfile(j.profile)
	return true
}
func (m *oauthManager) cancelAll(owner string) {
	m.Lock()
	ids := []string{}
	for id, j := range m.jobs {
		if owner == "" || owner == j.owner {
			ids = append(ids, id)
		}
	}
	m.Unlock()
	for _, id := range ids {
		m.drop(id, owner)
	}
}
func (a *App) beginLogin(c *gin.Context) {
	var target loginTarget
	if !bind(c, &target) {
		return
	}
	if target.Attempt != "" && !target.valid() {
		fail(c, 400, "授权标识无效，请重新发起授权")
		return
	}
	m := &a.oauth
	m.Lock()
	if m.jobs == nil {
		m.jobs = make(map[string]*pendingLogin)
	}
	for _, j := range m.jobs {
		if j.state.Status == "waiting" || (target.Attempt != "" && j.target == target && j.owner == loginOwner(c)) {
			m.Unlock()
			fail(c, 409, "已有授权进行中，请在原标签页重新打开对应渠道，完成或取消授权")
			return
		}
	}
	if len(m.jobs) >= 6 {
		m.Unlock()
		fail(c, 429, "未保存授权过多，请先保存或取消已有授权")
		return
	}
	// Do not let the CLI displace another program's active local callback.
	l, err := net.Listen("tcp4", "127.0.0.1:1455")
	if err != nil {
		m.Unlock()
		fail(c, 409, "本机 1455 回调端口正在使用，请先完成其他登录后重试")
		return
	}
	l.Close()
	profile, err := createProfile()
	if err != nil {
		m.Unlock()
		fail(c, 500, "无法创建授权目录，请检查 .private 权限")
		return
	}
	state := loginState{ID: token(), Status: "waiting", ExpiresAt: time.Now().UTC().Add(10 * time.Minute)}
	ctx, cancel := context.WithDeadline(context.Background(), state.ExpiresAt)
	j := &pendingLogin{state: state, owner: loginOwner(c), profile: profile, target: target, cancel: cancel, done: make(chan struct{})}
	m.jobs[state.ID] = j
	j.timer = time.AfterFunc(time.Until(state.ExpiresAt), func() { m.drop(state.ID, "") })
	m.Unlock()
	timeout := time.AfterFunc(16*time.Second, cancel)
	// A recoverable attempt may outlive the initial HTTP connection on reload.
	stopClient := func() bool { return false }
	if target.Attempt == "" {
		stopClient = context.AfterFunc(c.Request.Context(), cancel)
	}
	proc, err := openCodex(ctx, profile)
	var begin struct{ Type, AuthURL, LoginID string }
	if err == nil {
		err = proc.Call("account/login/start", map[string]string{"type": "chatgpt"}, &begin)
	}
	timeout.Stop()
	stopClient()
	if err != nil || ctx.Err() != nil || begin.Type != "chatgpt" || begin.LoginID == "" || !validLoginURL(begin.AuthURL) {
		if proc != nil {
			proc.Close()
		}
		close(j.done)
		m.drop(state.ID, j.owner)
		if err != nil && proc == nil {
			fail(c, 502, err.Error())
			return
		}
		fail(c, 502, "未能启动 ChatGPT 授权，请检查 Codex CLI 和回调端口")
		return
	}
	// Keep the link out of routine status replies and clear it on completion.
	m.Lock()
	j.authURL = begin.AuthURL
	m.Unlock()
	state.AuthURL = begin.AuthURL
	go m.wait(j, proc, begin.LoginID)
	c.JSON(200, state)
}

type loginRPC interface {
	Next() (rpcEvent, error)
	Call(string, any, any) error
	Close()
}

func awaitAccount(p loginRPC, id string) (string, string, error) {
	for {
		event, err := p.Next()
		if err != nil {
			return "", "", err
		}
		if event.Method != "account/login/completed" {
			continue
		}
		var v struct {
			LoginID string
			Success bool
		}
		if json.Unmarshal(event.Params, &v) != nil || v.LoginID != id {
			continue
		}
		if !v.Success {
			return "", "", errors.New("授权被取消或未完成")
		}
		var profile struct {
			Account *struct{ Type, Email, PlanType string }
		}
		err = p.Call("account/read", map[string]bool{"refreshToken": false}, &profile)
		if err != nil || profile.Account == nil || profile.Account.Type != "chatgpt" || len(profile.Account.Email) > 254 || len(profile.Account.PlanType) > 64 {
			return "", "", errors.New("无法确认授权账号")
		}
		return profile.Account.Email, profile.Account.PlanType, nil
	}
}
func (m *oauthManager) wait(j *pendingLogin, p loginRPC, id string) {
	defer close(j.done)
	email, plan, err := awaitAccount(p, id)
	p.Close()
	j.cancel()
	m.Lock()
	defer m.Unlock()
	if m.jobs[j.state.ID] != j {
		return
	}
	j.authURL = ""
	if err != nil {
		j.state.Status = "failed"
		j.state.Error = "未完成 ChatGPT 登录，请重新授权"
		return
	}
	j.state.Status = "authorized"
	j.state.Email = email
	j.state.Plan = plan
}
func (a *App) resumeLogin(c *gin.Context) {
	var target loginTarget
	if !bind(c, &target) {
		return
	}
	view := loginState{Status: "expired", Error: "授权已取消或过期，请重新开始"}
	if target.valid() {
		owner := loginOwner(c)
		m := &a.oauth
		m.Lock()
		for _, j := range m.jobs {
			if j.owner == owner && j.target == target && time.Now().Before(j.state.ExpiresAt) {
				view = j.state
				if view.Status == "waiting" {
					view.AuthURL = j.authURL
				}
				break
			}
		}
		m.Unlock()
	}
	c.JSON(200, view)
}
func (a *App) loginStatus(c *gin.Context) {
	m := &a.oauth
	m.Lock()
	j := m.jobs[c.Param("id")]
	if j == nil || j.owner != loginOwner(c) || time.Now().After(j.state.ExpiresAt) {
		m.Unlock()
		c.JSON(200, loginState{ID: c.Param("id"), Status: "expired", Error: "授权已取消或过期，请重新开始"})
		return
	}
	view := j.state
	m.Unlock()
	c.JSON(200, view)
}
func (a *App) cancelLogin(c *gin.Context) { a.oauth.drop(c.Param("id"), loginOwner(c)); ok(c) }

// Run the save while holding the job lock. A failed insert leaves the login
// available for a corrected channel name. A successful insert consumes it once.
func (a *App) saveAuthorized(c *gin.Context, id string, ch *Channel, save func() error) bool {
	m := &a.oauth
	m.Lock()
	defer m.Unlock()
	j := m.jobs[id]
	if j == nil || j.owner != loginOwner(c) || j.target.ChannelID != ch.ID || j.state.Status != "authorized" || time.Now().After(j.state.ExpiresAt) {
		fail(c, 409, "请先完成浏览器授权，或重新获取已过期的授权")
		return false
	}
	ch.ChatProfile = j.profile
	ch.Email = j.state.Email
	ch.Plan = j.state.Plan
	if !checked(c, save()) {
		return false
	}
	delete(m.jobs, id)
	if j.timer != nil {
		j.timer.Stop()
	}
	return true
}
