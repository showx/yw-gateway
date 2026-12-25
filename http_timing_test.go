package main

import (
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"sync"
	"testing"
	"time"
)

func TestHTTPObservationTLSAndPool(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}))
	defer server.Close()
	client := server.Client()
	for _, reuse := range []bool{false, true} {
		o := newHTTPObservation(42)
		ctx := httptrace.WithClientTrace(t.Context(), o.trace())
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, err = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		got := o.snapshot(resp.StatusCode)
		if !o.connected() || got.ChannelID != 42 || got.Status != 200 || got.Stage != "" ||
			got.Reused == nil || *got.Reused != reuse || got.DNSMS != nil ||
			(got.TCPMS != nil) == reuse || (got.TLSMS != nil) == reuse ||
			got.ConnMS == nil || got.WriteMS == nil || got.FirstByteMS == nil ||
			*got.ConnMS > *got.FirstByteMS || got.ElapsedMS < *got.FirstByteMS {
			t.Fatalf("unexpected timing (reused=%t): %+v", reuse, got)
		}
	}
}

func TestHTTPObservationFailures(t *testing.T) {
	fail := errors.New("unavailable")
	o := newHTTPObservation(1)
	tr := o.trace()
	check := func(stage string, connected bool) {
		t.Helper()
		got := o.snapshot(0)
		if got.Stage != stage || o.connected() != connected {
			t.Fatalf("want %s connected=%t, got %+v connected=%t", stage, connected, got, o.connected())
		}
	}
	check("connection", false)
	tr.DNSStart(httptrace.DNSStartInfo{Host: "example.invalid"})
	tr.DNSDone(httptrace.DNSDoneInfo{Err: fail})
	check("dns", false)
	if o.snapshot(0).DNSMS == nil {
		t.Fatal("completed failed DNS lookup has no timing")
	}
	tr.ConnectStart("tcp", "")
	tr.ConnectStart("tcp", "")
	tr.ConnectDone("tcp", "", fail)
	check("tcp", false)
	tr.ConnectDone("tcp", "", nil)
	winner := o.tcp.end
	tr.ConnectDone("tcp", "", fail)
	if !o.tcp.ok || o.tcp.end != winner {
		t.Fatal("late connection failure replaced the winning dial")
	}
	tr.TLSHandshakeStart()
	tr.TLSHandshakeDone(tls.ConnectionState{}, fail)
	check("tls", false)
	tr.GotConn(httptrace.GotConnInfo{Reused: true})
	tr.WroteRequest(httptrace.WroteRequestInfo{Err: fail})
	check("write", true)
	got := o.snapshot(0)
	if got.DNSMS != nil || got.TCPMS != nil || got.TLSMS != nil || got.WriteMS != nil || got.WaitMS != nil {
		t.Fatalf("unexpected values for reused connection with failed write: %+v", got)
	}
	tr.WroteRequest(httptrace.WroteRequestInfo{})
	check("wait", true)
	tr.GotFirstResponseByte()
	check("response", true)
	got = o.snapshot(429)
	if got.Status != 429 || got.Stage != "response" || got.WaitMS == nil {
		t.Fatalf("HTTP error response: %+v", got)
	}
}

func TestHTTPObservationIntervals(t *testing.T) {
	o := newHTTPObservation(2)
	o.conn = o.start.Add(10 * time.Millisecond)
	o.wrote = o.conn.Add(3 * time.Millisecond)
	o.first = o.wrote.Add(21 * time.Millisecond)
	got := o.snapshot(200)
	if *got.ConnMS != 10 || *got.WriteMS != 3 || *got.WaitMS != 21 || *got.FirstByteMS != 34 {
		t.Fatalf("wrong interval boundaries: %+v", got)
	}
	o.first = o.conn
	if o.snapshot(0).WaitMS != nil {
		t.Fatal("early response must not produce a negative or fabricated wait")
	}
}

func TestHTTPObservationLateCallbacks(t *testing.T) {
	o := newHTTPObservation(3)
	tr := o.trace()
	tr.DNSStart(httptrace.DNSStartInfo{Host: "example.invalid"})
	before := o.snapshot(0)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			tr.DNSDone(httptrace.DNSDoneInfo{})
			tr.ConnectStart("tcp", "")
			tr.ConnectDone("tcp", "", nil)
			_ = o.connected()
			_ = o.snapshot(0)
		})
	}
	wg.Wait()
	before.ElapsedMS = 0
	raw, err := json.Marshal(before)
	if err != nil || string(raw) != `{"channel_id":3,"status":0,"elapsed_ms":0,"stage":"dns"}` {
		t.Fatalf("snapshot mutated or leaked fields: %s (%v)", raw, err)
	}
}
