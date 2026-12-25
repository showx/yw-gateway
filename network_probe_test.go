package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestNetworkProbeProxySelection(t *testing.T) {
	for _, tc := range []struct {
		env  []string
		want string
	}{
		{nil, "direct"},
		{[]string{"HTTPS_PROXY=127.0.0.1:8080", "ALL_PROXY=socks5://other:1080"}, "http://127.0.0.1:8080"},
		{[]string{"HTTP_PROXY=http://localhost:9000", "ALL_PROXY=socks5h://localhost"}, "socks5h://localhost:1080"},
		{[]string{"HTTP_PROXY=http://[::1]:7890"}, "http://[::1]:7890"},
		{[]string{"HTTPS_PROXY=https://example.invalid", "NO_PROXY=example.invalid"}, "https://example.invalid:443"},
		{[]string{"HTTPS_PROXY=http://example.invalid", "NO_PROXY=chatgpt.com:443,localhost"}, "direct"},
		{[]string{"ALL_PROXY=socks5://localhost:9876", "NO_PROXY=*"}, "direct"},
		{[]string{"HTTPS_PROXY=http://secret@localhost:7890"}, "unsupported"},
		{[]string{"HTTPS_PROXY=ftp://localhost:7890"}, "unsupported"},
		{[]string{"ALL_PROXY=http://localhost:7890/path"}, "unsupported"},
		{[]string{"HTTPS_PROXY=http://localhost:65536"}, "unsupported"},
		{[]string{"HTTPS_PROXY=http://:"}, "unsupported"},
	} {
		p, valid := probeProxy(tc.env)
		got := "direct"
		if !valid {
			got = "unsupported"
		} else if p != nil {
			got = p.String()
		}
		if got != tc.want {
			t.Errorf("%v got %s, want %s", tc.env, got, tc.want)
		}
	}
}

func TestNetworkProbeHandshake(t *testing.T) {
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("unexpected HTTP payload after TLS handshake")
	}))
	defer upstream.Close()
	roots := x509.NewCertPool()
	roots.AddCert(upstream.Certificate())
	target := upstream.Listener.Addr().String()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	s := measureNetwork(ctx, nil, target, roots)
	if s.Status != "ok" || s.Route != "direct" || s.TCPMS == nil || s.TLSMS == nil || s.DNSMS != nil || s.TunnelMS != nil || s.Stage != "" {
		t.Fatalf("direct %+v", s)
	}
	s = measureNetwork(ctx, nil, target, x509.NewCertPool())
	if s.Status != "failed" || s.Stage != "tls" || s.TLSMS != nil {
		t.Fatalf("untrusted TLS %+v", s)
	}
	// Terminate TLS directly inside the mock proxy so no real target is dialed.
	for _, scheme := range []string{"http", "https", "socks5"} {
		t.Run(scheme, func(t *testing.T) {
			l, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			result := make(chan error, 1)
			go func() {
				result <- serveProbeProxy(l, scheme, target, upstream.TLS)
			}()
			addr := l.Addr().String()
			if scheme == "http" {
				addr = strings.Replace(addr, "127.0.0.1", "localhost", 1)
			}
			s := measureNetwork(ctx, []string{"HTTPS_PROXY=" + scheme + "://" + addr}, target, roots)
			if s.Status != "ok" || s.Route != "proxy" || s.TCPMS == nil || s.TunnelMS == nil || s.TLSMS == nil ||
				(s.DNSMS != nil) != (scheme == "http") {
				t.Fatalf("tunnel %+v", s)
			}
			if err := <-result; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func serveProbeProxy(l net.Listener, scheme, target string, cfg *tls.Config) error {
	c, err := l.Accept()
	if err != nil {
		return err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(4 * time.Second))
	if scheme == "socks5" {
		var b [10]byte
		if _, err := io.ReadFull(c, b[:3]); err != nil || b[0] != 5 || b[1] != 1 || b[2] != 0 {
			return fmt.Errorf("unexpected SOCKS authentication")
		}
		c.Write([]byte{5, 0})
		if _, err := io.ReadFull(c, b[:]); err != nil || b[1] != 1 || b[3] != 1 {
			return fmt.Errorf("expected IPv4 CONNECT")
		}
		b[1] = 0
		c.Write(b[:])
	} else {
		if scheme == "https" {
			c = tls.Server(c, cfg)
		}
		r, err := http.ReadRequest(bufio.NewReader(c))
		if err != nil || r.Method != "CONNECT" || r.Host != target || len(r.Header) != 0 {
			return fmt.Errorf("expected CONNECT without credentials or extra headers, err=%v", err)
		}
		io.WriteString(c, "HTTP/1.1 200 OK\r\n\r\n")
	}
	dest := tls.Server(c, cfg)
	if err := dest.Handshake(); err != nil {
		return err
	}
	if n, _ := dest.Read(make([]byte, 1)); n > 0 {
		return fmt.Errorf("unexpected payload")
	}
	return nil
}

func TestNetworkProbeTunnelFailure(t *testing.T) {
	for _, timeout := range []bool{false, true} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if timeout {
				<-r.Context().Done()
				return
			}
			http.Error(w, "raw proxy diagnostic", http.StatusProxyAuthRequired)
		}))
		ctx, cancel := context.WithTimeout(t.Context(), 350*time.Millisecond)
		s := measureNetwork(ctx, []string{"HTTPS_PROXY=" + srv.URL}, "127.0.0.1:443", nil)
		cancel()
		srv.Close()
		want := "failed"
		if timeout {
			want = "timeout"
		}
		b, _ := json.Marshal(s)
		if s.Status != want || s.Stage != "tunnel" || s.TunnelMS != nil || s.TLSMS != nil ||
			strings.Contains(string(b), "127.0.0.1") || strings.Contains(string(b), "diagnostic") {
			t.Errorf("unexpected failure response %s", b)
		}
	}
}

func TestNetworkProbeAdminAndThrottle(t *testing.T) {
	// A proxy with credentials must short-circuit before opening any socket.
	t.Setenv("HTTPS_PROXY", "http://fixture@127.0.0.1:1234")
	t.Setenv("NO_PROXY", "")
	ticket := token()
	a := &App{sessions: map[string]time.Time{digest(ticket): time.Now().Add(time.Hour)}}
	r := a.router()
	const path = "http://127.0.0.1:27831/admin/api/network"
	for _, m := range []string{"GET", "POST"} {
		u := path
		if m == "POST" {
			u += "/probe"
		}
		if w := guideRequest(r, m, u, "Content-Type", "application/json"); w.Code != 401 {
			t.Fatalf("unprotected %s returned %d", m, w.Code)
		}
	}
	auth := []string{"Cookie", cookie + "=" + ticket, "Content-Type", "application/json"}
	w := guideRequest(r, "GET", path, auth...)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"samples":[]`) {
		t.Fatalf("initial status %s", w.Body)
	}
	now := time.Now()
	for i := 1; i <= probeHistory; i++ {
		a.network.samples = append(a.network.samples, networkSample{At: now.Add(-time.Duration(i) * time.Minute), Status: "ok"})
	}
	if w := guideRequest(r, "POST", path+"/probe", auth...); w.Code != 200 {
		t.Fatalf("probe returned %d", w.Code)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		a.network.onRequest()
		w = guideRequest(r, "GET", path, auth...)
		var status struct {
			Running  bool            `json:"running"`
			Samples  []networkSample `json:"samples"`
			Cooldown int64           `json:"cooldown_ms"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil || time.Now().After(deadline) {
			t.Fatal("invalid or stalled probe")
		}
		if !status.Running {
			if status.Cooldown <= 0 || len(status.Samples) != probeHistory || status.Samples[0].Status != "unsupported" ||
				status.Samples[1].Status != "ok" || strings.Contains(w.Body.String(), "fixture") {
				t.Fatal("invalid cooldown, history or redaction")
			}
			break
		}
		time.Sleep(time.Millisecond)
	}
	guideRequest(r, "POST", path+"/probe", auth...)
	a.network.mu.Lock()
	duplicate := a.network.running || a.network.samples[1].Status != "ok"
	a.network.mu.Unlock()
	if duplicate {
		t.Error("manual cooldown ignored")
	}
	older, newest := a.network.near(now.Add(-55*time.Second)), a.network.near(now)
	if a.network.near(now.Add(2*time.Minute)) != nil || older == nil || older.Status != "ok" || newest == nil || newest.Status != "unsupported" {
		t.Error("incorrect request association")
	}
}
