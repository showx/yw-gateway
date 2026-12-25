package main

import (
	"bytes"
	"encoding/csv"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestRelayCompletionReasons(t *testing.T) {
	for _, tc := range []struct {
		name, path, data, reason string
		stream                   bool
	}{
		{"sync Responses limit", "/responses", `{"status":"incomplete","usage":{"input_tokens":4,"output_tokens":2}}`, "incomplete", false},
		{"sync Responses complete", "/responses", `{"status":"completed","usage":{"input_tokens":4,"output_tokens":2}}`, "completed", false},
		{"sync chat limit", "/chat/completions", `{"choices":[{"finish_reason":"length"}],"usage":{"prompt_tokens":4,"completion_tokens":2}}`, "incomplete", false},
		{"chat usage trailer", "/chat/completions", `
data: {"choices":[{"index":0,"finish_reason":"length"}]}

data: {"choices":[{"index":1,"finish_reason":"stop"}]}

data: {"choices":[],"usage":{"prompt_tokens":4,"completion_tokens":2}}

data: [DONE]

`, "incomplete", true},
		{"chat tools", "/chat/completions", `{"choices":[{"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":4,"completion_tokens":2}}`, "completed", false},
		{"sync Messages limit", "/messages", `{"stop_reason":"max_tokens","usage":{"input_tokens":4,"output_tokens":2}}`, "incomplete", false},
		{"Messages limit", "/messages", `
data: {"type":"message_start","message":{"usage":{"input_tokens":4}}}

data: {"type":"message_delta","delta":{"stop_reason":"max_tokens"},"usage":{"output_tokens":2}}

data: {"type":"message_stop"}

`, "incomplete", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest("POST", "/v1"+tc.path, nil)
			u := Usage{Status: 200, timing: newRequestTiming()}
			r := relayRequest{path: tc.path, stream: tc.stream, choices: 2}
			if tc.path == "/messages" {
				u.Route.Protocol = "anthropic"
			}
			body := strings.TrimLeft(tc.data, "\n")
			if tc.stream {
				r.receiveStream(c, strings.NewReader(body), &u)
			} else {
				r.receiveJSON(c, strings.NewReader(body), &u)
			}
			if u.Status != 200 || u.timing.EndReason != tc.reason || u.Input != 4 || u.Output != 2 || u.Estimated || w.Body.String() != body {
				t.Fatalf("end=%q want %q, HTTP %d usage %d/%d body %q", u.timing.EndReason, tc.reason, u.Status, u.Input, u.Output, w.Body.String())
			}
		})
	}
}

func TestIncompleteFilterMySQL(t *testing.T) {
	a := integrationApp(t)
	ticket := token()
	a.sessions[digest(ticket)] = time.Now().Add(time.Minute)
	calls := []Call{
		{RequestID: "cut", Status: 200, TimingData: `{"end_reason":"incomplete"}`},
		{RequestID: "ok", Status: 200, TimingData: `{"end_reason":"completed"}`},
		{RequestID: "bad", Status: 200, TimingData: "invalid"},
		{RequestID: "old", Status: 200},
		{RequestID: "failed", Status: 502, TimingData: `{"end_reason":"incomplete"}`},
	}
	if err := a.db.Create(&calls).Error; err != nil {
		t.Fatal(err)
	}
	data := loginRequest(t, a.router(), ticket, "GET", "logs?status=incomplete", "", 200)
	page := readIntegration[struct{ Items []logView }](t, data)
	if len(page.Items) != 1 || page.Items[0].RequestID != "cut" {
		t.Fatalf("wrong truncation filter: %s", data)
	}
	var out bytes.Buffer
	if err := writeLogCSV(&out, a.db.Model(&Call{}).Where(incompleteCallSQL), a.loc, 5); err != nil {
		t.Fatal(err)
	}
	records, err := csv.NewReader(&out).ReadAll()
	if err != nil || len(records) != 2 || records[1][12] != "回复未完成" || records[1][13] != "200" {
		t.Fatalf("wrong CSV result: %v, err %v", records, err)
	}
	quality, err := loadUsageQuality(a.db.Model(&Call{}))
	if err != nil || quality.Incomplete != 1 {
		t.Fatalf("dashboard incomplete count %d, err %v", quality.Incomplete, err)
	}
}
