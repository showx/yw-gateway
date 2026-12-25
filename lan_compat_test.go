package main

import (
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func lanCompatTestListener(t *testing.T, cfg *tls.Config) net.Listener {
	t.Helper()
	raw, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l := newLANCompatListener(raw, cfg)
	t.Cleanup(func() { _ = l.Close() })
	return l
}

func lanCompatTestDial(t *testing.T, l net.Listener) net.Conn {
	t.Helper()
	c, err := net.DialTimeout("tcp4", l.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func expectLANCompatPeerClosed(t *testing.T, c net.Conn, within time.Duration) {
	t.Helper()
	if err := c.SetReadDeadline(time.Now().Add(within)); err != nil {
		t.Fatal(err)
	}
	var b [1]byte
	_, err := c.Read(b[:])
	var ne net.Error
	if err == nil || (errors.As(err, &ne) && ne.Timeout()) {
		t.Fatalf("expected peer to close, got %v", err)
	}
}

func TestLANCompatConcurrentHTTPAndTLS(t *testing.T) {
	// Use a test-only certificate and a client that verifies its loopback SAN.
	fixture := httptest.NewTLSServer(nil)
	defer fixture.Close()
	l := lanCompatTestListener(t, fixture.TLS.Clone())
	client := fixture.Client()
	client.Timeout = 3 * time.Second
	client.Transport.(*http.Transport).DisableKeepAlives = true
	srv := &http.Server{
		ReadHeaderTimeout: 3 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
			}
			fmt.Fprintf(w, "%s %s %t", r.Method, body, r.TLS != nil)
		}),
	}
	defer srv.Close()
	served := make(chan error, 1)
	go func() { served <- srv.Serve(l) }()

	// A client may preconnect without sending a byte. Other clients must
	// finish before this client's first-byte timeout.
	idle := lanCompatTestDial(t, l)
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			secure := i%2 == 0
			scheme := "http"
			if secure {
				scheme = "https"
			}
			payload := fmt.Sprintf("request-%d", i)
			res, err := client.Post(scheme+"://"+l.Addr().String()+"/chat", "text/plain", strings.NewReader(payload))
			if err != nil {
				t.Error(err)
				return
			}
			defer res.Body.Close()
			got, err := io.ReadAll(res.Body)
			want := fmt.Sprintf("POST %s %t", payload, secure)
			if err != nil || string(got) != want || (res.TLS != nil) != secure {
				t.Errorf("got %q, %v, want %q", got, err, want)
			}
		})
	}
	wg.Wait()
	closed := make(chan error, 1)
	go func() { closed <- srv.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("server close blocked on a client with no initial byte")
	}
	if err := <-served; !errors.Is(err, http.ErrServerClosed) {
		t.Fatalf("Serve returned %v", err)
	}
	expectLANCompatPeerClosed(t, idle, time.Second)
}

func TestLANCompatInvalidHelloStaysTLS(t *testing.T) {
	l := lanCompatTestListener(t, &tls.Config{})
	c := lanCompatTestDial(t, l)
	if _, err := io.WriteString(c, "\x16GET / HTTP/1.1\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	conn, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	tlsConn, ok := conn.(*tls.Conn)
	if !ok {
		t.Fatalf("handed malformed TLS to %T", conn)
	}
	if err := tlsConn.SetDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := tlsConn.Handshake(); err == nil {
		t.Fatal("accepted malformed TLS")
	}
}

func TestLANCompatPendingLimitAndShutdown(t *testing.T) {
	l := lanCompatTestListener(t, &tls.Config{})
	c := lanCompatTestDial(t, l)
	if _, err := io.WriteString(c, "GET "); err != nil {
		t.Fatal(err)
	}
	active, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer active.Close()
	// Stop accepting. The classifier must also bound connections that have
	// sent a byte and are waiting to be handed off.
	pending := make([]net.Conn, lanCompatMaxPending)
	for i := range pending {
		pending[i] = lanCompatTestDial(t, l)
		if _, err := io.WriteString(pending[i], "G"); err != nil {
			t.Fatal(err)
		}
	}
	extra := lanCompatTestDial(t, l)
	expectLANCompatPeerClosed(t, extra, 2*time.Second)
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Accept(); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("Accept after Close returned %v", err)
	}
	for _, p := range pending {
		expectLANCompatPeerClosed(t, p, time.Second)
	}
	// Close must leave already handed-off connections to http.Server.
	if err := active.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	var got [4]byte
	if _, err := io.ReadFull(active, got[:]); err != nil || string(got[:]) != "GET " {
		t.Fatalf("active connection read %q, %v", got[:], err)
	}
}

func TestLANCompatFirstByteTimeout(t *testing.T) {
	t.Parallel()
	l := lanCompatTestListener(t, &tls.Config{})
	idle := lanCompatTestDial(t, l)
	expectLANCompatPeerClosed(t, idle, lanCompatFirstByteTimeout+2*time.Second)
}
