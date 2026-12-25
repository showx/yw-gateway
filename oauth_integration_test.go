package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func loginRequest(t *testing.T, h http.Handler, ticket, method, endpoint, body string, status int) []byte {
	t.Helper()
	// Model the real loopback listener even when LAN HTTPS is enabled.
	ctx := context.WithValue(context.Background(), http.LocalAddrContextKey, &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 27831})
	r := httptest.NewRequestWithContext(ctx, method, "http://127.0.0.1:27831/admin/api/"+endpoint, strings.NewReader(body))
	r.RemoteAddr = "127.0.0.1:47211"
	r.Header.Set("Content-Type", "application/json")
	r.AddCookie(&http.Cookie{Name: cookie, Value: ticket})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != status {
		t.Fatalf("%s %s: expected %d got %d", method, endpoint, status, w.Code)
	}
	return w.Body.Bytes()
}

type loginStub struct {
	step   int
	limits string
}

func (l *loginStub) Next() (rpcEvent, error) {
	l.step++
	if l.step == 1 {
		return rpcEvent{"account/updated", []byte(`{}`)}, nil
	}
	if l.step == 2 {
		return rpcEvent{"account/login/completed", []byte(`{"success":true,"loginId":"different"}`)}, nil
	}
	return rpcEvent{"account/login/completed", []byte(`{"success":true,"loginId":"expected"}`)}, nil
}
func (l *loginStub) Call(method string, _ any, response any) error {
	if method == "account/rateLimits/read" && l.limits != "" {
		return json.Unmarshal([]byte(l.limits), response)
	}
	if method != "account/read" {
		return fmt.Errorf("unexpected method %s", method)
	}
	return json.Unmarshal([]byte(`{"account":{"type":"chatgpt","email":"demo@example.invalid","planType":"pro"}}`), response)
}
func (l *loginStub) Close() {}

type delayedQuota struct {
	loginStub
	started, release chan struct{}
}

func (d *delayedQuota) Call(method string, params, result any) error {
	if method == "account/rateLimits/read" {
		close(d.started)
		<-d.release
		return context.DeadlineExceeded
	}
	return d.loginStub.Call(method, params, result)
}

func TestPreviewFailureDoesNotInvalidateLogin(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	j := &pendingLogin{ctx: ctx, cancel: cancel, done: make(chan struct{}), authURL: "transient", userCode: "temporary", owner: "owner",
		state: loginState{ID: "job", Status: "waiting", ManualCallback: true, ExpiresAt: time.Now().Add(time.Minute)}}
	m := &oauthManager{jobs: map[string]*pendingLogin{"job": j}}
	p := &delayedQuota{started: make(chan struct{}), release: make(chan struct{})}
	go m.wait(j, p, "expected")
	select {
	case <-p.started:
	case <-time.After(time.Second):
		close(p.release)
		t.Fatal("missing quota read")
	}
	m.Lock()
	pending := j.view(true)
	m.Unlock()
	close(p.release)
	<-j.done
	if !pending.ReadingQuota || pending.AuthURL != "" || pending.UserCode != "" || pending.ManualCallback {
		t.Fatal("exposed completed login challenge while sampling")
	}
	if j.state.Status != "authorized" || j.state.Quota != nil || j.state.ReadingQuota || j.state.Error != "" {
		t.Fatal("quota failure must not block saving a verified grant")
	}
}

func TestNewLoginChannel(t *testing.T) {
	a := integrationApp(t)
	r := a.router()
	ticket, other := token(), token()
	for _, s := range []string{ticket, other} {
		a.sessions[digest(s)] = time.Now().Add(time.Hour)
	}
	loginRequest(t, r, "unprivileged", "POST", "oauth/chatgpt/start", "{}", 401)
	profile, err := createProfile()
	if err != nil {
		t.Fatal(err)
	}
	defer discardProfile(profile)
	dir, _ := profileDir(profile)
	state := loginState{ID: token(), Status: "waiting", ExpiresAt: time.Now().Add(time.Minute)}
	_, cancel := context.WithCancel(context.Background())
	defer cancel()
	pending := &pendingLogin{state: state, owner: digest(ticket), profile: profile, cancel: cancel, done: make(chan struct{})}
	a.oauth.jobs = map[string]*pendingLogin{state.ID: pending}
	body := fmt.Sprintf(`{"auth_type":"chatgpt","name":"OAuth","enabled":true,"oauth_id":%q,"email":"forged","plan":"forged"}`, state.ID)
	path := "oauth/chatgpt/" + state.ID
	send := func(method, path, body string, status int) []byte {
		return loginRequest(t, r, ticket, method, path, body, status)
	}
	send("POST", "channels", body, 409)
	a.oauth.wait(pending, &loginStub{limits: `{"rateLimits":{"secondary":{"usedPercent":14,"windowDurationMins":10080},"internal":"internal-marker"},"rateLimitResetCredits":{"availableCount":0}}`}, "expected")
	loginRequest(t, r, other, "DELETE", path, "{}", 200)
	loginRequest(t, r, other, "POST", "channels", body, 409)
	reply := send("GET", path, "", 200)
	status := readIntegration[loginState](t, reply)
	if status.ReadingQuota || status.Quota == nil || status.Quota.Five != nil || status.Quota.Seven == nil ||
		status.Quota.Seven.Percent != 14 || status.Quota.Resets == nil || *status.Quota.Resets != 0 || strings.Contains(string(reply), "internal-marker") {
		t.Fatal("expected normalized preview with just one window and zero resets")
	}
	if status.Status != "authorized" || status.Plan != "pro" || status.AuthURL != "" {
		t.Fatal("missing confirmation")
	}
	send("POST", "channels", body, 200)
	send("POST", "channels", body, 409)
	raw := send("GET", "channels", "", 200)
	if strings.Contains(string(raw), profile) || strings.Contains(string(raw), state.ID) {
		t.Fatal("private identifiers in channel list")
	}
	channels := readIntegration[[]Channel](t, raw)
	if len(channels) != 1 || channels[0].AuthType != "chatgpt" || channels[0].Email != "demo@example.invalid" || channels[0].Plan != "pro" {
		t.Fatal("expected verified account")
	}
	cid := channels[0].ID
	var saved Channel
	if err := a.db.First(&saved, cid).Error; err != nil || strings.Contains(saved.WindowData, "internal-marker") {
		t.Fatal("invalid channel cache")
	}
	got := saved.windowView()
	if got.Seven == nil || got.Seven.Percent != 14 || got.Five != nil || got.UpdatedAt == nil || !got.UpdatedAt.Equal(*status.Quota.UpdatedAt) {
		t.Fatal("authorization sample was not persisted with the grant")
	}
	endpoint := fmt.Sprintf("channels/%d", cid)
	send("PUT", endpoint, `{"auth_type":"chatgpt","name":"Update","enabled":true}`, 200)
	send("PUT", endpoint, `{"auth_type":"api_key","base_url":"https://example.net/v1","name":"Missing key"}`, 400)
	if e := a.db.Create(&Model{Name: "qa", UpstreamModel: "text", Enabled: true, ChannelID: cid}).Error; e != nil {
		t.Fatal(e)
	}
	for _, local := range []bool{false, true} {
		routes, e := a.routes(&Principal{Local: local}, "qa")
		if e != nil || local != (len(routes) == 1) {
			t.Fatal("bad channel visibility")
		}
		if local && (routes[0].APIKey != "" || routes[0].ChatProfile != profile) {
			t.Fatal("wrong channel profile")
		}
	}
	send("DELETE", endpoint, "", 409)
	if e := a.db.Where("channel_id = ?", cid).Delete(&Model{}).Error; e != nil {
		t.Fatal(e)
	}
	send("DELETE", endpoint, "", 200)
	if _, err = os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("profile left after removal")
	}
}
func TestGatewayOfficialLogin(t *testing.T) {
	if os.Getenv("YW_CHECK_OAUTH") != "1" {
		t.Skip("requires local Codex")
	}
	a := integrationApp(t)
	r := a.router()
	ticket := token()
	a.sessions[digest(ticket)] = time.Now().Add(time.Hour)
	defer a.oauth.cancelAll("")
	send := func(method, path string, status int) loginState {
		return readIntegration[loginState](t, loginRequest(t, r, ticket, method, "oauth/chatgpt/"+path, `{"channel_id":0,"attempt":"8567301afe124989bf25048ace256339"}`, status))
	}
	state := send("POST", "start", 200)
	if !validLoginURL(state.AuthURL) || !state.ManualCallback || state.Method != "browser" || len(state.ID) < 24 || state.Status != "waiting" {
		t.Fatal("invalid authorization start")
	}
	send("POST", "start", 409)
	if q := send("POST", "resume", 200); q.ID != state.ID || q.AuthURL != state.AuthURL || q.Status != "waiting" {
		t.Fatal("could not resume pending login")
	}
	if q := send("GET", state.ID, 200); q.Status != "waiting" || q.AuthURL != "" {
		t.Fatal("unexpected pending state")
	}
	send("DELETE", state.ID, 200)
	if q := send("POST", "resume", 200); q.AuthURL != "" || q.Status != "expired" {
		t.Fatal("cancelled link could still be resumed")
	}
	if send("GET", state.ID, 200).Status != "expired" {
		t.Fatal("expected expired session")
	}
}

func TestOAuthChannelEditAndAlerts(t *testing.T) {
	a := integrationApp(t)
	r := a.router()
	ticket := token()
	a.sessions[digest(ticket)] = time.Now().Add(time.Minute)
	old := Channel{AuthType: "chatgpt", Name: "channel", ChatProfile: "test-profile", Enabled: true, WindowData: `{"needs_reauth":true}`}
	if err := a.db.Create(&old).Error; err != nil {
		t.Fatal(err)
	}
	counts := func() attentionCounts {
		return readIntegration[attentionCounts](t, loginRequest(t, r, ticket, "GET", "attention", "", 200))
	}
	if counts().Reauth != 1 {
		t.Fatal("expired grant not flagged")
	}
	j := &pendingLogin{
		state:  loginState{ID: token(), Status: "authorized", ExpiresAt: time.Now().Add(time.Minute)},
		target: loginTarget{ChannelID: old.ID}, original: loginSnapshot(old), owner: digest(ticket), profile: "new-profile",
	}
	a.oauth.jobs = map[string]*pendingLogin{j.state.ID: j}
	url := fmt.Sprintf("channels/%d", old.ID)
	body := fmt.Sprintf(`{"name":"channel","enabled":true,"auth_type":"chatgpt","oauth_id":%q}`, j.state.ID)
	if err := a.db.Model(&old).Update("enabled", false).Error; err != nil {
		t.Fatal(err)
	}
	loginRequest(t, r, ticket, "PUT", url, body, 409)
	var after Channel
	if err := a.db.First(&after, old.ID).Error; err != nil || after.Enabled || after.ChatProfile != old.ChatProfile || a.oauth.jobs[j.state.ID] != j {
		t.Fatal("grant overwrote a concurrent channel edit")
	}
	j.original = loginSnapshot(after)
	if err := a.db.Model(&after).Update("window_data", `{"error":"timeout"}`).Error; err != nil {
		t.Fatal(err)
	}
	if counts().Reauth != 0 {
		t.Fatal("transient sampling error reported as expired authorization")
	}
	loginRequest(t, r, ticket, "PUT", url, body, 200)
	if err := a.db.First(&after, old.ID).Error; err != nil || after.ChatProfile != j.profile || after.WindowData != "" || len(a.oauth.jobs) != 0 {
		t.Fatal("telemetry changes blocked login, or old account data retained")
	}
}
