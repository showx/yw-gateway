package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

type loginState struct {
	Method            string    `json:"method,omitempty"`
	UserCode          string    `json:"user_code,omitempty"`
	ManualCallback    bool      `json:"manual_callback,omitempty"`
	CallbackSubmitted bool      `json:"callback_submitted,omitempty"`
	ID                string    `json:"id"`
	Status            string    `json:"status"`
	AuthURL           string    `json:"auth_url,omitempty"`
	Email             string    `json:"email,omitempty"`
	Plan              string    `json:"plan,omitempty"`
	ReadingQuota      bool      `json:"reading_quota,omitempty"`
	Quota             *Limits   `json:"quota,omitempty"`
	ExpiresAt         time.Time `json:"expires_at"`
	Error             string    `json:"error,omitempty"`
}
type pendingLogin struct {
	state             loginState
	owner, profile    string
	employeeID        uint64
	selfService       bool
	target            loginTarget
	authURL, userCode string
	original          string
	ctx               context.Context
	sending           bool
	cancel            context.CancelFunc
	releaseCallback   func()
	done              chan struct{}
	timer             *time.Timer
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
	jobs              map[string]*pendingLogin
	callbackTransport http.RoundTripper
	openLogin         func(context.Context, string) (loginRPC, error)
}

func loginOwner(c *gin.Context) string { return currentSessionID(c, cookie) }
func validLoginURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.User == nil && (u.Host == "auth.openai.com" || u.Host == "chatgpt.com")
}
func (m *oauthManager) drop(id, owner string) bool {
	return m.remove(id, owner, false)
}
func (m *oauthManager) remove(id, owner string, waitingOnly bool) bool {
	m.Lock()
	j := m.jobs[id]
	if j == nil || owner != "" && j.owner != owner || waitingOnly && (j.state.Status != "waiting" || j.sending || j.state.ReadingQuota || j.state.CallbackSubmitted || !time.Now().Before(j.state.ExpiresAt)) {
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

// Ignore telemetry updates when checking whether an editor changed the
// channel during login. Never send the fingerprint to the browser.
func loginSnapshot(ch Channel) string {
	values, _ := json.Marshal([]any{ch.ID, ch.OwnerEmployeeID, ch.AuthType, ch.Protocol, ch.Secret, ch.ChatProfile, ch.BaseURL, ch.Name, ch.Enabled, ch.Priority})
	return digest(string(values))
}

type loginStart struct{ Type, AuthURL, LoginID, VerificationURL, UserCode string }

func (a *App) beginLogin(c *gin.Context) {
	var request struct {
		loginTarget
		Method string `json:"method"`
	}
	if !bind(c, &request) {
		return
	}
	target := request.loginTarget
	method := request.Method
	if method == "" {
		method = "browser"
	}
	if method != "browser" && method != "device" {
		fail(c, 400, "请选择浏览器或设备码登录")
		return
	}
	if target.Attempt != "" && !target.valid() {
		fail(c, 400, "授权标识无效，请重新发起授权")
		return
	}
	var original string
	if target.ChannelID != 0 {
		var ch Channel
		if !checked(c, a.db.WithContext(c.Request.Context()).First(&ch, target.ChannelID).Error) {
			return
		}
		if ch.OwnerEmployeeID != nil {
			fail(c, 409, "员工专属渠道只能由员工本人授权")
			return
		}
		original = loginSnapshot(ch)
	}
	m := &a.oauth
	m.Lock()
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
	j, err := a.newLoginJob(m, method, loginOwner(c), original, target)
	m.Unlock()
	if errors.Is(err, errCallbackBusy) {
		fail(c, 409, "本机 1455 端口正在使用，可改用设备码登录，或先完成其他登录")
		return
	}
	if err != nil {
		fail(c, 500, "无法创建授权目录，请检查 .private 权限")
		return
	}
	m.launch(c, j)
}

var errCallbackBusy = errors.New("浏览器授权回调端口正在使用")

// Called with the manager locked. The two job registries are independent,
// but both CLIs use the same listener. Reserve it before starting a process
// and keep it reserved until that process exits, including on cancellation.
func (a *App) newLoginJob(m *oauthManager, method, owner, original string, target loginTarget) (*pendingLogin, error) {
	var release func()
	if method == "browser" {
		if !a.browserLogin.TryLock() {
			return nil, errCallbackBusy
		}
		l, err := net.Listen("tcp4", callbackAddress)
		if err != nil {
			a.browserLogin.Unlock()
			return nil, errCallbackBusy
		}
		l.Close()
		release = a.browserLogin.Unlock
	}
	profile, err := createProfile()
	if err != nil {
		if release != nil {
			release()
		}
		return nil, err
	}
	if m.jobs == nil {
		m.jobs = make(map[string]*pendingLogin)
	}
	state := loginState{Method: method, ID: token(), Status: "waiting", ExpiresAt: time.Now().UTC().Add(10 * time.Minute)}
	ctx, cancel := context.WithDeadline(context.Background(), state.ExpiresAt)
	j := &pendingLogin{ctx: ctx, original: original, state: state, owner: owner, profile: profile, target: target, cancel: cancel, done: make(chan struct{})}
	j.releaseCallback = release
	m.jobs[state.ID] = j
	j.timer = time.AfterFunc(time.Until(state.ExpiresAt), func() { m.drop(state.ID, "") })
	return j, nil
}

func (j *pendingLogin) finish() {
	if j.releaseCallback != nil {
		j.releaseCallback()
	}
	close(j.done)
}

func (m *oauthManager) launch(c *gin.Context, j *pendingLogin) {
	ctx, cancel, method := j.ctx, j.cancel, j.state.Method
	timeout := time.AfterFunc(16*time.Second, cancel)
	// A recoverable attempt may outlive the initial HTTP connection on reload.
	stopClient := func() bool { return false }
	if j.target.Attempt == "" {
		stopClient = context.AfterFunc(c.Request.Context(), cancel)
	}
	var proc loginRPC
	var err error
	if m.openLogin != nil {
		proc, err = m.openLogin(ctx, j.profile)
	} else if p, e := openCodex(ctx, j.profile); e != nil {
		err = e
	} else {
		proc = p
	}
	var begin loginStart
	if err == nil {
		kind := "chatgpt"
		if method == "device" {
			kind = "chatgptDeviceCode"
		}
		err = proc.Call("account/login/start", map[string]string{"type": kind}, &begin)
	}
	timeout.Stop()
	stopClient()
	m.Lock()
	state := j.state
	valid := m.jobs[state.ID] == j && ctx.Err() == nil && err == nil && j.prepare(begin)
	if valid {
		state = j.view(true)
	}
	m.Unlock()
	if !valid {
		if proc != nil {
			proc.Close()
		}
		j.finish()
		m.drop(state.ID, j.owner)
		if j.selfService {
			fail(c, 502, "无法启动 ChatGPT 浏览器授权，请稍后重试或联系管理员")
			return
		}
		if err != nil && proc == nil {
			fail(c, 502, err.Error())
			return
		}
		if method == "device" {
			fail(c, 502, "无法获取设备码，请检查网络、Codex CLI 版本和设备码登录权限，或改用浏览器授权")
			return
		}
		fail(c, 502, "未能启动 ChatGPT 授权，请检查 Codex CLI 和回调端口，或改用设备码登录")
		return
	}
	go m.wait(j, proc, begin.LoginID)
	c.JSON(200, state)
}

// Only start and same-attempt resume responses include transient login data.
func (j *pendingLogin) view(includeLink bool) loginState {
	v := j.state
	if includeLink && v.Status == "waiting" {
		v.AuthURL = j.authURL
		v.UserCode = j.userCode
	}
	return v
}

func (j *pendingLogin) prepare(b loginStart) bool {
	if b.LoginID == "" {
		return false
	}
	switch j.state.Method {
	case "device":
		if b.Type != "chatgptDeviceCode" || !validDeviceLogin(b.VerificationURL, b.UserCode) {
			return false
		}
		j.authURL, j.userCode = b.VerificationURL, b.UserCode
	case "browser":
		if b.Type != "chatgpt" || !validLoginURL(b.AuthURL) {
			return false
		}
		j.state.ManualCallback = (j.selfService || j.target.valid()) && callbackState(b.AuthURL) != ""
		// An employee may be on another computer. Only offer a login that
		// can be completed using the recognized loopback callback.
		if j.selfService && !j.state.ManualCallback {
			return false
		}
		j.authURL = b.AuthURL
	default:
		return false
	}
	return true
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
	defer j.finish()
	email, plan, err := awaitAccount(p, id)
	if j.selfService && strings.TrimSpace(email) == "" {
		err = errProfileAccount
	}
	var quota *Limits
	if err == nil {
		m.Lock()
		active := m.jobs[j.state.ID] == j
		if active {
			j.authURL, j.userCode = "", ""
			j.state.ManualCallback = false
			j.state.ReadingQuota = true
		}
		m.Unlock()
		if active {
			// Reuse the verified session. A slow or unavailable quota service
			// must never invalidate an otherwise successful login.
			deadline := time.AfterFunc(10*time.Second, j.cancel)
			sample, readErr := readVerifiedLimits(p)
			deadline.Stop()
			if readErr == nil {
				quota = &sample
			}
		}
	}
	p.Close()
	j.cancel()
	m.Lock()
	defer m.Unlock()
	if m.jobs[j.state.ID] != j {
		return
	}
	j.authURL, j.userCode = "", ""
	j.state.ManualCallback = false
	if err != nil {
		j.state.Status = "failed"
		j.state.Error = "未完成 ChatGPT 登录，请重新授权"
		if j.state.Method == "device" {
			j.state.Error = "设备码登录未完成，请检查账号的设备码登录权限或重新获取设备码"
		}
		return
	}
	j.state.Status = "authorized"
	j.state.ReadingQuota = false
	j.state.Quota = quota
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
				view = j.view(true)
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

// Recover from a closed tab without giving another tab the login link or attempt.
func (a *App) pendingSignIn(c *gin.Context) {
	m := &a.oauth
	owner := loginOwner(c)
	info := gin.H{}
	m.Lock()
	for _, j := range m.jobs {
		if j.owner == owner && j.state.Status == "waiting" && time.Now().Before(j.state.ExpiresAt) && !j.sending && !j.state.ReadingQuota && !j.state.CallbackSubmitted {
			info = gin.H{"id": j.state.ID, "channel_id": j.target.ChannelID, "method": j.state.Method, "expires_at": j.state.ExpiresAt}
			break
		}
	}
	m.Unlock()
	c.JSON(200, info)
}

func (a *App) cancelLogin(c *gin.Context) {
	waitingOnly := c.Query("waiting") == "1"
	if !a.oauth.remove(c.Param("id"), loginOwner(c), waitingOnly) && waitingOnly {
		fail(c, 409, "授权状态已变化，请返回原页面查看或重新检查")
		return
	}
	ok(c)
}

// Run the save while holding the job lock. A failed insert leaves the login
// available for a corrected channel name. A successful insert consumes it once.
func (a *App) saveAuthorized(c *gin.Context, id string, ch *Channel, old Channel, save func() error) bool {
	m := &a.oauth
	m.Lock()
	defer m.Unlock()
	j := m.jobs[id]
	if j == nil || j.owner != loginOwner(c) || j.target.ChannelID != ch.ID || j.state.Status != "authorized" || time.Now().After(j.state.ExpiresAt) {
		fail(c, 409, "请先完成浏览器授权，或重新获取已过期的授权")
		return false
	}
	if ch.ID != 0 && j.original != loginSnapshot(old) {
		fail(c, 409, "授权期间渠道配置发生了变化，请关闭编辑窗口并刷新后重新授权")
		return false
	}
	j.applyProfile(ch)
	if !checked(c, save()) {
		return false
	}
	m.consume(j)
	return true
}

func (j *pendingLogin) applyProfile(ch *Channel) {
	ch.ChatProfile = j.profile
	ch.Email = j.state.Email
	ch.Plan = j.state.Plan
	// A replacement must never inherit the previous account's usage.
	ch.WindowData = ""
	if j.state.Quota != nil {
		if raw, err := json.Marshal(j.state.Quota); err == nil {
			ch.WindowData = string(raw)
		}
	}
}

// The transaction now owns the profile. Never expire or discard it again.
func (m *oauthManager) consume(j *pendingLogin) {
	delete(m.jobs, j.state.ID)
	if j.timer != nil {
		j.timer.Stop()
	}
}
