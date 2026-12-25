package main

import (
	"bufio"
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/net/http/httpproxy"
	"golang.org/x/net/proxy"
)

const (
	probeDestination = "chatgpt.com:443"
	probeCooldown    = 10 * time.Second
	probeHistory     = 60
)

// Only completed stages have a duration. Keep errors, addresses, environment
// variables and connection metadata out of both API responses and call logs.
type networkSample struct {
	At       time.Time `json:"at"`
	Route    string    `json:"route"`
	Status   string    `json:"status"`
	Stage    string    `json:"stage,omitempty"`
	TotalMS  int64     `json:"total_ms"`
	DNSMS    *int64    `json:"dns_ms,omitempty"`
	TCPMS    *int64    `json:"tcp_ms,omitempty"`
	TunnelMS *int64    `json:"tunnel_ms,omitempty"`
	TLSMS    *int64    `json:"tls_ms,omitempty"`
}

type networkMonitor struct {
	mu      sync.Mutex
	running bool
	samples []networkSample // newest first, immutable after publication
}

func (a *App) networkStatus(c *gin.Context) {
	m := &a.network
	m.mu.Lock()
	running := m.running
	samples := append([]networkSample{}, m.samples...)
	m.mu.Unlock()
	var cooldown int64
	if len(samples) > 0 {
		cooldown = max(0, (probeCooldown - time.Since(samples[0].At)).Milliseconds())
	}
	c.JSON(http.StatusOK, gin.H{"samples": samples, "running": running, "cooldown_ms": cooldown})
}

func (a *App) probeNetwork(c *gin.Context) {
	a.network.start(probeCooldown)
	a.networkStatus(c)
}

// Activity triggers at most one sample per minute. Neither a slow proxy nor
// a manual probe can block forwarding or create a queue of pending probes.
func (m *networkMonitor) onRequest() { m.start(time.Minute) }

func (m *networkMonitor) start(interval time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.running || len(m.samples) > 0 && time.Since(m.samples[0].At) < interval {
		return
	}
	m.running = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		sample := measureNetwork(ctx, codexEnv(""), probeDestination, nil)
		m.mu.Lock()
		defer m.mu.Unlock()
		m.samples = append([]networkSample{sample}, m.samples[:min(len(m.samples), probeHistory-1)]...)
		m.running = false
	}()
}

func (m *networkMonitor) near(start time.Time) *networkSample {
	m.mu.Lock()
	defer m.mu.Unlock()
	best := -1
	for i := range m.samples {
		if d := m.samples[i].At.Sub(start).Abs(); d <= 75*time.Second && (best < 0 || d < m.samples[best].At.Sub(start).Abs()) {
			best = i
		}
	}
	if best < 0 {
		return nil
	}
	s := m.samples[best]
	return &s
}

// Use the child's environment, including any eligible Windows loopback
// proxy. Never retry directly after a bad setting or a failed tunnel.
func probeProxy(env []string) (*url.URL, bool) {
	var httpsProxy, allProxy, httpProxy, noProxy string
	for _, entry := range env {
		key, value, _ := strings.Cut(entry, "=")
		switch key {
		case "HTTPS_PROXY":
			httpsProxy = value
		case "ALL_PROXY":
			allProxy = value
		case "HTTP_PROXY":
			httpProxy = value
		case "NO_PROXY":
			noProxy = value
		}
	}
	raw := cmp.Or(httpsProxy, allProxy, httpProxy)
	if raw == "" {
		return nil, true
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	p, err := url.Parse(raw)
	if err != nil || p.Hostname() == "" || p.User != nil || p.Path != "" && p.Path != "/" ||
		p.RawQuery != "" || p.Fragment != "" || strings.HasSuffix(p.Host, ":") {
		return nil, false
	}
	defaults := map[string]string{"http": "80", "https": "443", "socks5": "1080", "socks5h": "1080"}
	if defaults[p.Scheme] == "" {
		return nil, false
	}
	port := cmp.Or(p.Port(), defaults[p.Scheme])
	if v, err := strconv.ParseUint(port, 10, 16); err != nil || v == 0 {
		return nil, false
	}
	p.Host = net.JoinHostPort(p.Hostname(), port)
	cfg := httpproxy.Config{HTTPSProxy: p.String(), NoProxy: noProxy}
	selected, err := cfg.ProxyFunc()(&url.URL{Scheme: "https", Host: probeDestination})
	return selected, err == nil
}

func measureNetwork(ctx context.Context, env []string, target string, roots *x509.CertPool) networkSample {
	p, valid := probeProxy(env)
	s := networkSample{At: time.Now(), Route: "direct"}
	if !valid {
		s.Route, s.Status, s.Stage = "unknown", "unsupported", "config"
		return s
	}
	if p != nil {
		s.Route = "proxy"
	}
	err := s.handshake(ctx, target, p, roots)
	s.TotalMS = time.Since(s.At).Milliseconds()
	var netErr net.Error
	switch {
	case err == nil:
		s.Status, s.Stage = "ok", ""
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		s.Status = "timeout"
	default:
		s.Status = "failed"
	}
	return s
}

func probeMS(start time.Time) *int64 {
	ms := time.Since(start).Milliseconds()
	return &ms
}

// End immediately after validating destination TLS. No upstream HTTP
// request, API key, account data or message is involved.
func (s *networkSample) handshake(ctx context.Context, target string, p *url.URL, roots *x509.CertPool) error {
	firstHop := target
	if p != nil {
		firstHop = p.Host
	}
	s.Stage = "tcp"
	start := time.Now()
	// DialContext resolves the host before racing IPv4/IPv6 connections.
	// Record DNS once and include all subsequent address attempts in TCP.
	trace := &httptrace.ClientTrace{
		DNSStart: func(httptrace.DNSStartInfo) { s.Stage, start = "dns", time.Now() },
		DNSDone: func(v httptrace.DNSDoneInfo) {
			if v.Err == nil {
				s.DNSMS = probeMS(start)
				s.Stage, start = "tcp", time.Now()
			}
		},
	}
	conn, err := (&net.Dialer{}).DialContext(httptrace.WithClientTrace(ctx, trace), "tcp", firstHop)
	if err != nil {
		return err
	}
	defer conn.Close()
	s.TCPMS = probeMS(start)
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			return err
		}
	}
	if p != nil {
		s.Stage, start = "tunnel", time.Now()
		if p.Scheme == "https" {
			secure := tls.Client(conn, &tls.Config{ServerName: p.Hostname(), RootCAs: roots})
			if err := secure.HandshakeContext(ctx); err != nil {
				return err
			}
			conn = secure
		}
		if err := probeTunnel(conn, p, target); err != nil {
			return err
		}
		s.TunnelMS = probeMS(start)
	}
	host, _, err := net.SplitHostPort(target)
	if err != nil {
		return err
	}
	s.Stage, start = "tls", time.Now()
	upstream := tls.Client(conn, &tls.Config{ServerName: host, RootCAs: roots})
	if err := upstream.HandshakeContext(ctx); err != nil {
		return err
	}
	s.TLSMS = probeMS(start)
	return nil
}

// Give the SOCKS client the existing, deadline-bound proxy connection.
type probeSocket struct{ net.Conn }

func (s probeSocket) Dial(_, _ string) (net.Conn, error) { return s.Conn, nil }

func probeTunnel(conn net.Conn, p *url.URL, target string) error {
	if p.Scheme == "socks5" || p.Scheme == "socks5h" {
		d, err := proxy.SOCKS5("tcp", p.Host, nil, probeSocket{conn})
		if err != nil {
			return err
		}
		_, err = d.Dial("tcp", target)
		return err
	}
	if _, err := io.WriteString(conn, "CONNECT "+target+" HTTP/1.1\r\nHost: "+target+"\r\n\r\n"); err != nil {
		return err
	}
	// The caller owns and closes the socket, including any proxy error body.
	r, err := http.ReadResponse(bufio.NewReader(io.LimitReader(conn, 16<<10)), &http.Request{Method: http.MethodConnect})
	if err != nil {
		return err
	}
	if r.StatusCode != http.StatusOK {
		return errors.New("tunnel rejected")
	}
	return nil
}
