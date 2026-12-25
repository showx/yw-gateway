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

`, 0, 0, true},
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
	if u.Input != 0 || u.Output != 0 || !u.Estimated || !u.InputEstimated || !u.OutputEstimated || !u.Uncertain {
		t.Errorf("chat total %d/%d", u.Input, u.Output)
	}
	u, _ = usageFixture(t, "/v1/messages", `{"model":"m"}`, `{"type":"message","content":[{"type":"text","text":"hello!"}]}`)
	if u.Output != 0 || !u.Estimated || !u.OutputEstimated || !u.Uncertain {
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
		{`{"inputTokens":72}`, 72, 0, true},
		{`{"outputTokens":5}`, 0, 5, true},
	} {
		s := textFixture()
		s.events[len(s.events)-2] = textRPC("thread/tokenUsage/updated", `{"threadId":"a","turnId":"b","tokenUsage":{"total":`+tc.value+`}}`)
		_, u := fakeChatGPT(t, s, "/responses", simpleChatGPT)
		if u.Input != tc.in || u.Output != tc.out || u.Estimated != tc.estimated {
			t.Errorf("%s got %d/%d estimated=%t", tc.value, u.Input, u.Output, u.Estimated)
		}
	}
}

func TestMeterLargeInterruptedRequest(t *testing.T) {
	// A 69,591,969-byte body used to become 23,197,323 "input tokens"
	// even if the only upstream event was response.created.
	for _, delta := range []string{"", `data: {"type":"response.output_text.delta","delta":"hello"}` + "\n\n"} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
		r := relayRequest{path: "/responses", stream: true, maxInput: 69_591_969 + 32, maxOutput: 4096}
		u := Usage{Status: 200}
		r.receiveStream(c, strings.NewReader(`data: {"type":"response.created","response":{"usage":null}}`+"\n\n"+delta), &u)
		if u.Status != 502 || !u.InputEstimated || !u.OutputEstimated || !u.Estimated || !u.Uncertain || u.Input != 0 || u.Output != 0 {
			t.Fatalf("interrupted response must have no chargeable tokens: %+v", u)
		}
	}
	u, _ := usageFixture(t, "/v1/responses", `{"model":"m","stream":true}`, "")
	if u.Status != 502 || u.Input != 0 || u.Output != 0 || u.Estimated {
		t.Fatal("no stream events should not create a usage estimate")
	}
}

func TestMeterCacheCounters(t *testing.T) {
	for _, tc := range []struct {
		name, path, usage    string
		in, read, write, out int64
	}{
		{"responses", "/v1/responses", `{"input_tokens":100000,"input_tokens_details":{"cached_tokens":90000},"output_tokens":1000}`, 100000, 90000, 0, 1000},
		{"chat aliases", "/v1/chat/completions", `{"prompt_tokens":100,"prompt_tokens_details":{"cached_tokens":80,"cache_write_tokens":10},"cache_read_input_tokens":80,"cache_creation_input_tokens":10,"completion_tokens":4}`, 100, 80, 10, 4},
		{"cache and total", "/v1/responses", `{"input_tokens_details":{"cached_tokens":50,"cache_creation_tokens":20},"output_tokens":3,"total_tokens":78}`, 75, 50, 20, 3},
		{"compatible", "/v1/chat/completions", `{"prompt_tokens":30,"prompt_cache_hit_tokens":25,"cache_write_input_tokens":3,"total_tokens":32}`, 30, 25, 3, 2},
		{"embedding", "/v1/embeddings", `{"total_tokens":30,"cached_tokens":25}`, 30, 25, 0, 0},
		{"messages aggregate", "/v1/messages", `{"input_tokens":7,"cache_read_input_tokens":40,"cache_creation_input_tokens":15,"cache_creation":{"ephemeral_5m_input_tokens":5,"ephemeral_1h_input_tokens":10},"output_tokens":4}`, 62, 40, 15, 4},
		{"messages TTL fallback", "/v1/messages", `{"input_tokens":7,"cache_read_input_tokens":40,"cache_creation":{"ephemeral_5m_input_tokens":5,"ephemeral_1h_input_tokens":10},"output_tokens":4}`, 62, 40, 15, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u, _ := usageFixture(t, tc.path, `{"model":"m"}`, `{"usage":`+tc.usage+`}`)
			if u.Status != 200 || u.Estimated || u.Uncertain || u.Input != tc.in || u.Output != tc.out || u.CacheRead != tc.read || u.CacheWrite != tc.write {
				t.Fatalf("wrong cache accounting: %+v", u)
			}
		})
	}
}

func TestMeterCumulativeCacheUsage(t *testing.T) {
	const sse = `data: {"type":"response.created","response":{"usage":{"input_tokens":100,"input_tokens_details":{"cached_tokens":75,"cache_write_tokens":10}}}}

data: {"type":"response.in_progress","usage":{"input_tokens_details":{"cached_tokens":75,"cache_write_tokens":10}}}

data: {"type":"response.completed","response":{"usage":{"input_tokens_details":{"cache_write_tokens":0},"output_tokens":4}}}

`
	u, _ := usageFixture(t, "/v1/responses", `{"model":"m","stream":true}`, sse)
	if u.Status != 200 || u.Estimated || u.Input != 100 || u.CacheRead != 75 || u.CacheWrite != 0 || u.Output != 4 {
		t.Fatalf("repeated counters, omitted fields or explicit zero not handled: %+v", u)
	}
}

func TestMeterInvalidOrMissingSide(t *testing.T) {
	for _, raw := range []string{
		`"input_tokens":-1`,
		`"input_tokens":17179869184`,
		`"input_tokens":12,"input_tokens_details":{"cached_tokens":-2}`,
		`"input_tokens":12,"input_tokens_details":"invalid"`,
		`"input_tokens":12,"cache_write_tokens":2.75`,
		`"input_tokens":12,"cache_read_tokens":"invalid"`,
		`"input_tokens":12,"cache_creation_input_tokens":99999999999999999999999999`,
		`"input_tokens":12,"input_tokens_details":{"cached_tokens":11,"cache_write_tokens":4}`,
		`"input_tokens":12,"cached_tokens":13`,
		`"total_tokens":1`,
		`"cache_read_tokens":4`,
	} {
		u, _ := usageFixture(t, "/v1/responses", `{"model":"m"}`, `{"usage":{"output_tokens":3,`+raw+`}}`)
		if u.Status != 200 || !u.Estimated || !u.Uncertain || !u.InputEstimated || u.OutputEstimated || u.Input != 0 || u.CacheRead != 0 || u.CacheWrite != 0 || u.Output != 3 {
			t.Fatalf("invalid input %s affected billing: %+v", raw, u)
		}
	}
	for _, raw := range []string{
		`{"usage":{"input_tokens":31,"cached_tokens":11}}`,
		`{"usage":{"input_tokens":31,"cached_tokens":11,"output_tokens":-1}}`,
		`{"usage":{"input_tokens":31,"cached_tokens":11,"output_tokens":true}}`,
	} {
		u, _ := usageFixture(t, "/v1/responses", `{"model":"m"}`, raw)
		if u.Status != 200 || !u.Estimated || !u.Uncertain || u.InputEstimated || !u.OutputEstimated || u.Input != 31 || u.CacheRead != 11 || u.Output != 0 {
			t.Fatalf("invalid output affected known input: %+v", u)
		}
	}
	const begin = `data: {"type":"message_start","message":{"usage":{"input_tokens":7,"cache_read_input_tokens":19,"output_tokens":1}}}

`
	u, _ := usageFixture(t, "/v1/messages", `{"model":"m","stream":true}`, begin)
	if u.Status != 502 || !u.Estimated || u.InputEstimated || !u.OutputEstimated || u.Input != 26 || u.CacheRead != 19 || u.Output != 0 {
		t.Fatalf("charged provisional output or lost known input after interruption: %+v", u)
	}
}

func TestMeterCodexCacheUsage(t *testing.T) {
	for _, tc := range []struct{ path, body, counters, details string }{
		{"/responses", simpleChatGPT, `"total":{"inputTokens":91,"cachedInputTokens":67,"cacheWriteInputTokens":4,"outputTokens":6},"last":{"inputTokens":9}`, "input_tokens_details"},
		{"/chat/completions", `{"model":"public","messages":[{"role":"user","content":"hi"}]}`, `"last":{"inputTokens":91,"cachedInputTokens":67,"cacheCreationInputTokens":4,"totalTokens":97}`, "prompt_tokens_details"},
	} {
		s := textFixture()
		s.events[len(s.events)-2] = textRPC("thread/tokenUsage/updated", `{"threadId":"a","turnId":"b","tokenUsage":{`+tc.counters+`}}`)
		rec, u := fakeChatGPT(t, s, tc.path, tc.body)
		if u.Status != 200 || u.Estimated || u.Input != 91 || u.CacheRead != 67 || u.CacheWrite != 4 || u.Output != 6 ||
			!strings.Contains(rec.Body.String(), tc.details) || !strings.Contains(rec.Body.String(), `"cached_tokens":67`) || !strings.Contains(rec.Body.String(), `"cache_write_tokens":4`) {
			t.Fatalf("missing Codex cache data: %+v", u)
		}
	}
}
