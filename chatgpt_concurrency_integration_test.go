package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The gateway has already read and forwarded the first SSE event when it
// asks for the next one. Keep the stream open until the client disconnects.
type heldChatGPTStream struct {
	ctx     context.Context
	reading chan struct{}
}

func (s heldChatGPTStream) Read([]byte) (int, error) {
	close(s.reading)
	<-s.ctx.Done()
	return 0, s.ctx.Err()
}

func TestChatGPTAccountConcurrencyMySQL(t *testing.T) {
	a := integrationApp(t)
	a.network.running = true
	a.trafficPolicy.Store(&trafficPolicy{ChatGPTConcurrency: 1, RPM: 1})
	create := func(v any) {
		t.Helper()
		if err := a.db.Create(v).Error; err != nil {
			t.Fatal(err)
		}
	}
	employeeKey := func(profile, email string) string {
		t.Helper()
		ch := Channel{Name: profile, Protocol: "openai", AuthType: "chatgpt", ChatProfile: profile, Email: email, Enabled: true}
		create(&ch)
		create(&Model{Name: "public", UpstreamModel: "chat", ChannelID: ch.ID, Enabled: true, InputPrice: 1, OutputPrice: 2})
		e := Employee{Name: profile, ChannelIDs: []uint64{ch.ID}, Enabled: true}
		create(&e)
		key, err := createKey(a.db, e.ID, "fixture")
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	first := employeeKey("first", "Shared@example.org")
	second := employeeKey("second", " shared@EXAMPLE.ORG ")
	other := employeeKey("other", "other@example.org")
	preview := employeeKey("preview", "shared@example.org")

	reading := make(chan struct{})
	var calls atomic.Int32
	a.codexRequest = func(ctx context.Context, profile, _ string, _ []byte, _ http.Header) (*http.Response, error) {
		calls.Add(1)
		if profile == "first" {
			resp := nativeResponse(200, "text/event-stream", "data: {\"type\":\"response.created\",\"response\":{\"status\":\"in_progress\"}}\n\n")
			resp.Body = io.NopCloser(io.MultiReader(resp.Body, heldChatGPTStream{ctx, reading}))
			return resp, nil
		}
		return nativeResponse(200, "text/event-stream", nativeEvents), nil
	}
	router := a.router()
	post := func(ctx context.Context, key, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(ctx, "POST", "http://127.0.0.1:27831/v1"+path, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:3333"
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	record := func(rec *httptest.ResponseRecorder) Call {
		t.Helper()
		var row Call
		if err := a.db.Where("request_id = ?", rec.Header().Get("X-Request-Id")).Take(&row).Error; err != nil {
			t.Fatal(err)
		}
		return row
	}

	const stream = `{"model":"public","input":[],"stream":true}`
	const image = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"imagegen","arguments":{"prompt":"test"}}}`
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	done := make(chan struct{})
	var active *httptest.ResponseRecorder
	go func() {
		defer close(done)
		active = post(ctx, first, "/responses", stream)
	}()
	stop := sync.OnceFunc(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("canceled stream did not stop")
		}
	})
	defer stop()
	select {
	case <-reading:
	case <-done:
		t.Fatalf("stream ended before reading: %d %s", active.Code, active.Body)
	case <-ctx.Done():
		t.Fatal("stream did not start")
	}

	for _, tc := range []struct{ path, body string }{
		{"/responses", stream},
		{"/chat/completions", `{"model":"public","messages":[{"role":"user","content":"test"}]}`},
		{"/mcp?model=public", image},
	} {
		rec := post(t.Context(), second, tc.path, tc.body)
		retry, err := strconv.Atoi(rec.Header().Get("Retry-After"))
		if rec.Code != 429 || err != nil || retry < 1 || !strings.Contains(rec.Body.String(), "并发") || calls.Load() != 1 {
			t.Fatalf("%s: HTTP %d, retry %d, upstream calls %d, %s", tc.path, rec.Code, retry, calls.Load(), rec.Body)
		}
		if row := record(rec); row.Status != 429 || row.ChannelID != 0 || row.Held != 0 || row.Amount != 0 || !strings.Contains(row.Error, "并发") {
			t.Fatalf("expected a local, unbilled rejection: %+v", row)
		}
	}
	const redisplay = `{"model":"public","input":[{"role":"user","content":"重新显示上一张图"}],"stream":true,"client_metadata":{"thread_id":"t","turn_id":"r"}}`
	if rec := post(t.Context(), preview, "/responses", redisplay); rec.Code != 200 || calls.Load() != 1 {
		t.Fatalf("local preview should not need an upstream slot: %d %s", rec.Code, rec.Body)
	}
	if rec := post(t.Context(), other, "/responses", stream); rec.Code != 200 || calls.Load() != 2 {
		t.Fatalf("unrelated account blocked: %d %s", rec.Code, rec.Body)
	}
	stop()
	if row := record(active); !active.Flushed || row.Status != 499 || row.Held != 0 {
		t.Fatalf("stream cancellation: %+v", row)
	}
	// At one request per minute, this only succeeds if no local 429
	// consumed the employee's RPM allowance and cancellation freed the slot.
	if rec := post(t.Context(), second, "/responses", stream); rec.Code != 200 || calls.Load() != 3 {
		t.Fatalf("retry after cancellation: %d %s", rec.Code, rec.Body)
	}
}

func TestChatGPTSlotReservationRollbackMySQL(t *testing.T) {
	a := integrationApp(t)
	a.trafficPolicy.Store(&trafficPolicy{ChatGPTConcurrency: 1})
	e := Employee{Name: "local", Enabled: true}
	if err := a.db.Create(&e).Error; err != nil {
		t.Fatal(err)
	}
	k := EmployeeKey{EmployeeID: e.ID, Digest: digest(token()), Enabled: true}
	if err := a.db.Create(&k).Error; err != nil {
		t.Fatal(err)
	}
	p := &Principal{Local: true, EmployeeID: e.ID, KeyID: k.ID}
	r := Route{ChatProfile: "profile", chatAccount: "acct", Name: "test"}
	start := func(id string) func(Usage) {
		t.Helper()
		finish, _, err := a.reserve(p, []Route{r}, 1, 1, id)
		if err != nil {
			t.Fatal(err)
		}
		return finish
	}
	id := token()
	first := start(id)
	first(Usage{Route: r, Status: 502})
	// The duplicate request ID fails after the slot has been acquired.
	if _, status, err := a.reserve(p, []Route{r}, 1, 1, id); status != 503 || err == nil {
		t.Fatal("expected reservation rollback", status, err)
	}
	next := start(token())
	first(Usage{Route: r, Status: 200})
	if _, _, err := a.reserve(p, []Route{r}, 1, 1, token()); err != errChatGPTBusy {
		t.Fatal("a repeated settlement released someone else's slot", err)
	}
	next(Usage{Route: r, Status: 200})
}
