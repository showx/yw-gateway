package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestUsagePackageURL(t *testing.T) {
	const local = "http://127.0.0.1:27831/v1/usage/me"
	const dedicated = "https://gateway.invalid:27832/v1/usage/me"
	a := &App{cfg: Config{Port: 27831}}
	for _, tc := range []struct{ base, separate, want string }{
		{"", "", local},
		{"http://gateway.invalid:27831/v1", "", ""},
		{"https://gateway.invalid:27831/v1", "", "https://gateway.invalid:27831/v1/usage/me"},
		{"http://gateway.invalid:27831/v1", dedicated, dedicated},
	} {
		a.lanBase, a.usageURL = tc.base, tc.separate
		if got := a.codexUsageURL(); got != tc.want {
			t.Errorf("LAN %q, separate %q: got %q, want %q", tc.base, tc.separate, got, tc.want)
		}
	}
}

func TestUsageSettingsPublicCA(t *testing.T) {
	ip := testPrivateIP(1)
	_, ca, err := usageTLSConfig(t.TempDir(), ip, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	ticket := token()
	a := &App{loc: time.UTC, sessions: map[string]time.Time{digest(ticket): time.Now().Add(time.Minute)},
		lanBase: "http://" + ip + ":27831/v1", usageURL: "https://" + ip + ":27833/v1/usage/me", usageCA: ca}
	router := a.router()
	for _, tc := range []struct {
		peer, session string
		want          int
	}{{ip, ticket, 403}, {"127.0.0.1", "", 401}, {"127.0.0.1", ticket, 200}} {
		req := httptest.NewRequest("GET", "http://127.0.0.1:27831/admin/api/settings", nil)
		req.RemoteAddr = tc.peer + ":45101"
		req.AddCookie(&http.Cookie{Name: cookie, Value: tc.session})
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != tc.want || strings.Contains(w.Body.String(), "PRIVATE KEY") || strings.Contains(w.Body.String(), ticket) {
			t.Fatalf("unexpected settings response for %s, status %d", tc.peer, w.Code)
		}
		var result map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if tc.want == 200 {
			if result["codex_usage_ca"] != string(ca) || result["codex_usage_url"] != a.usageURL || result["codex_usage_bundle"] != true {
				t.Fatal("expected the public CA and matching usage endpoint")
			}
		} else if _, found := result["codex_usage_ca"]; found {
			t.Fatal("settings leaked to an unauthorized client")
		}
	}
}

func TestUsagePackageDownload(t *testing.T) {
	ip := net.IPv4(10, 4, 3, 2).String()
	_, ca, err := usageTLSConfig(t.TempDir(), ip, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	base, endpoint := "http://"+ip+":27831/v1", "https://"+ip+":27832/v1/usage/me"
	ticket := token()
	a := &App{sessions: map[string]time.Time{digest(ticket): time.Now().Add(time.Minute)}}
	router := a.router()
	const local = "127.0.0.1"
	get := func(peer, session string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest("GET", "http://127.0.0.1:27831/admin/api/usage-package", nil)
		req.RemoteAddr = peer + ":45101"
		if session != "" {
			req.AddCookie(&http.Cookie{Name: cookie, Value: session})
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != want || want != 200 && w.Header().Get("Content-Disposition") != "" {
			t.Fatalf("unexpected package download: status %d, want %d", w.Code, want)
		}
		return w
	}
	get(local, ticket, 404)
	a.lanBase, a.usageURL = base, endpoint
	get(local, ticket, 404)
	a.usageCA = ca
	get(local, "", 401)
	get(local, "invalid", 401)
	get(ip, ticket, 403)
	w := get(local, ticket, 200)
	if w.Header().Get("Content-Type") != "application/zip" || w.Header().Get("Cache-Control") != "no-store" ||
		w.Header().Get("Content-Disposition") != `attachment; filename="YW-Codex-Usage.zip"` {
		t.Fatal("missing private download headers")
	}
	z, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"usage-ca.pem": true, "usage-client.ps1": true, "配置余量.cmd": true, "README.txt": true}
	files := map[string]string{}
	for _, f := range z.File {
		if !want[f.Name] || !f.Mode().IsRegular() {
			t.Fatalf("unexpected or duplicate ZIP entry %q", f.Name)
		}
		delete(want, f.Name)
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		text := string(b)
		if strings.Contains(text, "PRIVATE KEY") || strings.Contains(text, ticket) || strings.Contains(text, "__YW_") {
			t.Fatalf("sensitive data or unresolved placeholder in %s", f.Name)
		}
		files[f.Name] = text
	}
	if len(want) != 0 || files["usage-ca.pem"] != string(ca) {
		t.Fatal("missing package file or incorrect public CA")
	}
	hash := fmt.Sprintf("%X", sha256.Sum256(ca))
	for _, name := range []string{"usage-client.ps1", "README.txt"} {
		s := files[name]
		if !utf8.ValidString(s) || !strings.HasPrefix(s, "\ufeff") || strings.ContainsAny(strings.ReplaceAll(s, "\r\n", ""), "\r\n") ||
			!strings.Contains(s, base) || !strings.Contains(s, endpoint) || !strings.Contains(s, hash) {
			t.Fatalf("missing deployment values or invalid Windows text encoding in %s", name)
		}
	}
	ps := files["usage-client.ps1"]
	if !strings.Contains(ps, "$gateway = '"+base+"'") || !strings.Contains(ps, "$endpoint = '"+endpoint+"'") ||
		!strings.Contains(ps, "$fingerprint = '"+hash+"'") || !strings.Contains(files["配置余量.cmd"], `-File "%~dp0usage-client.ps1"`) {
		t.Fatal("incorrect PowerShell configuration or launcher")
	}
}

func TestUsagePackageDedicatedPort(t *testing.T) {
	ip := net.IPv4(10, 4, 3, 2).String()
	a := &App{cfg: Config{LAN: ip, Port: 27831, UsagePort: 27832}}
	router := a.router()
	// httptest sets TLS from the request URL. No real port or key is needed.
	check := func(method, url string, want int) {
		t.Helper()
		req := httptest.NewRequest(method, url, nil)
		req.RemoteAddr = net.IPv4(10, 4, 3, 1).String() + ":45101"
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != want {
			t.Errorf("%s %s: got %d, want %d", method, url, w.Code, want)
		}
	}
	usage := "https://" + ip + ":27832"
	check("GET", usage+"/v1/usage/me", 401)
	for _, method := range []string{"POST", "HEAD", "OPTIONS", "PUT", "DELETE"} {
		check(method, usage+"/v1/usage/me", 404)
	}
	for _, path := range []string{"/", "/health", "/usage/", "/v1/models", "/v1/usage/personal", "/admin/api/usage-package", "/team/api/session"} {
		check("GET", usage+path, 404)
	}
	check("POST", usage+"/v1/responses", 404)
	check("GET", "https://127.0.0.1:27831/v1/models", 404)
	// The normal API still reaches its own authentication on either transport.
	check("GET", "http://"+ip+":27831/v1/models", 401)
	a.cfg.LANTLS = true
	check("GET", "https://"+ip+":27831/v1/models", 401)
}
