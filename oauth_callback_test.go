package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

type callbackRoundTrip func(*http.Request) (*http.Response, error)

func (f callbackRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func mockResponse(status int, location string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Location": {location}}, Body: io.NopCloser(strings.NewReader(""))}
}

const testState = "example-state-123"
const testCode = "local-example_123~"

func mockLoginURL() string {
	q := url.Values{"state": {testState}, "redirect_uri": {callbackOrigin + callbackPath}, "code_challenge_method": {"S256"}, "code_challenge": {token()}, "response_type": {"code"}}
	return "https://auth.openai.com/oauth/authorize?" + q.Encode()
}

func TestCallbackValidation(t *testing.T) {
	login := mockLoginURL()
	if callbackState(login) != testState {
		t.Fatal("valid PKCE flow disabled")
	}
	for _, s := range []string{
		strings.Replace(login, "auth.openai.com", "example.invalid", 1),
		login + "&redirect_uri=x", login + "&state=x", login + "#secret",
		strings.Replace(login, "S256", "plain", 1), strings.Replace(login, "1455", "6789", 1),
		strings.Replace(login, "code_challenge=", "extra=", 1),
		strings.Replace(login, "response_type=code", "response_type=token", 1),
	} {
		if callbackState(s) != "" {
			t.Fatal("unrecognized login enabled manual entry")
		}
	}
	q := "code=" + testCode + "&state=" + testState
	for _, v := range []string{testCode, " " + testCode + " ", q, "?" + q, callbackOrigin + callbackPath + "?" + q + "&scope=openid+email&iss=https%3A%2F%2Fauth.openai.com", "http://localhost:1455/auth/callback?" + q} {
		if code, msg := callbackCode(v, testState, true); code != testCode || msg != "" {
			t.Fatal("valid callback rejected")
		}
	}
	for i, v := range []string{
		"", "code=" + testCode, "state=" + testState, q + "x", q + "&state=" + testState, q + "&%63ode=duplicate", q + "&error=denied", q + "&access_token=invalid", q + "#fragment", q + "&scope=%XX",
		"https://example.invalid/?" + q, callbackOrigin + "@localhost:1455" + callbackPath + "?" + q,
		callbackOrigin + "/success?" + q, callbackOrigin + "/auth/%63allback?" + q, "http://localhost:1457/auth/callback?" + q,
		"code=" + testCode + "%0d%0a&state=" + testState, "eyJexample.fake.token", "sk-" + testCode, strings.Repeat("a", 2049),
		q + "&scope=" + strings.Repeat("a", 8192),
	} {
		if code, msg := callbackCode(v, testState, true); code != "" || msg == "" || strings.Contains(msg, testCode) {
			t.Fatalf("unsafe or malformed case %d", i)
		}
	}
}

func TestCallbackLocalOnly(t *testing.T) {
	for _, tc := range []struct {
		location string
		ok       bool
	}{
		{"/success?ignored=1", true}, {callbackOrigin + "/success?ignored=1", true}, {"http://localhost:1455/success", true},
		{"https://example.invalid/success", false}, {"//example.invalid/success", false}, {callbackOrigin + "/cancel", false}, {callbackOrigin + "/success/../cancel", false},
	} {
		count := 0
		rt := callbackRoundTrip(func(r *http.Request) (*http.Response, error) {
			count++
			if r.URL.Host != callbackAddress || r.URL.Scheme != "http" || r.Method != "GET" || len(r.Header) > 0 {
				t.Fatal("unexpected request target or headers")
			}
			if count == 1 {
				if r.URL.Path != callbackPath || len(r.URL.Query()) != 2 || r.URL.Query().Get("state") != testState || r.URL.Query().Get("code") != testCode {
					t.Fatal("wrong callback")
				}
				return mockResponse(302, tc.location), nil
			}
			if !tc.ok || count > 2 || r.URL.RequestURI() != "/success" {
				t.Fatal("unsafe redirect")
			}
			return mockResponse(200, ""), nil
		})
		if deliverLoginCode(context.Background(), rt, testCode, testState) != tc.ok || tc.ok && count != 2 {
			t.Fatal("incorrect success handling")
		}
	}
}

func fixtureLogin(t *testing.T, method string) (*App, *pendingLogin, string, string) {
	t.Helper()
	owner, other := token(), token()
	expiry := time.Now().Add(time.Minute)
	a := &App{sessions: map[string]time.Time{digest(owner): expiry, digest(other): expiry}}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	j := &pendingLogin{ctx: ctx, owner: digest(owner), cancel: cancel, done: make(chan struct{}),
		target:   loginTarget{ChannelID: 8, Attempt: "10000000000000000000000000000001"},
		state:    loginState{Method: method, ID: token(), Status: "waiting", ExpiresAt: expiry},
		original: loginSnapshot(Channel{ID: 8}),
	}
	b := loginStart{Type: "chatgpt", LoginID: token(), AuthURL: mockLoginURL()}
	if method == "device" {
		b = loginStart{Type: "chatgptDeviceCode", LoginID: token(), VerificationURL: "https://auth.openai.com/codex/device", UserCode: "FAKE-0001"}
	}
	if !j.prepare(b) {
		t.Fatal("invalid fixture")
	}
	a.oauth.jobs = map[string]*pendingLogin{j.state.ID: j}
	return a, j, owner, other
}

func TestOAuthManualWorkflow(t *testing.T) {
	a, j, owner, other := fixtureLogin(t, "browser")
	h := a.router()
	path := "oauth/chatgpt/" + j.state.ID
	body := fmt.Sprintf(`{"channel_id":8,"attempt":%q,"callback":%q}`, j.target.Attempt, testCode)
	entered, release := make(chan struct{}), make(chan struct{})
	a.oauth.callbackTransport = callbackRoundTrip(func(r *http.Request) (*http.Response, error) {
		close(entered)
		<-release
		return mockResponse(200, ""), nil
	})
	call := func(ticket, body string, status int) []byte {
		t.Helper()
		raw := loginRequest(t, h, ticket, "POST", path+"/callback", body, status)
		for _, s := range []string{testState, testCode, j.target.Attempt, "auth_url"} {
			if bytes.Contains(raw, []byte(s)) {
				t.Fatal("callback details in reply")
			}
		}
		return raw
	}
	call("invalid", body, 401)
	call(other, body, 409)
	call(owner, strings.Replace(body, ":8", ":9", 1), 409)
	call(owner, strings.Replace(body, j.target.Attempt, "", 1), 409)
	call(owner, strings.Replace(body, testCode, "code="+testCode+"&state=wrong", 1), 400)
	original := j.state.ExpiresAt
	j.state.ExpiresAt = time.Now().Add(-time.Minute)
	call(owner, body, 409)
	j.state.ExpiresAt = original
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		r := httptest.NewRequest("POST", "http://127.0.0.1:27831/admin/api/"+path+"/callback", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.RemoteAddr = "127.0.0.1:12345"
		r.AddCookie(&http.Cookie{Name: cookie, Value: owner})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		done <- w
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("callback not sent")
	}
	call(owner, body, 409)
	loginRequest(t, h, owner, "DELETE", path+"?waiting=1", "{}", 409)
	close(release)
	w := <-done
	if w.Code != 200 || strings.Contains(w.Body.String(), testCode) {
		t.Fatal("delivery failed")
	}
	s := readIntegration[loginState](t, w.Body.Bytes())
	if !s.CallbackSubmitted || s.Status != "waiting" || s.AuthURL != "" {
		t.Fatal("delivery must not authorize account")
	}
	call(owner, body, 409)
	a.oauth.wait(j, &loginStub{}, "expected")
	s = readIntegration[loginState](t, loginRequest(t, h, owner, "GET", path, "", 200))
	if s.Status != "authorized" || s.Email != "demo@example.invalid" || s.ManualCallback || j.authURL != "" {
		t.Fatal("login not verified or sensitive state retained")
	}
	call(owner, body, 409)
	loginRequest(t, h, owner, "DELETE", path+"?waiting=1", "{}", 409)
}

func TestOAuthDeviceAndAbandonedLogin(t *testing.T) {
	a, j, owner, other := fixtureLogin(t, "device")
	h := a.router()
	path := "oauth/chatgpt/" + j.state.ID
	body, _ := json.Marshal(j.target)
	loginRequest(t, h, owner, "POST", path+"/callback", string(body), 409)
	loginRequest(t, h, owner, "POST", "oauth/chatgpt/start", `{"method":"unknown"}`, 400)
	for _, link := range []string{"https://auth.openai.com/codex/device?redirect=1", "https://example.invalid/codex/device", "https://auth.openai.com/other"} {
		if validDeviceLogin(link, "FAKE-0001") {
			t.Fatal("unrecognized device URL")
		}
	}
	for _, route := range []string{path, "oauth/chatgpt/pending"} {
		raw := loginRequest(t, h, owner, "GET", route, "", 200)
		s := readIntegration[loginState](t, raw)
		if s.ID != j.state.ID || s.Method != "device" || s.UserCode != "" || s.AuthURL != "" || bytes.Contains(raw, []byte(j.target.Attempt)) {
			t.Fatal("device data in routine API")
		}
	}
	if raw := loginRequest(t, h, other, "GET", "oauth/chatgpt/pending", "", 200); string(raw) != "{}" {
		t.Fatal("another admin saw private pending job")
	}
	restored := readIntegration[loginState](t, loginRequest(t, h, owner, "POST", "oauth/chatgpt/resume", string(body), 200))
	if restored.UserCode != j.userCode || restored.AuthURL != j.authURL || restored.ManualCallback {
		t.Fatal("device recovery failed")
	}
	loginRequest(t, h, other, "DELETE", path+"?waiting=1", "{}", 409)
	close(j.done)
	loginRequest(t, h, owner, "DELETE", path+"?waiting=1", "{}", 200)
	if j.ctx.Err() == nil || len(a.oauth.jobs) != 0 {
		t.Fatal("orphan not cancelled")
	}
}

func TestOAuthCallbackRetryAndCancellation(t *testing.T) {
	a, j, owner, _ := fixtureLogin(t, "browser")
	h := a.router()
	path := "oauth/chatgpt/" + j.state.ID
	body := fmt.Sprintf(`{"channel_id":8,"attempt":%q,"callback":%q}`, j.target.Attempt, testCode)
	entered := make(chan struct{})
	first := true
	a.oauth.callbackTransport = callbackRoundTrip(func(r *http.Request) (*http.Response, error) {
		if first {
			first = false
			return nil, fmt.Errorf("internal failure %s", testCode)
		}
		close(entered)
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
	reply := loginRequest(t, h, owner, "POST", path+"/callback", body, 502)
	if bytes.Contains(reply, []byte(testCode)) || j.sending || j.state.CallbackSubmitted {
		t.Fatal("unsafe/terminal delivery failure")
	}
	go func() {
		<-entered
		<-j.ctx.Done()
		close(j.done)
	}()
	result := make(chan int, 1)
	go func() {
		r := httptest.NewRequest("POST", "http://127.0.0.1:27831/admin/api/"+path+"/callback", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.RemoteAddr = "127.0.0.1:12345"
		r.AddCookie(&http.Cookie{Name: cookie, Value: owner})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		result <- w.Code
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("retry did not reach callback")
	}
	loginRequest(t, h, owner, "DELETE", path, "{}", 200)
	select {
	case status := <-result:
		if status != 409 {
			t.Fatal("cancellation lost")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("callback still active after cancellation")
	}
}
