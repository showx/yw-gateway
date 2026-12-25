package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAdminLANBoundary(t *testing.T) {
	lan := "http://" + testPrivateIP(1) + ":27831"
	ticket := token()
	a := &App{lanBase: lan + "/v1", loc: time.UTC, sessions: map[string]time.Time{digest(ticket): time.Now().Add(time.Hour)}}
	r := a.router()
	settings := lan + "/admin/api/settings"
	for _, tc := range []struct {
		url     string
		status  int
		headers []string
	}{
		{settings, 200, []string{"Origin", lan}},
		{settings, 403, []string{"Origin", "https://other.invalid"}},
		{settings, 403, []string{"Sec-Fetch-Site", "cross-site"}},
		{settings, 403, []string{"X-Forwarded-For", "127.0.0.1"}},
		{lan + "/admin/api/session", 403, []string{"Forwarded", "for=127.0.0.1"}},
		{"http://" + testPrivateIP(2) + ":27831/admin/api/settings", 403, nil},
		{"https://" + testPrivateIP(1) + ":27833/admin/api/settings", 404, nil},
	} {
		w := guideRequest(r, "GET", tc.url, append(tc.headers, "Cookie", cookie+"="+ticket)...)
		if w.Code != tc.status {
			t.Errorf("%s %v returned %d, want %d", tc.url, tc.headers, w.Code, tc.status)
		}
	}
	for _, path := range []string{"setup", "login", "logout"} {
		url := lan + "/admin/api/" + path
		if w := guideRequest(r, "POST", url, "Origin", lan); w.Code != 403 {
			t.Errorf("non-JSON %s returned %d", path, w.Code)
		}
		if w := guideRequest(r, "POST", url, "Content-Type", "application/json", "Origin", "https://other.invalid"); w.Code != 403 {
			t.Errorf("cross-origin %s returned %d", path, w.Code)
		}
	}
	if w := guideRequest(r, "POST", lan+"/admin/api/setup", "Content-Type", "application/json", "Origin", lan); w.Code != 403 {
		t.Errorf("remote setup returned %d", w.Code)
	}
	a.lanBase = ""
	if w := guideRequest(r, "GET", settings, "Cookie", cookie+"="+ticket); w.Code != 403 {
		t.Errorf("LAN disabled, got %d", w.Code)
	}
}

func TestAdminLANLogin(t *testing.T) {
	a := integrationApp(t)
	r := a.router()
	const local = "http://127.0.0.1:27831"
	lan := "http://" + testPrivateIP(1) + ":27831"
	a.lanBase = lan + "/v1"
	request := func(base, path, body string, session *http.Cookie, want int) *httptest.ResponseRecorder {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		req := httptest.NewRequest(method, base+"/admin/api/"+path, strings.NewReader(body))
		req.RemoteAddr = testPrivateIP(2) + ":56789"
		if base == local {
			req.RemoteAddr = "127.0.0.1:56789"
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", base)
		if session != nil {
			req.AddCookie(session)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s got %d, want %d", base, path, w.Code, want)
		}
		return w
	}
	password := `{"password":"` + token() + `"}`
	remote := request(lan, "session", "", nil, 200)
	if readIntegration[integrationJSON](t, remote.Body.Bytes())["setup_blocked"] != true {
		t.Fatal("remote client should be told to initialize on the gateway")
	}
	request(lan, "setup", password, nil, 403)
	request(local, "setup", password, nil, 200)
	for _, base := range []string{lan, "https://" + testPrivateIP(1) + ":27831"} {
		a.lanBase = base + "/v1"
		a.cfg.LANTLS = strings.HasPrefix(base, "https://")
		request(base, "login", `{"password":"wrong"}`, nil, 401)
		request(base, "settings", "", nil, 401)
		login := request(base, "login", password, nil, 200)
		cookies := login.Result().Cookies()
		wantName := cookie
		if a.cfg.LANTLS {
			wantName = "__Secure-" + cookie
		}
		if len(cookies) != 1 || cookies[0].Name != wantName || cookies[0].Path != "/admin/api" ||
			!cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode || cookies[0].Secure != a.cfg.LANTLS {
			t.Fatal("unexpected admin cookie attributes")
		}
		session := request(base, "session", "", cookies[0], 200)
		if readIntegration[integrationJSON](t, session.Body.Bytes())["authenticated"] != true {
			t.Fatal("LAN session not recognized")
		}
		request(base, "settings", "", cookies[0], 200)
		request(base, "logout", "{}", cookies[0], 200)
		request(base, "settings", "", cookies[0], 401)
	}
	a.cfg.LANHTTPCompat = true
	a.cfg.LANUseUsageCert = true
	a.cfg.UsagePort = 27833
	a.usageURL = "https://" + testPrivateIP(1) + ":27833/v1/usage/me"
	secure := strings.TrimSuffix(a.lanBase, "/v1")
	plainLogin := request(lan, "login", password, nil, 200).Result().Cookies()[0]
	tlsLogin := request(secure, "login", password, nil, 200).Result().Cookies()[0]
	// Discard the live indexes. Restored sessions must retain the original
	// transport binding even when an attacker renames a copied cookie.
	if err := a.loadPortalSessions(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		base, usage string
		ticket      *http.Cookie
	}{
		{lan, a.usageURL, plainLogin}, {secure, a.lanBase + "/usage/me", tlsLogin},
	} {
		settings := request(tc.base, "settings", "", tc.ticket, 200)
		data := readIntegration[integrationJSON](t, settings.Body.Bytes())
		if data["lan_base"] != tc.base+"/v1" || data["codex_usage_url"] != tc.usage {
			t.Error("incorrect LAN settings for " + tc.base)
		}
	}
	request(secure, "settings", "", plainLogin, 401)
	request(lan, "settings", "", tlsLogin, 401)
	request(secure, "settings", "", &http.Cookie{Name: tlsLogin.Name, Value: plainLogin.Value}, 401)
	request(lan, "settings", "", &http.Cookie{Name: plainLogin.Name, Value: tlsLogin.Value}, 401)
	request(lan, "logout", "{}", plainLogin, 200)
	request(lan, "settings", "", plainLogin, 401)
	request(secure, "settings", "", tlsLogin, 200)
	request(secure, "logout", "{}", tlsLogin, 200)
}
