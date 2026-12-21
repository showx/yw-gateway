package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

var (
	deviceOrigin = "https://" + testPrivateIP(1) + ":27833"
	devicePeerIP = testPrivateIP(2)
	devicePeer   = devicePeerIP + ":4102"
)

func deviceRouter(t *testing.T, a *App) http.Handler {
	t.Helper()
	t.Chdir(t.TempDir())
	a.usageURL = deviceOrigin + "/v1/usage/me"
	a.employeeOAuth.openLogin = func(context.Context, string) (loginRPC, error) { return &employeeDeviceStub{}, nil }
	t.Cleanup(func() { a.employeeOAuth.cancelAll("") })
	return a.router()
}

func devicePost(t *testing.T, h http.Handler, peer, path, body string, want int) []byte {
	t.Helper()
	r := httptest.NewRequest("POST", deviceOrigin+"/authorize/api/device/"+path, strings.NewReader(body))
	r.RemoteAddr = peer
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", deviceOrigin)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != want || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Set-Cookie") != "" {
		t.Fatalf("device %s got %d, expected %d without cache or cookies", path, w.Code, want)
	}
	return w.Body.Bytes()
}

func beginDevice(t *testing.T, a *App, h http.Handler) (string, *pendingLogin) {
	t.Helper()
	start := readIntegration[loginState](t, devicePost(t, h, devicePeer, "start", "{}", 200))
	if start.Status != "waiting" || start.Method != "device" || !validDeviceLogin(start.AuthURL, start.UserCode) {
		t.Fatal("missing device challenge")
	}
	m := &a.employeeOAuth
	m.Lock()
	j := m.jobs[start.ID]
	m.Unlock()
	if j == nil {
		t.Fatal("no device job")
	}
	select {
	case <-j.done:
	case <-time.After(2 * time.Second):
		t.Fatal("device login did not finish")
	}
	return fmt.Sprintf(`{"id":%q}`, start.ID), j
}

func TestDeviceLoginTransport(t *testing.T) {
	plain := "http://" + testPrivateIP(1) + ":27831"
	a := &App{lanBase: plain + "/v1"}
	h := deviceRouter(t, a)
	for _, tc := range []struct{ base, origin, content, forwarded string }{
		{plain, "", "application/json", ""},
		{deviceOrigin, "https://elsewhere.invalid", "application/json", ""},
		{deviceOrigin, deviceOrigin, "text/plain", ""},
		{deviceOrigin, deviceOrigin, "application/json", testPrivateIP(4)},
	} {
		r := httptest.NewRequest("POST", tc.base+"/authorize/api/device/start", strings.NewReader("{}"))
		r.RemoteAddr = devicePeer
		r.Header.Set("Content-Type", tc.content)
		r.Header.Set("Origin", tc.origin)
		if tc.forwarded != "" {
			r.Header.Set("X-Forwarded-For", tc.forwarded)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Fatalf("untrusted device request returned %d", w.Code)
		}
	}
}

func TestDeviceLoginIsolation(t *testing.T) {
	a := &App{}
	h := deviceRouter(t, a)
	post := func(path, body string, want int) []byte {
		t.Helper()
		return devicePost(t, h, devicePeer, path, body, want)
	}
	for _, body := range []string{`{"employee_id":1}`, `{"channel_id":1}`, `{"key":"x"}`, `null`, `{}{}`} {
		post("start", body, 400)
	}
	post("start?key=invalid", "{}", 400)
	post("status", `{"id":"bad"}`, 400)
	id, j := beginDevice(t, a, h)
	post("start", "{}", 429)
	post("confirm", `{"channel_id":1,`+id[1:], 400)
	post("confirm", `{"email":"other@example.invalid",`+id[1:], 400)
	foreign := testPrivateIP(3) + ":4102"
	hidden := readIntegration[loginState](t, devicePost(t, h, foreign, "status", id, 200))
	if hidden.Status != "expired" || hidden.Email != "" || hidden.UserCode != "" {
		t.Fatal("device login exposed to another peer")
	}
	devicePost(t, h, foreign, "cancel", id, 200)
	devicePost(t, h, foreign, "confirm", id, 409)
	s := readIntegration[loginState](t, post("status", id, 200))
	if s.Status != "authorized" || s.Email != "demo@example.invalid" || s.Plan != "pro" ||
		s.Quota != nil || s.AuthURL != "" || s.UserCode != "" {
		t.Fatal("invalid account preview")
	}
	dir, err := profileDir(j.profile)
	if err != nil {
		t.Fatal(err)
	}
	post("cancel", id, 200)
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("cancel did not remove temporary profile")
	}
	post("confirm", id, 409)
	if readIntegration[loginState](t, post("status", id, 200)).Status != "expired" {
		t.Fatal("cancelled attempt was still visible")
	}
}

func TestDeviceLoginCannotUseEmployeeAttempt(t *testing.T) {
	a := &App{}
	h := deviceRouter(t, a)
	m := &a.employeeOAuth
	m.Lock()
	j, err := m.newDeviceJob("employee:7:key:9", "revision", 3, 7)
	m.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	m.wait(j, &employeeDeviceStub{}, "expected")
	id := fmt.Sprintf(`{"id":%q}`, j.state.ID)
	if state := readIntegration[loginState](t, devicePost(t, h, devicePeer, "status", id, 200)); state.Status != "expired" || state.Email != "" {
		t.Fatal("keyless flow read a private login")
	}
	devicePost(t, h, devicePeer, "confirm", id, 409)
	devicePost(t, h, devicePeer, "cancel", id, 200)
	if m.status(j.state.ID, j.owner).Status != "authorized" {
		t.Fatal("keyless flow changed a private login")
	}
}

func TestDeviceLoginSanitizesStartupError(t *testing.T) {
	a := &App{}
	h := deviceRouter(t, a)
	a.employeeOAuth.openLogin = func(context.Context, string) (loginRPC, error) {
		return nil, errors.New("private-sentinel")
	}
	data := devicePost(t, h, devicePeer, "start", "{}", 502)
	if strings.Contains(string(data), "private-sentinel") || len(a.employeeOAuth.jobs) != 0 {
		t.Fatal("failed startup leaked internal details or left a job")
	}
}

func TestDeviceLoginMySQL(t *testing.T) {
	a := integrationApp(t)
	h := deviceRouter(t, a)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// A previously bound account with the same email must not be replaced.
	e := Employee{Enabled: true, Name: "owner", ChannelIDs: []uint64{}}
	check(a.db.Create(&e).Error)
	existing := Channel{Name: "personal", OwnerEmployeeID: &e.ID, AuthType: "chatgpt", Email: "demo@example.invalid", Enabled: true, ChatProfile: "original"}
	check(a.db.Create(&existing).Error)
	e.ChannelIDs = []uint64{existing.ID}
	check(a.db.Model(&e).Select("ChannelIDs").Updates(&e).Error)
	id, j := beginDevice(t, a, h)
	var count int64
	check(a.db.Model(&Channel{}).Count(&count).Error)
	if count != 1 {
		t.Fatal("unconfirmed grant created a channel")
	}
	result := devicePost(t, h, devicePeer, "confirm", id, 200)
	if string(result) != `{"ok":true}` {
		t.Fatal("confirmation exposed channel details")
	}
	devicePost(t, h, devicePeer, "confirm", id, 409)
	devicePost(t, h, devicePeer, "cancel", id, 200)
	dir, err := profileDir(j.profile)
	check(err)
	_, err = os.Stat(dir)
	check(err)
	var channels []Channel
	check(a.db.Order("id").Find(&channels).Error)
	if len(channels) != 2 || channels[0].ChatProfile != "original" || !channels[0].Enabled {
		t.Fatal("an existing channel changed or a replay created another channel")
	}
	added := channels[1]
	if added.Enabled || added.OwnerEmployeeID != nil || added.AuthType != "chatgpt" || added.Protocol != "openai" ||
		added.Email != existing.Email || added.Plan != "pro" || added.ChatProfile != j.profile || strings.Contains(added.Name, added.Email) {
		t.Fatal("expected a disabled, unassigned account from the verified login")
	}
	var owner Employee
	check(a.db.First(&owner, e.ID).Error)
	check(a.db.Model(&Model{}).Where("channel_id=?", added.ID).Count(&count).Error)
	if !slices.Equal(owner.ChannelIDs, e.ChannelIDs) || count != 0 {
		t.Fatal("login granted access or models")
	}
	ticket := token()
	a.sessions[digest(ticket)] = time.Now().Add(time.Minute)
	audit := loginRequest(t, h, ticket, "GET", "audit?resource=channel&action=device_login", "", 200)
	page := readIntegration[struct{ Items []AuditEvent }](t, audit)
	if len(page.Items) != 1 || page.Items[0].TargetID != added.ID || page.Items[0].Status != 200 || page.Items[0].CreatedAt.IsZero() {
		t.Fatal("missing or duplicate authorization audit")
	}
	for _, secret := range []string{j.profile, j.state.ID, added.Email, devicePeerIP, "DEMO-1234"} {
		if strings.Contains(string(audit), secret) {
			t.Fatal("sensitive data leaked to audit")
		}
	}
}
