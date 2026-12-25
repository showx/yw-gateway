package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/gin-gonic/gin"
)

// Model a native Responses connection that stays open after its last event.
// The transport returns the request error only if the gateway reads again.
type pendingResponseBody struct{ context.Context }

func (b pendingResponseBody) Read([]byte) (int, error) {
	<-b.Done()
	return 0, b.Err()
}

type streamOutcomeWriter struct {
	*httptest.ResponseRecorder
	cancel  context.CancelFunc
	closeAt int
	stop    string
}

func (w *streamOutcomeWriter) FlushError() error {
	if w.stop == "flush" && w.Flushed {
		return io.ErrClosedPipe
	}
	w.ResponseRecorder.Flush()
	if w.closeAt > 0 && w.Body.Len() == w.closeAt {
		w.cancel()
	}
	return nil
}

func (w *streamOutcomeWriter) Write(p []byte) (int, error) {
	if w.stop == "write" && w.Flushed {
		return 0, io.ErrClosedPipe
	}
	return w.ResponseRecorder.Write(p)
}

func TestNativeResponsesStreamOutcome(t *testing.T) {
	const created = "event: response.created\ndata: " + `{"type":"response.created","response":{"status":"in_progress"}}` + "\n\n"
	const delta = "event: response.output_text.delta\ndata: " + `{"type":"response.output_text.delta","delta":"ok"}` + "\n\n"
	const completed = "event: response.completed\ndata: " + `{"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":12,"output_tokens":2}}}` + "\n\n"
	incomplete := strings.ReplaceAll(completed, "completed", "incomplete")
	for _, tc := range []struct {
		name, events, stop string
		status             int
		reason             string
	}{
		{"close after completed", delta + completed, "close", 200, "completed"},
		{"close after incomplete", delta + incomplete, "close", 200, "incomplete"},
		{"close after metadata", created, "close", 499, "client_before_output"},
		{"close after delta", created + delta, "close", 499, "client_after_output"},
		{"terminal write fails", delta + completed, "write", 499, "client_write_failed"},
		{"terminal flush fails", delta + completed, "flush", 499, "client_write_failed"},
		{"upstream deadline", delta, "timeout", 504, "upstream_timeout"},
		{"upstream EOF without terminal", delta, "eof", 502, "upstream_interrupted"},
		{"upstream alone canceled", delta, "upstream_cancel", 502, "upstream_interrupted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			w := &streamOutcomeWriter{ResponseRecorder: httptest.NewRecorder(), cancel: cancel, stop: tc.stop}
			if tc.stop == "close" {
				w.closeAt = len(tc.events)
			}
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequestWithContext(ctx, "POST", "http://127.0.0.1/v1/responses", strings.NewReader(nativeToolBody))
			c.Request.RemoteAddr = "127.0.0.1:50000"
			var r relayRequest
			if err := r.parse(c.Request.URL.Path, []byte(nativeToolBody)); err != nil || !r.nativeCodexRequest() {
				t.Fatalf("expected native Responses request, got %v", err)
			}
			r.codexTimeout = time.Second
			if tc.stop == "timeout" {
				r.codexTimeout = 10 * time.Millisecond
			}
			u := Usage{timing: newRequestTiming()}
			r.forwardCodex(c, Route{ChatProfile: "managed", Name: "public"}, &u, func(upstream context.Context, _, _ string, _ []byte, _ http.Header) (*http.Response, error) {
				resp := nativeResponse(200, "text/event-stream", tc.events)
				switch tc.stop {
				case "upstream_cancel":
					resp.Body = io.NopCloser(io.MultiReader(resp.Body, iotest.ErrReader(context.Canceled)))
				case "close", "timeout":
					resp.Body = io.NopCloser(io.MultiReader(resp.Body, pendingResponseBody{upstream}))
				}
				return resp, nil
			})
			if !w.Flushed || w.Code != 200 || u.Status != tc.status || u.timing.EndReason != tc.reason {
				t.Fatalf("flushed=%v HTTP=%d usage=%d reason=%q, want HTTP=200 usage=%d reason=%q", w.Flushed, w.Code, u.Status, u.timing.EndReason, tc.status, tc.reason)
			}
			if tc.stop == "close" && (ctx.Err() != context.Canceled || w.Body.String() != tc.events) {
				t.Fatalf("expected client cancellation on final flush, got %v and %q", ctx.Err(), w.Body.String())
			}
			if tc.stop == "write" && (ctx.Err() != nil || w.Body.String() != delta) {
				t.Fatalf("expected a failed terminal write before context cancellation, got %v and %q", ctx.Err(), w.Body.String())
			}
			if tc.status >= 500 && !strings.Contains(w.Body.String(), fmt.Sprintf(`"code":%d`, tc.status)) {
				t.Fatalf("missing in-band error after HTTP 200: %q", w.Body.String())
			}
			if tc.status == 200 && (u.Input != 12 || u.Output != 2 || u.Estimated || u.Error != "") {
				t.Fatalf("terminal usage lost or marked as failed: %+v", u)
			}
		})
	}
}
