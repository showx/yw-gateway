package main

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"sync"
	"time"
)

const (
	lanCompatFirstByteTimeout = 5 * time.Second
	lanCompatMaxPending       = 256
)

type lanCompatResult struct {
	conn net.Conn
	err  error
}

type lanCompatListener struct {
	net.Listener
	ready   chan lanCompatResult
	cancel  context.CancelFunc
	stopped chan struct{}
}

// newLANCompatListener accepts legacy HTTP and TLS on one TCP socket. The
// accept loop never waits for a client to send its initial byte.
func newLANCompatListener(l net.Listener, cfg *tls.Config) net.Listener {
	ctx, cancel := context.WithCancel(context.Background())
	compat := &lanCompatListener{
		Listener: l,
		ready:    make(chan lanCompatResult),
		cancel:   cancel,
		stopped:  make(chan struct{}),
	}
	go compat.run(ctx, cfg)
	return compat
}

func (l *lanCompatListener) Accept() (net.Conn, error) {
	select {
	case r := <-l.ready:
		return r.conn, r.err
	case <-l.stopped:
		return nil, net.ErrClosed
	}
}

func (l *lanCompatListener) Close() error {
	l.cancel()
	err := l.Listener.Close()
	<-l.stopped
	return err
}

func (l *lanCompatListener) run(ctx context.Context, cfg *tls.Config) {
	var workers sync.WaitGroup
	defer close(l.stopped)
	defer workers.Wait()
	defer l.cancel()
	slots := make(chan struct{}, lanCompatMaxPending)
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			// Leave retry/backoff decisions to http.Server.Serve.
			select {
			case l.ready <- lanCompatResult{err: err}:
				continue
			case <-ctx.Done():
				return
			}
		}
		select {
		case slots <- struct{}{}:
			workers.Go(func() {
				defer func() { <-slots }()
				l.classify(ctx, c, cfg)
			})
		default:
			_ = c.Close()
		}
	}
}

func (l *lanCompatListener) classify(ctx context.Context, c net.Conn, cfg *tls.Config) {
	if err := c.SetReadDeadline(time.Now().Add(lanCompatFirstByteTimeout)); err != nil {
		_ = c.Close()
		return
	}
	interrupt := context.AfterFunc(ctx, func() { _ = c.SetReadDeadline(time.Now()) })
	var first [1]byte
	_, err := io.ReadFull(c, first[:])
	if !interrupt() || err != nil || c.SetReadDeadline(time.Time{}) != nil {
		_ = c.Close()
		return
	}

	var conn net.Conn = &lanPrefixConn{Conn: c, first: first[0]}
	if first[0] == 0x16 { // TLS handshake record (ClientHello)
		// net/http needs a concrete *tls.Conn for handshaking and Request.TLS.
		// A failed handshake must never fall back to HTTP.
		conn = tls.Server(conn, cfg)
	}
	select {
	case l.ready <- lanCompatResult{conn: conn}:
	case <-ctx.Done():
		_ = c.Close()
	}
}

type lanPrefixConn struct {
	net.Conn
	first byte
	once  sync.Once
}

func (c *lanPrefixConn) Read(p []byte) (n int, err error) {
	if len(p) == 0 {
		return 0, nil
	}
	c.once.Do(func() {
		p[0] = c.first
		n = 1
	})
	if n != 0 {
		return n, nil
	}
	return c.Conn.Read(p)
}
