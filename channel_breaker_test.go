package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func breakerRelay(t *testing.T, b *channelBreakers, client *http.Client, routes ...Route) (*httptest.ResponseRecorder, Usage) {
	t.Helper()
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	r := relayRequest{breakers: b}
	if err := r.parse(c.Request.URL.Path, []byte(`{"model":"team","messages":[]}`)); err != nil {
		t.Fatal(err)
	}
	u := Usage{Route: routes[0], Status: 502, timing: newRequestTiming()}
	r.forward(c, client, routes, "test", &u)
	return rec, u
}

func TestChannelBreakerFailover(t *testing.T) {
	var primaryHits, secondaryHits atomic.Int32
	var status atomic.Int32
	status.Store(503)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if strings.HasPrefix(req.URL.Path, "/a/") {
			primaryHits.Add(1)
			if code := status.Load(); code != 200 {
				http.Error(w, "private details", int(code))
				return
			}
		} else {
			secondaryHits.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"message":{"content":"hi"}}],"usage":{"prompt_tokens":8,"completion_tokens":2}}`)
	}))
	defer server.Close()
	now := time.Now()
	b := &channelBreakers{now: func() time.Time { return now }}
	a := Route{ChannelID: 1, Channel: "A", APIKey: "private-plaintext", ConfigTag: "private-ciphertext", UpstreamModel: "m1", BaseURL: server.URL + "/a"}
	c := Channel{ID: 1, Enabled: true, Secret: a.ConfigTag, BaseURL: a.BaseURL}
	spare := Route{ChannelID: 2, Channel: "B", UpstreamModel: "m1", BaseURL: server.URL + "/b"}
	send := func(routes ...Route) (*httptest.ResponseRecorder, Usage) {
		return breakerRelay(t, b, server.Client(), routes...)
	}
	for i := 1; i <= 3; i++ {
		rec, u := send(a, spare)
		if rec.Code != 200 || !u.Uncertain || u.Route.ChannelID != 2 || u.Input != 8 || u.Output != 2 || strings.Contains(rec.Body.String(), "private") {
			t.Fatal("bad fallback result")
		}
		if attempts := u.timing.Attempts; len(attempts) != 2 || attempts[0].Status != 503 || attempts[1].Status != 200 ||
			attempts[0].ChannelID != 1 || attempts[1].ChannelID != 2 || strings.Contains(u.timing.encode(), "private") {
			t.Fatal("missing or unsafe diagnostics for fallback")
		}
		v := b.view(c)
		if v == nil || v.Failures != i || v.Model != "m1" || (i < 3 && v.State != "degraded") || (i == 3 && v.State != "open") {
			t.Fatalf("unexpected state %+v", v)
		}
		data, _ := json.Marshal(v)
		if strings.Contains(string(data), "private") {
			t.Fatal("credential or raw diagnostic leaked")
		}
	}
	if _, u := send(a, spare); u.Uncertain || u.Status != 200 || u.Route.ChannelID != 2 || primaryHits.Load() != 3 || secondaryHits.Load() != 4 {
		t.Fatal("failed to skip open route")
	}
	if rec, u := send(a); rec.Code != 503 || rec.Header().Get("Retry-After") != "30" || u.Status != 503 || u.Input != 0 || u.Output != 0 || u.Uncertain || primaryHits.Load() != 3 {
		t.Fatal("blocked request reached provider or charged")
	}
	status.Store(200)
	other := a
	other.UpstreamModel = "m2"
	if _, u := send(other); u.Status != 200 || b.view(c) == nil {
		t.Fatal("other model should remain usable and independent")
	}
	other = a
	other.ConfigTag = "new secret"
	if _, u := send(other); u.Status != 200 || b.view(c) == nil {
		t.Fatal("key rotation must not inherit earlier faults")
	}
	c2 := c
	c2.Secret = other.ConfigTag
	if b.view(c2) != nil {
		t.Fatal("old issue visible for new configuration")
	}
	now = now.Add(30 * time.Second)
	if v := b.view(c); v == nil || v.State != "half_open" || v.Probing {
		t.Fatal("expected recovery pending")
	}
	status.Store(503)
	if rec, u := send(a); rec.Code != 502 || !u.Uncertain {
		t.Fatal("probe should contact provider")
	}
	if rec, _ := send(a); rec.Header().Get("Retry-After") != "60" {
		t.Fatal("missing exponential backoff")
	}
	now = now.Add(time.Minute)
	status.Store(200)
	if _, u := send(a); u.Status != 200 || u.Uncertain || b.view(c) != nil {
		t.Fatal("successful probe did not restore channel")
	}
	for _, code := range []int32{400, 401, 403, 404, 422, 429, 429, 429} {
		status.Store(code)
		if _, u := send(a); u.Uncertain || b.view(c) != nil {
			t.Fatal("4xx should not trip breaker")
		}
	}
}

func TestChannelBreakerSingleProbe(t *testing.T) {
	now := time.Now()
	b := &channelBreakers{now: func() time.Time { return now }}
	a := Route{ChannelID: 1, Name: "m"}
	c := Channel{ID: 1, Enabled: true}
	late, _ := b.acquire(a)
	for i := 0; i < 3; i++ {
		trial, _ := b.acquire(a)
		trial.finish(502, false)
	}
	late.finish(200, true)
	if v := b.view(c); v == nil || v.State != "open" || v.Model != "" {
		t.Fatal("late success should not close circuit")
	}
	for _, seconds := range []int{30, 60, 120, 240, 300, 300} {
		if trial, wait := b.acquire(Route{ChannelID: 1, Name: "other"}); trial != nil || wait != seconds {
			t.Fatal("wrong channel-wide cooldown", wait)
		}
		now = now.Add(time.Duration(seconds) * time.Second)
		ch := make(chan *breakerTrial, 24)
		for i := 0; i < cap(ch); i++ {
			go func() { trial, _ := b.acquire(a); ch <- trial }()
		}
		var probe *breakerTrial
		for i := 0; i < cap(ch); i++ {
			if p := <-ch; p != nil {
				if probe != nil {
					t.Fatal("multiple probes allowed")
				}
				probe = p
			}
		}
		if v := b.view(c); probe == nil || v == nil || !v.Probing || v.State != "half_open" {
			t.Fatal("probe not visible")
		}
		probe.finish(499, false)
		if v := b.view(c); v == nil || v.Probing {
			t.Fatal("cancelled probe not released")
		}
		retry, wait := b.acquire(a)
		if wait != 0 || retry == nil {
			t.Fatal("cancelled probe should not count as fault")
		}
		retry.finish(502, false)
	}
	now = now.Add(time.Hour)
	if trial, wait := b.acquire(a); trial == nil || wait != 0 || b.view(c) != nil {
		t.Fatal("stale failure state not expired")
	}
}

type breakerTransport func(*http.Request) (*http.Response, error)

func (fn breakerTransport) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func TestChannelBreakerAmbiguousTransport(t *testing.T) {
	b := &channelBreakers{}
	var hits int
	connected := true
	transport := breakerTransport(func(r *http.Request) (*http.Response, error) {
		hits++
		if connected {
			httptrace.ContextClientTrace(r.Context()).GotConn(httptrace.GotConnInfo{})
		}
		return nil, errors.New("mock transport failure")
	})
	client := &http.Client{Transport: transport}
	primary := Route{ChannelID: 1, Name: "m", BaseURL: "https://provider.invalid"}
	secondary := Route{ChannelID: 2, Name: "m", BaseURL: "https://other.invalid"}
	for i := 1; i <= 3; i++ {
		_, u := breakerRelay(t, b, client, primary, secondary)
		if u.Status != 502 || !u.Uncertain || u.Route.ChannelID != 1 || hits != i {
			t.Fatal("ambiguous connected failure must not retry")
		}
	}
	connected = false
	_, u := breakerRelay(t, b, client, secondary, primary)
	if u.Status != 502 || u.Uncertain || u.Route.ChannelID != 2 || hits != 4 {
		t.Fatal("blocked backup overwrote last actual attempt")
	}
	for i := 0; i < 2; i++ {
		_, u = breakerRelay(t, b, client, secondary)
		if u.Status != 502 || u.Uncertain {
			t.Fatal("definite dial failure needs no billing review")
		}
	}
	if rec, u := breakerRelay(t, b, client, primary, secondary); u.Uncertain || u.Status != 503 || rec.Header().Get("Retry-After") == "" || hits != 6 {
		t.Fatal("did not skip all unavailable routes")
	}
}
