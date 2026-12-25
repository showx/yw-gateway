package main

import (
	"context"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// Simulate a client closing after it consumes the last forwarded SSE event,
// while the upstream connection has not yet reached EOF.
type cancelOnRead499 struct{ cancel context.CancelFunc }

func (r cancelOnRead499) Read([]byte) (int, error) {
	r.cancel()
	return 0, context.Canceled
}

func TestChatGPTResponseEndBeforeClientClose(t *testing.T) {
	const delta = `data: {"type":"response.output_text.delta","delta":"hi"}` + "\n\n"
	const terminal = `data: {"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":27,"output_tokens":1}}}` + "\n\n"
	for _, tc := range []struct {
		name, profile, events string
		status                int
	}{
		{"completed", "test", delta + terminal, 200},
		{"incomplete", "test", delta + strings.ReplaceAll(terminal, "completed", "incomplete"), 200},
		{"interrupted", "test", delta, 499},
		{"api_key_keeps_done", "", delta + terminal + "data: [DONE]\n\n", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequestWithContext(ctx, "POST", "/v1/responses", nil)
			r := relayRequest{path: "/responses", stream: true}
			u := Usage{Status: 200, Route: Route{ChatProfile: tc.profile}}
			r.receiveStream(c, io.MultiReader(strings.NewReader(tc.events), cancelOnRead499{cancel}), &u)
			if u.Status != tc.status || rec.Body.String() != tc.events {
				t.Fatalf("status = %d, want %d, events = %q", u.Status, tc.status, rec.Body.String())
			}
			if tc.status == 200 && (u.Input != 27 || u.Output != 1 || u.Estimated) {
				t.Fatalf("lost terminal usage: %d/%d", u.Input, u.Output)
			}
		})
	}
}
