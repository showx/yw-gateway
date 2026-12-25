package main

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/gin-gonic/gin"
)

func guideRequest(r http.Handler, method, url string, headers ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, url, nil)
	req.RemoteAddr = net.IPv4(10, 2, 3, 4).String() + ":56789"
	if req.URL.Hostname() == "127.0.0.1" {
		req.RemoteAddr = "127.0.0.1:56789"
	}
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestGuideBoundary(t *testing.T) {
	host := net.IPv4(10, 2, 3, 5).String()
	lan, secure := "http://"+host+":27831", "https://"+host+":27833"
	const local = "http://127.0.0.1:27831"
	a := &App{lanBase: lan + "/v1", usageURL: secure + "/v1/usage/me"}
	r := a.router()
	for _, tc := range []struct {
		url    string
		status int
		asset  string
	}{
		{local + "/", 200, `src="/assets/`},
		{local + "/guide/", 200, "/guide/assets/"},
		{lan + "/", 200, `src="/assets/`},
		{lan + "/mark.svg", 200, "<svg"},
		{lan + "/guide/", 200, "/guide/assets/"},
		{lan + "/guide", 302, ""},
		{lan + "/admin/api/settings", 401, ""},
		{lan + "/guide/assets/index.html", 404, ""},
		{lan + "/guide/files/", 404, ""},
		{secure + "/", 404, ""},
		{secure + "/guide/", 404, ""},
		{secure + "/guide/info", 404, ""},
		{secure + "/guide/files/ChatGPT-Installer.exe", 404, ""},
		{"http://wrong.invalid:27831/", 403, ""},
	} {
		w := guideRequest(r, "GET", tc.url)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.asset) {
			t.Errorf("%s got %d, want %d with %q", tc.url, w.Code, tc.status, tc.asset)
		}
	}
	for path, want := range map[string]int{"/": 200, "/guide/": 200, "/guide/info": 403, "/guide/files/ChatGPT-Installer.exe": 403} {
		w := guideRequest(r, "GET", lan+path, "Sec-Fetch-Mode", "navigate", "Sec-Fetch-Dest", "document", "Sec-Fetch-Site", "cross-site")
		if w.Code != want {
			t.Errorf("cross-site navigation to %s got %d, want %d", path, w.Code, want)
		}
		if guideRequest(r, "GET", lan+path, "Forwarded", "for=127.0.0.1").Code != 403 {
			t.Errorf("forwarded request allowed on %s", path)
		}
	}
}

func TestGuideImageScope(t *testing.T) {
	a := &App{}
	for _, prefix := range []string{"", "/team", "/usage", "/authorize", "/guide"} {
		r := gin.New()
		path := prefix + "/assets/cover.webp"
		a.portalPages(r, fstest.MapFS{strings.TrimPrefix(path, "/"): {Data: []byte("image")}}, prefix)
		w := guideRequest(r, "GET", "http://127.0.0.1:27831"+path)
		allowed := prefix == "" || prefix == "/guide"
		if allowed && (w.Code != 200 || w.Body.String() != "image") || !allowed && w.Code != 404 {
			t.Errorf("%s returned %d", path, w.Code)
		}
	}
}

func TestGuideDownloads(t *testing.T) {
	t.Chdir(t.TempDir())
	const local = "http://127.0.0.1:27831/guide/"
	a := &App{cfg: Config{Port: 27831}}
	r := a.router()
	info := func() map[string]int64 {
		t.Helper()
		w := guideRequest(r, "GET", local+"info")
		var data struct {
			Base     string
			UsageURL string
			Files    map[string]int64
		}
		base := a.lanBase
		if base == "" {
			base = a.apiBase()
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &data) != nil || data.Base != base ||
			data.UsageURL != a.codexUsageURL() || data.Files == nil || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("incorrect guide metadata")
		}
		return data.Files
	}
	if len(info()) != 0 {
		t.Fatal("missing downloads folder should return an empty manifest")
	}
	host := net.IPv4(10, 2, 3, 5).String()
	a.lanBase = "http://" + host + ":27831/v1"
	a.usageURL = "https://" + host + ":27833/v1/usage/me"
	if err := os.Mkdir("downloads", 0700); err != nil {
		t.Fatal(err)
	}
	const name = "Clash-Verge-2.6.0.exe"
	const retired = "YW-Gateway-Windows-x64.zip"
	for _, file := range []string{name, retired, "ignored.zip"} {
		if err := os.WriteFile(filepath.Join("downloads", file), []byte("abcdef"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join("downloads", "ChatGPT-Installer.exe"), 0700); err != nil {
		t.Fatal(err)
	}
	// Windows installations without symlink privileges still exercise the missing-file case.
	if err := os.Symlink("ignored.zip", filepath.Join("downloads", "CC-Switch-4.0.57.msi")); err != nil {
		t.Logf("symlink unavailable: %v", err)
	}
	if files := info(); len(files) != 1 || files[name] != 6 {
		t.Fatalf("unexpected manifest: %v", files)
	}
	files := "http://" + host + ":27831/guide/files/"
	for _, method := range []string{"GET", "HEAD"} {
		if w := guideRequest(r, method, files+retired); w.Code != 404 {
			t.Errorf("%s for retired bundle returned %d", method, w.Code)
		}
	}
	w := guideRequest(r, "GET", files+name)
	if w.Code != 200 || w.Body.String() != "abcdef" {
		t.Fatal("full installer download failed")
	}
	w = guideRequest(r, "HEAD", files+name)
	if w.Code != 200 || w.Body.Len() != 0 || w.Header().Get("Content-Length") != "6" ||
		w.Header().Get("Content-Disposition") != `attachment; filename="`+name+`"` {
		t.Fatal("incorrect HEAD response")
	}
	w = guideRequest(r, "GET", files+name, "Range", "bytes=2-4")
	if w.Code != 206 || w.Body.String() != "cde" || w.Header().Get("Content-Range") != "bytes 2-4/6" {
		t.Fatal("range download failed")
	}
	for _, path := range []string{"ignored.zip", "ChatGPT-Installer.exe", "CC-Switch-4.0.57.msi", "Codex-CLI-0.179.0.tar.gz", "..%5cignored.zip", "%2e%2e%2fignored.zip"} {
		w := guideRequest(r, "GET", files+path)
		if w.Code != 403 && w.Code != 404 {
			t.Errorf("unexpected download status %d for %q", w.Code, path)
		}
	}
}
