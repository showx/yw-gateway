package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/gin-gonic/gin"
)

// A Reader can return its last bytes together with a transport error. A
// complete, successfully flushed terminal frame still ends the response.
type finalFrameReader string

func (s finalFrameReader) Read(p []byte) (int, error) {
	return copy(p, s), io.ErrUnexpectedEOF
}

func TestNativeTerminalFrameWithReadError(t *testing.T) {
	const frame = "data: " + `{"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":11,"output_tokens":1}}}` + "\n\n"
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	u := Usage{Status: 200, Route: Route{ChatProfile: "fixture"}, timing: newRequestTiming()}
	r := relayRequest{path: "/responses", stream: true}
	r.receiveStream(c, finalFrameReader(frame), &u)
	if u.Status != 200 || u.timing.EndReason != "completed" || w.Body.String() != frame || u.Input != 11 || u.Output != 1 {
		t.Fatalf("complete terminal frame lost: %+v", u)
	}
}

func TestNonStreamingTransportOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		cancel bool
		status int
		reason string
	}{
		{"client canceled", context.Canceled, true, 499, "client_before_output"},
		{"upstream alone canceled", context.Canceled, false, 502, ""},
		{"timeout", context.DeadlineExceeded, false, 504, "upstream_timeout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.cancel {
				cancel()
			}
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequestWithContext(ctx, "POST", "/v1/responses", nil)
			u := Usage{Status: 200, timing: newRequestTiming()}
			new(relayRequest).receiveJSON(c, iotest.ErrReader(tc.err), &u)
			if u.Status != tc.status || u.timing.EndReason != tc.reason || (tc.cancel && c.Writer.Written()) {
				t.Fatalf("status=%d reason=%q wrote=%t", u.Status, u.timing.EndReason, c.Writer.Written())
			}
		})
	}
}

// Exercise the employee endpoint, settlement, admin filters and legacy rows
// together. The only upstream is the local in-memory fixture.
func TestStreamOutcomesMySQL(t *testing.T) {
	a := integrationApp(t)
	a.network.running = true
	create := func(v any) {
		t.Helper()
		if err := a.db.Create(v).Error; err != nil {
			t.Fatal(err)
		}
	}
	ch := Channel{Name: "fixture", Protocol: "openai", ChatProfile: "fixture", AuthType: "chatgpt", Enabled: true}
	create(&ch)
	create(&Model{Name: "public", UpstreamModel: "upstream", ChannelID: ch.ID, Enabled: true, InputPrice: 1, OutputPrice: 2})
	e := Employee{Name: "employee", Enabled: true, ChannelIDs: []uint64{ch.ID}}
	create(&e)
	key, err := createKey(a.db, e.ID, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	router := a.router()
	const delta = "data: " + `{"type":"response.output_text.delta","delta":"test"}` + "\n\n"
	const terminal = "data: " + `{"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":11,"output_tokens":2}}}` + "\n\n"
	for _, events := range []string{delta, delta + terminal} {
		a.codexRequest = func(ctx context.Context, _, _ string, _ []byte, _ http.Header) (*http.Response, error) {
			resp := nativeResponse(200, "text/event-stream", events)
			resp.Body = io.NopCloser(io.MultiReader(resp.Body, pendingResponseBody{ctx}))
			return resp, nil
		}
		ctx, cancel := context.WithCancel(context.Background())
		req := httptest.NewRequestWithContext(ctx, "POST", "http://127.0.0.1:27831/v1/responses", strings.NewReader(nativeToolBody))
		req.RemoteAddr = "127.0.0.1:3344"
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		w := &streamOutcomeWriter{ResponseRecorder: httptest.NewRecorder(), cancel: cancel, closeAt: len(events)}
		router.ServeHTTP(w, req)
		cancel()
		if w.Code != 200 || w.Body.String() != events {
			t.Fatalf("unexpected HTTP result %d", w.Code)
		}
	}
	// Token usage and a recorded first output alone cannot establish completion.
	for _, data := range []string{"", `{"first_output_ms":12}`, "invalid"} {
		create(&Call{Status: 499, RequestID: requestUUID(), TimingData: data, InputTokens: 11, OutputTokens: 2})
	}
	ticket := token()
	a.sessions[digest(ticket)] = time.Now().Add(time.Minute)
	day := a.db.NowFunc().Format(time.DateOnly)
	for filter, want := range map[string]int{"code=499": 4, "status=legacy_499": 3, "status=recorded_499": 1, "status=client_after_output": 1, "status=client_before_output": 0, "status=client_write_failed": 0, "status=success": 1} {
		report := loginRequest(t, router, ticket, "GET", "dashboard?from="+day+"&to="+day+"&"+filter, "", 200)
		summary := readIntegration[struct{ Summary UsageTotals }](t, report).Summary
		if summary.Requests != int64(want) {
			t.Fatalf("dashboard %s total %d, want %d", filter, summary.Requests, want)
		}
		data := loginRequest(t, router, ticket, "GET", "logs?"+filter, "", 200)
		page := readIntegration[struct {
			Total int
			Items []logView
		}](t, data)
		if page.Total != want || len(page.Items) != want {
			t.Fatalf("%s total %d, want %d", filter, page.Total, want)
		}
		if want != 1 {
			continue
		}
		row := page.Items[0]
		if row.Timing == nil || row.Timing.ResponseStatus != 200 || row.Timing.AfterLastOutputMS == nil || row.HeldCost != 0 {
			t.Fatalf("%s missing timing or unreleased hold: %+v", filter, row.Timing)
		}
		if filter == "status=success" {
			if row.Status != 200 || row.Timing.EndReason != "completed" || row.Uncertain || row.InputTokens != 11 || row.OutputTokens != 2 || row.Cost != 0.000015 {
				t.Fatalf("terminal event not settled correctly: %+v", row)
			}
		} else if row.Status != 499 || row.Timing.EndReason != "client_after_output" || !row.Uncertain || row.Cost != 0 {
			t.Fatalf("interrupted request not recorded correctly: %+v", row)
		}
	}
}
