package main

import (
	"context"
	"errors"
	"fmt"
	"net"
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

func requireCallbackPort(t *testing.T) {
	t.Helper()
	l, err := net.Listen("tcp4", callbackAddress)
	if err != nil {
		t.Skipf("local callback port unavailable: %v", err)
	}
	l.Close()
}

func deviceRouter(t *testing.T, a *App) http.Handler {
	t.Helper()
	t.Chdir(t.TempDir())
	a.usageURL = deviceOrigin + "/v1/usage/me"
	a.employeeOAuth.openLogin = employeeBrowser(nil)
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
	j := employeeBrowserJob(t, a, devicePost(t, h, devicePeer, "start", "{}", 200))
	waitEmployeeBrowser(t, j)
	return fmt.Sprintf(`{"id":%q}`, j.state.ID), j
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
	requireCallbackPort(t)
	a := &App{}
	h := deviceRouter(t, a)
	post := func(path, body string, want int) []byte {
		t.Helper()
		return devicePost(t, h, devicePeer, path, body, want)
	}
	for _, body := range []string{`{"employee_id":1}`, `{"channel_id":1}`, `{"method":"device"}`, `{"key":"x"}`, `null`, `{}{}`} {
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

func TestEmployeeBrowserCallback(t *testing.T) {
	requireCallbackPort(t)
	a := &App{}
	h := deviceRouter(t, a)
	post := func(path, body string, want int) []byte {
		t.Helper()
		return devicePost(t, h, devicePeer, path, body, want)
	}
	m := &a.employeeOAuth
	release := make(chan struct{})
	m.openLogin = employeeBrowser(release)
	sent := 0
	m.callbackTransport = callbackRoundTrip(func(r *http.Request) (*http.Response, error) {
		sent++
		if r.URL.Host != callbackAddress || r.URL.Path != callbackPath || r.URL.RawQuery != employeeCallbackQuery || len(r.Header) != 0 {
			t.Fatal("expected only code and state delivered to the local listener")
		}
		if sent == 1 {
			return nil, errors.New("private failure " + testCode)
		}
		return mockResponse(200, ""), nil
	})
	j := employeeBrowserJob(t, a, post("start", "{}", 200))
	id := fmt.Sprintf(`{"id":%q}`, j.state.ID)
	body := employeeCallbackBody(j, "http://localhost:1455/auth/callback?"+employeeCallbackQuery+"&scope=email")
	check := func(body string, want int) {
		t.Helper()
		raw := string(post("callback", body, want))
		if strings.Contains(raw, testCode) || strings.Contains(raw, testState) || strings.Contains(raw, "设备码") || want == 200 && raw != `{"ok":true}` {
			t.Fatal("unexpected callback reply")
		}
	}
	check(`{"channel_id":1,`+body[1:], 400)
	check(`{"id":"bad","callback":"invalid"}`, 400)
	for _, invalid := range []string{testCode, "code=" + testCode, employeeCallbackQuery + "x", "https://example.invalid/?" + employeeCallbackQuery} {
		check(employeeCallbackBody(j, invalid), 400)
	}
	devicePost(t, h, testPrivateIP(3)+":4102", "callback", body, 409)
	m.Lock()
	expiry := j.state.ExpiresAt
	j.state.ExpiresAt = time.Now().Add(-time.Minute)
	m.Unlock()
	check(body, 409)
	m.Lock()
	j.state.ExpiresAt = expiry
	m.Unlock()
	if sent != 0 {
		t.Fatal("invalid callback reached the listener")
	}
	check(body, 502)
	check(body, 200)
	check(body, 409)
	s := readIntegration[loginState](t, post("status", id, 200))
	if sent != 2 || s.Status != "waiting" || !s.CallbackSubmitted || s.Email != "" || s.AuthURL != "" || s.UserCode != "" {
		t.Fatal("callback delivery must wait for official verification and must not expose the login URL")
	}
	post("confirm", id, 409)
	close(release)
	waitEmployeeBrowser(t, j)
	s = readIntegration[loginState](t, post("status", id, 200))
	if s.Status != "authorized" || s.Email != "demo@example.invalid" || s.ManualCallback || j.authURL != "" {
		t.Fatal("official login did not replace the challenge with the account preview")
	}
	check(body, 409)
	post("cancel", id, 200)
	check(body, 409)
}

func TestEmployeeBrowserListenerBusy(t *testing.T) {
	l, err := net.Listen("tcp4", callbackAddress)
	if err != nil {
		t.Skipf("local callback port unavailable: %v", err)
	}
	defer l.Close()
	a := &App{}
	h := deviceRouter(t, a)
	if data := devicePost(t, h, devicePeer, "start", "{}", 409); strings.Contains(string(data), "设备码") {
		t.Fatal("portal error offered unavailable device login")
	}
}

func TestEmployeeBrowserListenerExclusion(t *testing.T) {
	requireCallbackPort(t)
	ticket := token()
	a := &App{sessions: map[string]time.Time{digest(ticket): time.Now().Add(time.Minute)}}
	h := deviceRouter(t, a)
	// No real listener is open during the mock. The gateway must serialize
	// browser starts even before the CLI has bound the port.
	a.employeeOAuth.openLogin = employeeBrowser(make(chan struct{}))
	a.oauth.openLogin = employeeBrowser(make(chan struct{}))
	t.Cleanup(func() { a.oauth.cancelAll("") })
	j := employeeBrowserJob(t, a, devicePost(t, h, devicePeer, "start", "{}", 200))
	devicePost(t, h, testPrivateIP(3)+":4102", "start", "{}", 409)
	loginRequest(t, h, ticket, "POST", "oauth/chatgpt/start", "{}", 409)
	devicePost(t, h, devicePeer, "cancel", fmt.Sprintf(`{"id":%q}`, j.state.ID), 200)

	admin := readIntegration[loginState](t, loginRequest(t, h, ticket, "POST", "oauth/chatgpt/start", "{}", 200))
	devicePost(t, h, testPrivateIP(4)+":4102", "start", "{}", 409)
	loginRequest(t, h, ticket, "DELETE", "oauth/chatgpt/"+admin.ID, "{}", 200)
	// A busy response must allow an immediate retry from the same peer.
	employeeBrowserJob(t, a, devicePost(t, h, testPrivateIP(4)+":4102", "start", "{}", 200))
}

func TestDeviceLoginCannotUseEmployeeAttempt(t *testing.T) {
	requireCallbackPort(t)
	a := &App{}
	h := deviceRouter(t, a)
	m := &a.employeeOAuth
	m.Lock()
	j, err := a.newEmployeeLoginJob("employee:7:key:9", "revision", 3, 7)
	m.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	m.wait(j, &loginStub{}, "expected")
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
	requireCallbackPort(t)
	a := &App{}
	h := deviceRouter(t, a)
	a.employeeOAuth.openLogin = func(context.Context, string) (loginRPC, error) {
		return nil, errors.New("private-sentinel")
	}
	data := devicePost(t, h, devicePeer, "start", "{}", 502)
	if strings.Contains(string(data), "private-sentinel") || strings.Contains(string(data), "设备码") || len(a.employeeOAuth.jobs) != 0 {
		t.Fatal("failed startup leaked internal details or left a job")
	}
	a.employeeOAuth.openLogin = func(context.Context, string) (loginRPC, error) {
		return &employeeBrowserStub{authURL: strings.Replace(mockLoginURL(), "S256", "plain", 1)}, nil
	}
	data = devicePost(t, h, testPrivateIP(3)+":4102", "start", "{}", 502)
	if strings.Contains(string(data), testState) || len(a.employeeOAuth.jobs) != 0 {
		t.Fatal("unsafe login URL exposed or retained")
	}
}

func TestDeviceLoginMySQL(t *testing.T) {
	requireCallbackPort(t)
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
	for _, secret := range []string{j.profile, j.state.ID, added.Email, devicePeerIP, testState, testCode} {
		if strings.Contains(string(audit), secret) {
			t.Fatal("sensitive data leaked to audit")
		}
	}
}
