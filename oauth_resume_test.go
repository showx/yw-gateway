package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// Exercise the resume endpoints with an in-memory job, no CLI, account or DB.
func TestOAuthResume(t *testing.T) {
	owner, other := token(), token()
	expires := time.Now().Add(time.Minute)
	a := &App{sessions: map[string]time.Time{digest(owner): expires, digest(other): expires}}
	h := a.router()
	_, cancel := context.WithCancel(context.Background())
	defer cancel()
	target := loginTarget{ChannelID: 42, Attempt: "00112233445566778899aabbccddeeff"}
	j := &pendingLogin{
		state: loginState{ID: token(), Status: "waiting", ExpiresAt: expires},
		owner: digest(owner), target: target, original: loginSnapshot(Channel{ID: 42}),
		cancel: cancel, done: make(chan struct{}),
	}
	a.oauth.jobs = map[string]*pendingLogin{j.state.ID: j}
	resume := func(ticket string, request loginTarget) loginState {
		t.Helper()
		body, _ := json.Marshal(request)
		return readIntegration[loginState](t, loginRequest(t, h, ticket, "POST", "oauth/chatgpt/resume", string(body), 200))
	}
	loginRequest(t, h, "unknown", "POST", "oauth/chatgpt/resume", "{}", 401)
	loginRequest(t, h, owner, "POST", "oauth/chatgpt/start", `{"attempt":"bad"}`, 400)
	if got := resume(owner, target); got.ID != j.state.ID || got.AuthURL != "" || got.Status != "waiting" {
		t.Fatal("loading attempt cannot be resumed")
	}
	j.authURL = "https://auth.openai.com/test-only"
	if got := resume(owner, target); got.AuthURL != j.authURL || got.Status != "waiting" {
		t.Fatal("expected authorization link when resuming a pending sign-in")
	}
	if got := readIntegration[loginState](t, loginRequest(t, h, owner, "GET", "oauth/chatgpt/"+j.state.ID, "", 200)); got.AuthURL != "" {
		t.Fatal("poll returned a link")
	}
	checkPrivate := func(s loginState) {
		t.Helper()
		if s.Status != "expired" || s.ID != "" || s.AuthURL != "" || s.Email != "" || s.Plan != "" {
			t.Fatal("sensitive data in unmatched or expired attempt")
		}
	}
	checkPrivate(resume(other, target))
	checkPrivate(resume(owner, loginTarget{Attempt: target.Attempt}))
	checkPrivate(resume(owner, loginTarget{ChannelID: 42, Attempt: "ffeeddccbbaa99887766554433221100"}))
	j.state.ExpiresAt = time.Now().Add(-time.Second)
	checkPrivate(resume(owner, target))
	j.state.ExpiresAt = expires
	a.oauth.wait(j, &loginStub{}, "expected")
	if got := resume(owner, target); got.Status != "authorized" || got.Email != "demo@example.invalid" || got.AuthURL != "" || j.authURL != "" {
		t.Fatal("completed login cannot be restored or retained its link")
	}
	checkPrivate(resume(other, target))
	save := func(id uint64) bool {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("POST", "/", nil)
		c.Request.AddCookie(&http.Cookie{Name: cookie, Value: owner})
		return a.saveAuthorized(c, j.state.ID, &Channel{ID: id}, Channel{ID: id}, func() error { return nil })
	}
	if save(0) || save(41) || !save(42) || save(42) {
		t.Fatal("expected single use only for the original target")
	}
	checkPrivate(resume(owner, target))
}
