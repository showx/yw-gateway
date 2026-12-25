package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// A read which only unblocks on Close, returning EOF rather than a context
// error. The fallback guards against a hung test if cancellation regresses.
type blockedCodexBody struct {
	cancel  context.CancelFunc
	closed  chan struct{}
	stalled bool
}

func (b *blockedCodexBody) Read([]byte) (int, error) {
	if b.cancel != nil {
		b.cancel()
	}
	select {
	case <-b.closed:
		return 0, io.EOF
	case <-time.After(500 * time.Millisecond):
		b.stalled = true
		return 0, io.ErrClosedPipe
	}
}

func (b *blockedCodexBody) Close() error {
	close(b.closed)
	return nil
}

func TestNativeStopOnCancellation(t *testing.T) {
	for _, tc := range []struct {
		name, mime, reason string
		stream             bool
		status             int
	}{
		{"client canceled", "text/event-stream", "client_before_output", true, 499},
		{"deadline in stream", "text/event-stream", "upstream_timeout", true, 504},
		{"deadline in collector", "text/event-stream", "upstream_timeout", false, 504},
		{"deadline before first byte", "", "upstream_timeout", false, 504},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequestWithContext(ctx, "POST", "http://127.0.0.1/v1/responses", nil)
			c.Request.RemoteAddr = "127.0.0.1:5555"
			body := &blockedCodexBody{closed: make(chan struct{})}
			r := relayRequest{codexTimeout: 15 * time.Millisecond}
			if tc.status == 499 {
				body.cancel, r.codexTimeout = cancel, time.Second
			}
			if err := r.parse("/v1/responses", []byte(nativeToolBody)); err != nil {
				t.Fatal(err)
			}
			r.stream = tc.stream
			u := Usage{timing: newRequestTiming()}
			r.forwardCodex(c, Route{ChatProfile: "fixture", Name: "public"}, &u, func(context.Context, string, string, []byte, http.Header) (*http.Response, error) {
				resp := nativeResponse(200, tc.mime, "")
				resp.Body = body
				return resp, nil
			})
			if body.stalled || u.Status != tc.status || u.timing.EndReason != tc.reason || (tc.status == 499 && c.Writer.Written()) || (tc.status == 504 && rec.Code != 504) {
				t.Fatalf("stalled=%v HTTP=%d status=%d reason=%s", body.stalled, rec.Code, u.Status, u.timing.EndReason)
			}
		})
	}
}

type closeCheckBody struct {
	io.Reader
	ctx    context.Context
	closed chan error
}

func (b *closeCheckBody) Close() error {
	b.closed <- b.ctx.Err()
	return nil
}

func TestNativeWriteFailureCancelsBeforeClose(t *testing.T) {
	w := &streamOutcomeWriter{ResponseRecorder: httptest.NewRecorder(), stop: "write"}
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "http://127.0.0.1/v1/responses", nil)
	c.Request.RemoteAddr = "127.0.0.1:5555"
	r := relayRequest{codexTimeout: time.Second}
	if err := r.parse("/v1/responses", []byte(nativeToolBody)); err != nil {
		t.Fatal(err)
	}
	closed := make(chan error, 1)
	u := Usage{timing: newRequestTiming()}
	r.forwardCodex(c, Route{ChatProfile: "fixture", Name: "public"}, &u, func(ctx context.Context, _ string, _ string, _ []byte, _ http.Header) (*http.Response, error) {
		resp := nativeResponse(200, "text/event-stream", "")
		resp.Body = &closeCheckBody{Reader: strings.NewReader(nativeEvents), ctx: ctx, closed: closed}
		return resp, nil
	})
	select {
	case err := <-closed:
		if err != context.Canceled || u.Status != 499 || u.timing.EndReason != "client_write_failed" {
			t.Fatalf("upstream at close=%v status=%d reason=%s", err, u.Status, u.timing.EndReason)
		}
	case <-time.After(time.Second):
		t.Fatal("response body was not closed")
	}
}

type cancelChatSession struct {
	*textSessionFixture
	cancel          context.CancelFunc
	cancelAt        string
	upstream        context.Context
	canceledOnClose bool
}

func (s *cancelChatSession) Call(method string, params, result any) error {
	err := s.textSessionFixture.Call(method, params, result)
	if method == s.cancelAt {
		s.cancel()
	}
	return err
}

func (s *cancelChatSession) Next() (rpcEvent, error) {
	ev, err := s.textSessionFixture.Next()
	if ev.Method == s.cancelAt {
		s.cancel()
	}
	return ev, err
}

func (s *cancelChatSession) Close() {
	s.canceledOnClose = s.upstream.Err() != nil
	s.textSessionFixture.Close()
}

func TestChatGPTStopOnCancellation(t *testing.T) {
	for _, tc := range []struct {
		cancelAt, reason string
		calls            int
	}{
		{"before_open", "client_before_output", 0},
		{"thread/start", "client_before_output", 2},
		{"turn/completed", "client_after_output", 3},
		{"write", "client_write_failed", 3},
	} {
		t.Run(tc.cancelAt, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			w := &streamOutcomeWriter{ResponseRecorder: httptest.NewRecorder(), stop: tc.cancelAt}
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequestWithContext(ctx, "POST", "http://127.0.0.1/v1/responses", nil)
			c.Request.RemoteAddr = "127.0.0.1:5555"
			r := relayRequest{codexTimeout: time.Second}
			if err := r.parse("/v1/responses", []byte(simpleChatGPT)); err != nil {
				t.Fatal(err)
			}
			r.stream = tc.cancelAt == "write"
			if tc.cancelAt == "before_open" {
				cancel()
			}
			s := &cancelChatSession{textSessionFixture: textFixture(), cancelAt: tc.cancelAt, cancel: cancel}
			u := Usage{timing: newRequestTiming()}
			r.runChatGPT(c, Route{ChatProfile: "fixture", UpstreamModel: "model-private"}, "id", &u, func(ctx context.Context, _ string) (chatGPTSession, error) {
				s.upstream = ctx
				return s, nil
			})
			if u.Status != 499 || u.timing.EndReason != tc.reason || len(s.calls) != tc.calls || (tc.calls == 0 && s.upstream != nil) ||
				(s.upstream != nil && !s.canceledOnClose) || strings.Contains(w.Body.String(), "response.completed") || (!r.stream && c.Writer.Written()) {
				t.Fatalf("status=%d reason=%s calls=%v canceled before cleanup=%v", u.Status, u.timing.EndReason, s.calls, s.canceledOnClose)
			}
		})
	}
}
