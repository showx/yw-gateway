package main

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	callbackAddress = "127.0.0.1:1455"
	callbackOrigin  = "http://" + callbackAddress
	callbackPath    = "/auth/callback"
)

var (
	codePattern       = regexp.MustCompile(`^[A-Za-z0-9._~-]{8,}$`)
	credentialPattern = regexp.MustCompile(`(?i)^(sk-|eyJ|gh[pousr]_|github_pat_|xox[baprs]-|bearer|access_token|refresh_token|id_token|cookie|sess-)`)
	devicePattern     = regexp.MustCompile(`^[A-Za-z0-9-]{4,32}$`)
)

func validDeviceLogin(link, code string) bool {
	return (link == "https://auth.openai.com/codex/device" || link == "https://chatgpt.com/codex/device") && devicePattern.MatchString(code)
}

func localCallbackURI(s string) bool {
	return s == callbackOrigin+callbackPath || s == "http://localhost:1455"+callbackPath
}

// An unknown future login flow may still work in the browser. Only enable
// manual entry for a recognized CLI authorization-code flow with S256 PKCE.
func callbackState(loginURL string) string {
	if !validLoginURL(loginURL) {
		return ""
	}
	u, _ := url.Parse(loginURL)
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || u.Fragment != "" {
		return ""
	}
	for _, key := range []string{"redirect_uri", "state", "response_type", "code_challenge", "code_challenge_method"} {
		if len(q[key]) != 1 {
			return ""
		}
	}
	if !localCallbackURI(q.Get("redirect_uri")) || q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" {
		return ""
	}
	challenge, err := base64.RawURLEncoding.DecodeString(q.Get("code_challenge"))
	state := q.Get("state")
	if err != nil || len(challenge) != 32 || len(state) > 256 || !codePattern.MatchString(state) {
		return ""
	}
	return state
}

// Never use pasted URLs as network destinations. A structured callback must
// carry its own matching state. Only the local administrator can submit a bare
// code, bound to the editor's exact attempt and verified by the CLI via PKCE.
func callbackCode(input, expected string, allowBare bool) (string, string) {
	const invalid = "请填写本次授权的完整回调地址"
	raw := strings.TrimSpace(input)
	if expected == "" || len(raw) > 8192 || strings.ContainsAny(raw, "#\\ \t\r\n") {
		return "", invalid
	}
	code := raw
	if !allowBare || strings.ContainsAny(raw, ":/?=&") {
		query := strings.TrimPrefix(raw, "?")
		if i := strings.IndexByte(raw, '?'); i > 0 {
			if !localCallbackURI(raw[:i]) {
				return "", "仅接受本机 1455 端口的授权回调地址"
			}
			query = raw[i+1:]
		}
		q, err := url.ParseQuery(query)
		if err != nil {
			return "", invalid
		}
		for k, values := range q {
			if len(values) != 1 {
				return "", "回调参数重复，请重新复制完整地址"
			}
			switch k {
			case "code", "state", "scope", "iss":
			default:
				return "", invalid
			}
		}
		if subtle.ConstantTimeCompare([]byte(expected), []byte(q.Get("state"))) != 1 {
			return "", "回调与本次授权不匹配，请使用刚刚打开的授权页"
		}
		code = q.Get("code")
	}
	if len(code) > 2048 || !codePattern.MatchString(code) || credentialPattern.MatchString(code) {
		return "", invalid
	}
	return code, ""
}

// RoundTrip performs a single HTTP exchange. No system proxy, redirects,
// cookies or referrers. The CLI's Location query may contain an ID token.
// Rebuild the fixed local success URL without copying any of those values.
func deliverLoginCode(ctx context.Context, transport http.RoundTripper, code, state string) bool {
	if transport == nil {
		transport = &http.Transport{DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 64 << 10}
	}
	get := func(path string) (int, string) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, callbackOrigin+path, nil)
		if err != nil {
			return 0, ""
		}
		res, err := transport.RoundTrip(req)
		if err != nil {
			return 0, ""
		}
		res.Body.Close()
		return res.StatusCode, res.Header.Get("Location")
	}
	params := url.Values{"code": {code}, "state": {state}}
	status, location := get(callbackPath + "?" + params.Encode())
	if status == http.StatusFound || status == http.StatusSeeOther {
		path, _, _ := strings.Cut(location, "?")
		switch path {
		case callbackOrigin + "/success", "http://localhost:1455/success", "/success":
			status, _ = get("/success")
		default:
			return false
		}
	}
	return status >= 200 && status < 300
}

func (a *App) submitCallback(c *gin.Context) {
	var body struct {
		loginTarget
		Callback string `json:"callback"`
	}
	if !bind(c, &body) {
		return
	}
	if !body.loginTarget.valid() {
		fail(c, 409, "当前浏览器授权不可用，请核对原授权页面或重新发起")
		return
	}
	a.oauth.deliverCallback(c, c.Param("id"), loginOwner(c), body.Callback, &body.loginTarget)
}

func (a *App) submitEmployeeCallback(c *gin.Context) {
	var body struct {
		employeeAttempt
		Callback string `json:"callback"`
	}
	if !employeeRequest(c, &body) {
		return
	}
	if !validEmployeeAttemptID(body.ID) {
		fail(c, 400, "授权标识无效")
		return
	}
	owner := deviceOwner(c)
	if identity, ok := c.Get("employee.identity"); ok {
		owner = identity.(employeeIdentity).owner()
	}
	a.employeeOAuth.deliverCallback(c, body.ID, owner, body.Callback, nil)
}

// Only an admin editor supplies a target. Employee callbacks are scoped by
// the server's original job, its random ID and the same peer or employee Key.
func (m *oauthManager) deliverCallback(c *gin.Context, id, owner, input string, target *loginTarget) {
	m.Lock()
	j := m.jobs[id]
	if j == nil || j.owner != owner || j.selfService != (target == nil) || target != nil && j.target != *target ||
		j.state.Status != "waiting" || j.state.Method != "browser" || !j.state.ManualCallback || !time.Now().Before(j.state.ExpiresAt) {
		m.Unlock()
		fail(c, 409, "当前浏览器授权不可用，请核对原授权页面或重新发起")
		return
	}
	if j.sending || j.state.CallbackSubmitted {
		m.Unlock()
		fail(c, 409, "回调已提交，请等待登录确认")
		return
	}
	state := callbackState(j.authURL)
	code, msg := callbackCode(input, state, !j.selfService)
	if msg != "" {
		m.Unlock()
		fail(c, 400, msg)
		return
	}
	j.sending = true
	ctx, cancel := context.WithTimeout(j.ctx, 25*time.Second)
	m.Unlock()
	defer cancel()
	// Survive page reload, but not cancellation, logout or job expiration.
	sent := deliverLoginCode(ctx, m.callbackTransport, code, state)
	m.Lock()
	j.sending = false
	if m.jobs[id] != j || !time.Now().Before(j.state.ExpiresAt) {
		m.Unlock()
		fail(c, 409, "授权已过期或已取消，请重新发起")
		return
	}
	if sent {
		j.state.CallbackSubmitted = true
	}
	view := j.view(false)
	m.Unlock()
	// A response from the loopback server is never proof of authorization.
	// Only the official completion notification and account/read can grant it.
	if !sent && view.Status == "waiting" && !view.ReadingQuota {
		fail(c, 502, "本机回调未确认，请先查看授权状态。如仍未完成，请检查回调地址后重试")
		return
	}
	if j.selfService {
		ok(c)
		return
	}
	c.JSON(200, view)
}
