package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLANMigrationConfig(t *testing.T) {
	t.Chdir(t.TempDir())
	common := "port: 27831\nusage_port: 27833\nconcurrency: 5\ntimeout: 300\ntimezone: Asia/Shanghai\n"
	lan := "lan_ip: " + testPrivateIP(3) + "\n"
	tlsOn := "lan_tls: true\n"
	shared := "lan_tls_use_usage_cert: true\n"
	compat := "lan_http_compat: true\n"
	for _, tc := range []struct {
		fields           string
		valid, dedicated bool
	}{
		{lan, true, true}, {lan + tlsOn, true, false},
		{lan + tlsOn + shared, true, true}, {lan + tlsOn + shared + compat, true, true},
		{tlsOn + shared, false, false}, {lan + compat, false, false}, {lan + shared, false, false},
	} {
		if err := os.WriteFile("config.yaml", []byte(common+tc.fields), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := readConfig()
		if (err == nil) != tc.valid || tc.valid && cfg.usesUsageListener() != tc.dedicated {
			t.Errorf("settings %q: dedicated=%t err=%v", tc.fields, cfg.usesUsageListener(), err)
		}
	}
}

func TestLANMigrationIdentity(t *testing.T) {
	dir, ip := t.TempDir(), testPrivateIP(10)
	app := &App{cfg: Config{LAN: ip, Port: 27831, LANTLS: true, LANUseUsageCert: true, LANHTTPCompat: true}}
	noBind := func(string, string) (net.Listener, error) {
		t.Fatal("bound without a valid shared identity")
		return nil, nil
	}
	if _, err := app.listenLAN(dir, noBind); err == nil {
		t.Fatal("missing cert accepted")
	}
	if _, err := os.Stat(filepath.Join(dir, usageTLSFile)); !os.IsNotExist(err) {
		t.Fatal("unexpected certificate creation")
	}
	cfg, ca, err := usageTLSConfig(dir, ip, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	l, err := app.listenLAN(dir, func(string, string) (net.Listener, error) { return net.Listen("tcp4", "127.0.0.1:0") })
	if err != nil {
		t.Fatal(err)
	}
	server := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })}
	go server.Serve(l)
	defer server.Close()
	defer l.Close()
	if !bytes.Equal(ca, app.usageCA) || app.sharedTLS == nil || app.usageCert == nil || app.usageCert.Legacy ||
		app.lanCertExpiry == nil || !app.lanCertExpiry.Equal(app.usageCert.Expires) || !strings.HasPrefix(app.lanBase, "https://") {
		t.Fatal("shared certificate metadata")
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		t.Fatal("invalid exported CA")
	}
	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 3 * time.Second}, "tcp4", l.Addr().String(), &tls.Config{RootCAs: roots, ServerName: ip})
	if err != nil {
		t.Fatal(err)
	}
	state := conn.ConnectionState()
	conn.Close()
	if len(state.OCSPResponse) == 0 || !state.PeerCertificates[0].Equal(cfg.Certificates[0].Leaf) {
		t.Fatal("main listener lost identity or OCSP")
	}
	if err := os.WriteFile(filepath.Join(dir, "usage-tls.revoked"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := app.listenLAN(dir, noBind); err == nil {
		t.Fatal("revoked cert accepted")
	}
}

func TestLANMigrationRoutes(t *testing.T) {
	ip := testPrivateIP(5)
	main, usage := ip+":27831", ip+":27833"
	a := &App{cfg: Config{LAN: ip, Port: 27831, UsagePort: 27833, LANTLS: true, LANUseUsageCert: true, LANHTTPCompat: true},
		lanBase: "https://" + main + "/v1", usageURL: "https://" + usage + "/v1/usage/me"}
	router := a.router()
	check := func(addr, host, method, path string, code int, location string) {
		t.Helper()
		local, err := net.ResolveTCPAddr("tcp4", addr)
		if err != nil {
			t.Fatal(err)
		}
		ctx := context.WithValue(context.Background(), http.LocalAddrContextKey, local)
		req := httptest.NewRequestWithContext(ctx, method, host+path, nil)
		req.RemoteAddr = testPrivateIP(12) + ":50100"
		if local.IP.IsLoopback() {
			req.RemoteAddr = "127.0.0.1:50100"
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != code || w.Header().Get("Location") != location {
			t.Errorf("%s <- %s %s%s: status %d redirect %q", addr, method, host, path, w.Code, w.Header().Get("Location"))
		}
		if path == "/guide/info" && code == 200 {
			base, endpoint := a.lanBase, a.lanBase+"/usage/me"
			if host == "http://"+main {
				base, endpoint = host+"/v1", a.usageURL
			}
			if !strings.Contains(w.Body.String(), fmt.Sprintf(`"base":%q`, base)) || !strings.Contains(w.Body.String(), endpoint) {
				t.Error("guide protocol mismatch for " + host)
			}
		}
	}
	plain, secure, old := "http://"+main, "https://"+main, "https://"+usage
	check(usage, old, "GET", "/authorize/", 200, "")
	check(usage, old, "GET", "/v1/usage/me", 401, "")
	for _, host := range []string{old, secure} {
		for _, path := range []string{"/v1/models", "/admin/api/session", "/guide/info", "/health", "/v1/usage/personal"} {
			check(usage, host, "GET", path, 404, "")
		}
		check(usage, host, "POST", "/v1/responses", 404, "")
	}
	check(main, secure, "GET", "/guide/info", 200, "")
	check(main, secure, "GET", "/v1/models", 401, "")
	check(main, secure, "POST", "/v1/responses", 401, "")
	check("127.0.0.1:27831", "http://127.0.0.1:27831", "GET", "/guide/info", 200, "")
	for _, origin := range []string{plain, secure} {
		for _, path := range []string{"/", "/team/", "/usage/", "/guide/", "/guide/info", "/team/api/session", "/guide/mark.svg"} {
			check(main, origin, "GET", path, 200, "")
		}
		check(main, origin, "GET", "/admin/api/settings", 401, "")
		check(main, origin, "GET", "/team", 302, "/team/")
	}
	check(main, secure, "GET", "/authorize/", 200, "")
	check(main, old, "GET", "/authorize/", 403, "")
	check(main, plain, "GET", "/authorize/", 403, "")
	check(main, plain, "GET", "/authorize/?key=secret", 403, "")
	check(main, plain, "POST", "/authorize/api/callback", 403, "")
	check(main, "http://127.0.0.1:27831", "GET", "/", 403, "")
	check(main, plain, "POST", "/admin/api/login", 403, "")
	check(main, plain, "POST", "/team/api/login", 403, "")
	for _, h := range []string{"Origin", "X-Forwarded-Host"} {
		if got := guideRequest(router, "GET", plain+"/admin/api/settings", h, secure); got.Code != 403 {
			t.Errorf("accepted untrusted header %s", h)
		}
	}
	if a.lanHTTPLastSeen.Load() != nil {
		t.Fatal("false plaintext client indication")
	}
	check(main, plain, "POST", "/v1/responses", 401, "")
	check(main, plain, "GET", "/v1/models", 401, "")
	if a.lanHTTPLastSeen.Load() == nil {
		t.Fatal("missing plaintext client indication")
	}
	a.cfg.LANHTTPCompat = false
	check(main, plain, "GET", "/guide/", 403, "")
	check(main, plain, "POST", "/v1/responses", 403, "")
	check(main, secure, "POST", "/v1/responses", 401, "")
	check(usage, old, "GET", "/authorize/", 200, "")
}
