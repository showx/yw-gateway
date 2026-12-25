package main

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestRequestTimingBoundariesAndRetention(t *testing.T) {
	d := newRequestTiming()
	at := func(ms int) time.Time {
		return d.started.Add(time.Duration(ms)*time.Millisecond + 250*time.Microsecond)
	}
	d.AuthMS = d.checkpoint(at(3))
	d.BodyMS = d.checkpoint(at(4))
	d.RouteMS = d.checkpoint(at(7))
	d.ReserveMS = d.checkpoint(at(16))
	d.output(at(100))
	d.output(at(470))
	d.output(at(477))
	d.EndReason, d.ResponseStatus = "client_after_output", 200
	d.complete(at(500))
	for i := 1; i <= 20; i++ {
		d.attempt(httpAttemptTiming{ChannelID: uint64(i)})
	}
	got := readTiming(d.encode())
	if got == nil || got.TotalMS != 500 || got.ForwardMS != 484 || got.BodyMS != 1 || got.ReserveMS != 9 ||
		got.FirstOutputMS == nil || *got.FirstOutputMS != 100 || got.OutputMS == nil || *got.OutputMS != 400 ||
		got.MaxGapMS == nil || *got.MaxGapMS != 370 || got.AttemptCount != 20 || len(got.Attempts) != 8 ||
		got.AfterLastOutputMS == nil || *got.AfterLastOutputMS != 23 || got.EndReason != "client_after_output" || got.ResponseStatus != 200 ||
		got.Attempts[0].ChannelID != 13 || got.Attempts[7].ChannelID != 20 {
		t.Fatalf("incorrect timing snapshot %+v", got)
	}
	for _, value := range []string{"", "null", "{broken"} {
		if readTiming(value) != nil {
			t.Error("legacy/invalid record should have no timing")
		}
	}
	raw, err := json.Marshal(Call{TimingData: d.encode()})
	if err != nil || strings.Contains(string(raw), "timing") || strings.Contains(string(raw), "total_ms") {
		t.Fatal("only the admin log view should expose diagnostics")
	}
}

func TestRequestTimingStreamOutput(t *testing.T) {
	for _, tc := range []struct {
		name, path, protocol, data string
		output, gap                bool
	}{
		{"role and finish", "/chat/completions", "", `{"choices":[{"delta":{"role":"assistant","content":""}}]}
{"choices":[{"finish_reason":"stop","delta":{}}]}`, false, false},
		{"heartbeat", "/messages", "anthropic", `{"type":"ping"}
{"type":"message_start","message":{"usage":{"input_tokens":12}}}
{"type":"message_stop"}`, false, false},
		{"tools", "/chat/completions", "", `{"choices":[{"delta":{"tool_calls":[{"function":{"name":"tool"}}]}}]}
{"choices":[{"delta":{"tool_calls":[{"function":{"arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`, true, true},
		{"text", "/responses", "", `{"type":"response.created"}
{"type":"response.output_text.delta","delta":"online"}
{"type":"response.completed","response":{"usage":{"input_tokens":5,"output_tokens":1}}}`, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1"+tc.path, nil)
			r := relayRequest{path: tc.path, stream: true, choices: 1}
			u := Usage{Status: 200, timing: newRequestTiming(), Route: Route{Protocol: tc.protocol}}
			s := "data: " + strings.ReplaceAll(tc.data, "\n", "\n\ndata: ") + "\n\n"
			r.receiveStream(c, strings.NewReader(s), &u)
			if u.Status != 200 || (u.timing.FirstOutputMS != nil) != tc.output || (u.timing.MaxGapMS != nil) != tc.gap {
				t.Fatalf("status %d diagnostics %+v", u.Status, u.timing)
			}
		})
	}
}

func TestCodexTimingIsolation(t *testing.T) {
	_, u := fakeChatGPT(t, textFixture(), "/responses", simpleChatGPT)
	d := u.timing
	if u.Status != 200 || d.CodexOpenMS == nil || d.CodexStartMS == nil || d.FirstOutputMS == nil || d.MaxGapMS == nil || d.AttemptCount != 0 {
		t.Fatalf("missing CLI timing %+v", d)
	}
	s := textFixture()
	s.events = s.events[:8] // only reasoning and commentary have arrived
	_, u = fakeChatGPT(t, s, "/responses", simpleChatGPT)
	if u.Status == 200 || u.timing.FirstOutputMS != nil || u.timing.CodexStartMS == nil {
		t.Fatal("internal CLI events must not count as an answer")
	}
}
