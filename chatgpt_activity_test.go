package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestChatGPTActivity(t *testing.T) {
	const delta = `{"threadId":"a","turnId":"b","itemId":"reason","delta":"private-marker"}`
	const tools = clientFunction + "}"
	calls := callEvents("yw_client_0_exec_command", `{"cmd":"sample"}`)
	for _, tc := range []struct {
		name, body, phase string
		events            []rpcEvent
		output            bool
	}{
		{"control notifications", simpleChatGPT, "waiting", []rpcEvent{
			textRPC("thread/status/changed", "{}"),
			textRPC("item/reasoning/summaryPartAdded", delta),
			textRPC("item/reasoning/textDelta", strings.Replace(delta, "private-marker", "", 1)),
			textRPC("item/reasoning/textDelta", strings.Replace(delta, `"b"`, `"other"`, 1)),
		}, false},
		{"reasoning", simpleChatGPT, "reasoning", []rpcEvent{textRPC("item/reasoning/textDelta", delta)}, false},
		{"summary", simpleChatGPT, "reasoning", []rpcEvent{textRPC("item/reasoning/summaryTextDelta", delta)}, false},
		{"tool started", tools, "tool", calls[:1], false},
		{"tool output", tools, "tool", calls, true},
		{"answer", simpleChatGPT, "output", textFixture().events, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := isolatedFixture()
			s.events = tc.events
			timing := newRequestTiming()
			entry := &activeRequest{view: activeRequestView{Phase: "waiting"}}
			timing.active = entry
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest("POST", "http://127.0.0.1/v1/responses", nil)
			c.Request.RemoteAddr = "127.0.0.1:5555"
			var r relayRequest
			if err := r.parse("/v1/responses", []byte(tc.body)); err != nil {
				t.Fatal(err)
			}
			u := Usage{timing: timing}
			r.runChatGPT(c, Route{ChatProfile: "fixture", UpstreamModel: "model-private"}, "id", &u, func(context.Context, string) (chatGPTSession, error) { return s, nil })
			if entry.view.Phase != tc.phase || entry.last.IsZero() != (tc.phase == "waiting") || (timing.FirstOutputMS != nil) != tc.output ||
				strings.Contains(timing.encode()+rec.Body.String(), "private-marker") {
				t.Fatalf("phase=%q last=%v timing=%s", entry.view.Phase, entry.last, timing.encode())
			}
		})
	}
}

func TestNativeCollectActivity(t *testing.T) {
	for _, tc := range []struct{ name, data, phase string }{
		{"keepalive", `{"type":"response.in_progress","response":{"status":"in_progress"}}`, "waiting"},
		{"reasoning", `{"type":"response.reasoning_summary_text.delta","delta":"private-marker"}`, "reasoning"},
		{"tool", `{"type":"response.function_call_arguments.delta","delta":"{}"}`, "tool"},
		{"output", `{"type":"response.output_text.delta","delta":"text"}`, "output"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			timing := newRequestTiming()
			entry := &activeRequest{view: activeRequestView{Phase: "waiting"}}
			timing.active = entry
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			r := relayRequest{path: "/responses"}
			u := Usage{Status: 200, timing: timing, Route: Route{ChatProfile: "fixture"}}
			r.collectCodex(c, strings.NewReader("data: "+tc.data+"\n\n: heartbeat\n\n"), &u)
			if entry.view.Phase != tc.phase || entry.last.IsZero() != (tc.phase == "waiting") ||
				strings.Contains(timing.encode()+rec.Body.String(), "private-marker") {
				t.Fatalf("phase=%q last=%v timing=%s", entry.view.Phase, entry.last, timing.encode())
			}
		})
	}
}
