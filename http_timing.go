package main

import (
	"crypto/tls"
	"net/http/httptrace"
	"sync"
	"time"
)

// Each record covers one client.Do, including any body consumed before snapshot.
// Optional measurements distinguish a fast (<1 ms) event from a missing one.
type httpAttemptTiming struct {
	ChannelID   uint64 `json:"channel_id"`
	Status      int    `json:"status"`
	ElapsedMS   int64  `json:"elapsed_ms"`
	Reused      *bool  `json:"reused,omitempty"`
	DNSMS       *int64 `json:"dns_ms,omitempty"`
	TCPMS       *int64 `json:"tcp_ms,omitempty"`
	TLSMS       *int64 `json:"tls_ms,omitempty"`
	ConnMS      *int64 `json:"conn_ms,omitempty"`
	WriteMS     *int64 `json:"write_ms,omitempty"`
	WaitMS      *int64 `json:"wait_ms,omitempty"`
	FirstByteMS *int64 `json:"first_byte_ms,omitempty"`
	Stage       string `json:"stage,omitempty"`
}

type httpTracePhase struct {
	start, end time.Time
	ok         bool
}

type httpObservation struct {
	mu                        sync.Mutex
	channelID                 uint64
	start, conn, wrote, first time.Time
	dns, tcp, tls             httpTracePhase
	reused                    bool
}

func newHTTPObservation(channelID uint64) *httpObservation {
	return &httpObservation{channelID: channelID, start: time.Now()}
}

// Dual-stack dials can overlap. Measure from the first dial until the first
// success (or the final failure), without retaining any hosts or addresses.
func (o *httpObservation) begin(p *httpTracePhase) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.conn.IsZero() && p.start.IsZero() {
		p.start = time.Now()
	}
}

func (o *httpObservation) end(p *httpTracePhase, err error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.conn.IsZero() && !p.start.IsZero() && !p.ok {
		p.end, p.ok = time.Now(), err == nil
	}
}

func (o *httpObservation) trace() *httptrace.ClientTrace {
	return &httptrace.ClientTrace{
		DNSStart:          func(httptrace.DNSStartInfo) { o.begin(&o.dns) },
		DNSDone:           func(i httptrace.DNSDoneInfo) { o.end(&o.dns, i.Err) },
		ConnectStart:      func(string, string) { o.begin(&o.tcp) },
		ConnectDone:       func(_, _ string, err error) { o.end(&o.tcp, err) },
		TLSHandshakeStart: func() { o.begin(&o.tls) },
		TLSHandshakeDone:  func(_ tls.ConnectionState, err error) { o.end(&o.tls, err) },
		GotConn: func(i httptrace.GotConnInfo) {
			o.mu.Lock()
			defer o.mu.Unlock()
			o.conn, o.reused = time.Now(), i.Reused
			o.wrote, o.first = time.Time{}, time.Time{}
		},
		WroteRequest: func(i httptrace.WroteRequestInfo) {
			o.mu.Lock()
			defer o.mu.Unlock()
			if i.Err == nil {
				o.wrote = time.Now()
			}
		},
		GotFirstResponseByte: func() {
			o.mu.Lock()
			defer o.mu.Unlock()
			if o.first.IsZero() {
				o.first = time.Now()
			}
		},
	}
}

// A connected request may have been billed, even if a later hook failed.
func (o *httpObservation) connected() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return !o.conn.IsZero()
}

func httpIntervalMS(start, end time.Time) *int64 {
	if start.IsZero() || end.IsZero() || end.Before(start) {
		return nil
	}
	ms := end.Sub(start).Milliseconds()
	return &ms
}

func (o *httpObservation) snapshot(status int) httpAttemptTiming {
	o.mu.Lock()
	defer o.mu.Unlock()
	t := httpAttemptTiming{
		ChannelID:   o.channelID,
		Status:      status,
		ElapsedMS:   time.Since(o.start).Milliseconds(),
		ConnMS:      httpIntervalMS(o.start, o.conn),
		WriteMS:     httpIntervalMS(o.conn, o.wrote),
		WaitMS:      httpIntervalMS(o.wrote, o.first),
		FirstByteMS: httpIntervalMS(o.start, o.first),
	}
	if !o.conn.IsZero() {
		reused := o.reused
		t.Reused = &reused
	}
	// A speculative dial can lose the race to an idle pooled connection.
	if !o.reused {
		t.DNSMS = httpIntervalMS(o.dns.start, o.dns.end)
		t.TCPMS = httpIntervalMS(o.tcp.start, o.tcp.end)
		t.TLSMS = httpIntervalMS(o.tls.start, o.tls.end)
	}
	switch {
	case status >= 200 && status < 300:
	case status != 0 || !o.first.IsZero():
		t.Stage = "response"
	case !o.wrote.IsZero():
		t.Stage = "wait"
	case !o.conn.IsZero():
		t.Stage = "write"
	case !o.tls.start.IsZero() && !o.tls.ok:
		t.Stage = "tls"
	case !o.tcp.start.IsZero() && !o.tcp.ok:
		t.Stage = "tcp"
	case !o.dns.start.IsZero() && !o.dns.ok:
		t.Stage = "dns"
	default:
		t.Stage = "connection"
	}
	return t
}
