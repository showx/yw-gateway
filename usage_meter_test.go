package main

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// A local upstream fixture: no network, profile, credentials or database.
func usageFixture(t *testing.T, path, body, response string) (Usage, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest("POST", path, nil)
	r := relayRequest{}
	if err := r.parse(path, []byte(body)); err != nil {
		t.Fatal(err)
	}
	u := Usage{Status: 200}
	if path == "/v1/messages" {
		u.Route.Protocol = "anthropic"
	}
	if r.stream {
		r.receiveStream(c, strings.NewReader(response), &u)
	} else {
		r.receiveJSON(c, strings.NewReader(response), &u)
	}
	return u, rec.Body.String()
}

func TestMeterPartialCounters(t *testing.T) {
	for _, tc := range []struct {
		path, body string
		in, out    int64
		approx     bool
	}{
		{"/v1/chat/completions", `data: {"usage":{"prompt_tokens":91,"completion_tokens":0}}

data: {"usage":{"completion_tokens":4}}

data: {"usage":{"completion_tokens":7}}

data: [DONE]

`, 91, 7, false},
		{"/v1/responses", `event: response.created
data: {"type":"response.created","response":{"usage":{"input_tokens":90}}}

event: response.completed
data: {"type":"response.completed","response":{"usage":{"output_tokens":0}}}

`, 90, 0, false},
		{"/v1/responses", `event: response.completed
data: {"type":"response.completed","response":{"output":[{"type":"message","content":[{"type":"output_text","text":"hello!"}]}]}}

`, 9, 2, true},
	} {
		u, _ := usageFixture(t, tc.path, `{"model":"m","stream":true}`, tc.body)
		if u.Input != tc.in || u.Output != tc.out || u.Estimated != tc.approx || u.Status != 200 {
			t.Errorf("%s got %d/%d estimated=%v status=%d", tc.path, u.Input, u.Output, u.Estimated, u.Status)
		}
	}
}

func TestMeterTruncatedStreams(t *testing.T) {
	const chatOne = `data: {"choices":[{"index":0,"delta":{"content":"hi"},"finish_reason":"stop"}]}

`
	const chatTwo = `data: {"choices":[{"index":1,"delta":{"content":"bye"},"finish_reason":"stop"}]}

`
	for _, tc := range []struct{ path, body string }{
		{"/v1/chat/completions", chatOne + chatOne},
		{"/v1/chat/completions", chatOne + "data: [DONE]\n\n"},
		{"/v1/messages", `data: {"type":"message_start","message":{"usage":{"input_tokens":45}}}

data: [DONE]

`},
		{"/v1/responses", `data: {"type":"response.output_text.delta","delta":"hi"}

data: [DONE]

`},
	} {
		u, out := usageFixture(t, tc.path, `{"model":"m","stream":true,"n":2}`, tc.body)
		if u.Status != 502 || !strings.Contains(out, `"error"`) || strings.Contains(out, "[DONE]") {
			t.Errorf("%s silently completed, status %d", tc.path, u.Status)
		}
	}
	u, _ := usageFixture(t, "/v1/chat/completions", `{"model":"m","stream":true,"n":2}`, chatOne+chatTwo)
	if u.Status != 200 {
		t.Error("both choices finished")
	}
}

func TestMeterFailedResponses(t *testing.T) {
	for _, event := range []string{"response.failed", "response.cancelled", "error"} {
		data := `data: {"type":"response.output_text.delta","delta":"hello"}

event: ` + event + `
data: {"type":"` + event + `","response":{"usage":{"input_tokens":31,"output_tokens":7},"error":{"message":"private"}}}

`
		u, out := usageFixture(t, "/v1/responses", `{"model":"m","stream":true}`, data)
		if u.Input != 31 || u.Output != 7 || u.Estimated || u.Status != 502 || strings.Contains(out, "private") {
			t.Errorf("%s lost reported usage %d/%d estimated=%v status=%d", event, u.Input, u.Output, u.Estimated, u.Status)
		}
	}
	u, out := usageFixture(t, "/v1/responses", `{"model":"m"}`, `{"status":"cancelled","usage":{"input_tokens":33,"output_tokens":0}}`)
	if u.Status != 502 || u.Input != 33 || u.Output != 0 || u.Estimated || strings.Contains(out, `"status":"cancelled"`) {
		t.Error("wrong cancelled JSON status or usage")
	}
}

func TestMeterExplicitStreamError(t *testing.T) {
	for _, tc := range []struct{ path, stream string }{
		{"/v1/chat/completions", `data: {"choices":[{"index":0,"finish_reason":"error","delta":{"content":"private"}}]}

data: [DONE]

`},
		{"/v1/responses", `event: error
event: response.completed
data: {"type":"response.completed","message":"private"}

`},
	} {
		u, out := usageFixture(t, tc.path, `{"model":"m","stream":true}`, tc.stream)
		if u.Status != 502 || strings.Contains(out, "private") || strings.Contains(out, "[DONE]") || u.Input != 0 || u.Output != 0 {
			t.Errorf("%s leaked an error event or counted it as a successful request", tc.path)
		}
	}
}

func TestMeterTotalOnlyAndMissingContent(t *testing.T) {
	u, _ := usageFixture(t, "/v1/embeddings", `{"model":"m"}`, `{"data":[],"usage":{"total_tokens":51}}`)
	if u.Input != 51 || u.Output != 0 || u.Estimated {
		t.Errorf("embedding total %d", u.Input)
	}
	u, _ = usageFixture(t, "/v1/chat/completions", `{"model":"m"}`, `{"choices":[{"message":{"content":"hello!"}}],"usage":{"total_tokens":51}}`)
	if u.Input+u.Output != 51 || u.Output != 2 || !u.Estimated {
		t.Errorf("chat total %d/%d", u.Input, u.Output)
	}
	u, _ = usageFixture(t, "/v1/messages", `{"model":"m"}`, `{"type":"message","content":[{"type":"text","text":"hello!"}]}`)
	if u.Output != 2 || !u.Estimated {
		t.Errorf("counted message envelope, output %d", u.Output)
	}
}

func TestMeterChatGPTExplicitAndMissingZero(t *testing.T) {
	for _, tc := range []struct {
		value     string
		in, out   int64
		estimated bool
	}{
		{`{"inputTokens":0,"outputTokens":0}`, 0, 0, false},
		{`{"inputTokens":72}`, 72, 4, true},
		{`{"outputTokens":5}`, 4, 5, true},
	} {
		s := textFixture()
		s.events[len(s.events)-2] = textRPC("thread/tokenUsage/updated", `{"threadId":"a","turnId":"b","tokenUsage":{"total":`+tc.value+`}}`)
		_, u := fakeChatGPT(t, s, "/responses", simpleChatGPT)
		if u.Input != tc.in || u.Output != tc.out || u.Estimated != tc.estimated {
			t.Errorf("%s got %d/%d estimated=%t", tc.value, u.Input, u.Output, u.Estimated)
		}
	}
}
