package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func testRelay(t *testing.T, path, body string, routes ...Route) (*httptest.ResponseRecorder, Usage) {
	t.Helper()
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, path+"?token=client-secret", strings.NewReader(body))
	c.Request.Header.Set("Authorization", "Bearer employee-key")
	c.Request.Header.Set("Cookie", "private=value")
	var r relayRequest
	if err := r.parse(path, []byte(body)); err != nil {
		t.Fatal(err)
	}
	var u Usage
	client := newApp(nil, Config{Timeout: 5}, time.UTC, nil).client
	r.forward(c, client, routes, "sample-id", &u)
	client.CloseIdleConnections()
	return rec, u
}

func TestRelayValidationAndHold(t *testing.T) {
	for _, bad := range []string{
		`{}`, `[]`, `null`, `{"model":"  "}`, `{"model":"m","stream":"true"}`,
		`{"model":"m","stream":true,"stream_options":["bad"]}`,
		`{"model":"m","max_tokens":3,"max_completion_tokens":5}`,
		`{"model":"m","max_tokens":-20}`, `{"model":"m","max_tokens":0.5}`, `{"model":"m","n":-1}`,
	} {
		var r relayRequest
		if r.parse("/v1/chat/completions", []byte(bad)) == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	var r relayRequest
	raw := []byte(`{"model":"m","max_completion_tokens":54,"n":3}`)
	if r.parse("/v1/chat/completions", raw) != nil || r.maxOutput != 162 || r.maxInput < int64(len(raw)) {
		t.Fatal("incorrect reservation")
	}
	for _, test := range []struct{ path, body string }{
		{"/v1/embeddings", `{"model":"m","stream":true}`},
		{"/v1/responses", `{"model":"m","background":true}`},
		{"/v1/responses", `{"model":"m","max_output_tokens":-1}`},
		{"/v1/unsafe", `{"model":"m"}`},
	} {
		var bad relayRequest
		if bad.parse(test.path, []byte(test.body)) == nil {
			t.Errorf("accepted %v", test)
		}
	}
}

func TestRelayModelsRequiresBearer(t *testing.T) {
	for _, header := range []string{"", "Basic password", "Bearer invalid"} {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		c.Request.Header.Set("Authorization", header)
		new(App).relay(c)
		if rec.Code != 401 || rec.Header().Get("WWW-Authenticate") != "Bearer" || len(rec.Header().Get("X-Request-Id")) != 32 {
			t.Errorf("missing authentication or trace metadata on %q", header)
		}
	}
}

func TestAnthropicKeyAndRoutes(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	req.Header.Set("X-Api-Key", "first")
	if relayKey(req) != "first" {
		t.Fatal("missing x-api-key support")
	}
	req.Header.Set("Authorization", "Bearer second")
	if relayKey(req) != "" {
		t.Fatal("conflicting employee credentials accepted")
	}
	req.Header.Set("Authorization", "Bearer first")
	if relayKey(req) != "first" {
		t.Fatal("matching employee keys rejected")
	}
	req.Header.Add("X-Api-Key", "first")
	if relayKey(req) != "" {
		t.Fatal("duplicate key headers accepted")
	}
	req.Header.Del("X-Api-Key")
	if relayKey(req) != "first" {
		t.Fatal("missing bearer support")
	}
	req.Header.Del("Authorization")
	req.Header.Set("X-Api-Key", "first")
	req.URL.Path = "/v1/models"
	if relayKey(req) != "first" {
		t.Fatal("x-api-key cannot list models")
	}
	req.URL.Path = "/v1/responses"
	if relayKey(req) != "" {
		t.Fatal("x-api-key bypassed OpenAI authorization")
	}
	routes := []Route{{Protocol: "anthropic"}, {Protocol: "openai"}, {Protocol: "unknown"}, {}}
	anthropic := relayRoutes(routes, "/messages")
	if len(anthropic) != 1 || anthropic[0].Protocol != "anthropic" {
		t.Fatal("cross-protocol messages routing")
	}
	openai := relayRoutes(routes, "/chat/completions")
	if len(openai) != 2 || openai[0].Protocol != "openai" || openai[1].Protocol != "" {
		t.Fatal("OpenAI routing changed")
	}
}

func TestAnthropicHeaderAllowlist(t *testing.T) {
	src := make(http.Header)
	dst := make(http.Header)
	src.Set("Authorization", "Bearer employee-key")
	src.Set("X-Api-Key", "employee-key")
	src.Set("Anthropic-Version", "2023-06-01")
	src.Set("Anthropic-Beta", "tools-2024-04-04, prompt-caching-2024-07-31")
	src.Set("Anthropic-Dangerous-Direct-Browser-Access", "true")
	if !anthropicHeaders(dst, src, "upstream-key") || len(dst) != 3 || dst.Get("X-Api-Key") != "upstream-key" || dst.Get("Anthropic-Version") != "2023-06-01" || dst.Get("Anthropic-Beta") != "tools-2024-04-04,prompt-caching-2024-07-31" {
		t.Fatal("invalid header forwarding")
	}
	src.Set("Anthropic-Beta", "unsafe value")
	if anthropicHeaders(dst, src, "upstream-key") {
		t.Fatal("invalid beta flag accepted")
	}
	src.Del("Anthropic-Beta")
	src.Set("Anthropic-Version", "invalid-version")
	if anthropicHeaders(dst, src, "upstream-key") {
		t.Fatal("invalid version accepted")
	}
}

func TestAnthropicMessages(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" || r.URL.RawQuery != "" || r.Header.Get("X-Api-Key") != "upstream-key" || r.Header.Get("Authorization") != "" || r.Header.Get("Anthropic-Version") != "2023-06-01" || r.Header.Get("Cookie") != "" {
			t.Error("unsafe or malformed Anthropic upstream request")
		}
		var body struct {
			Model   string
			Stream  bool
			Max     int             `json:"max_tokens"`
			Options json.RawMessage `json:"stream_options"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.Model != "claude-example" || body.Options != nil {
			t.Error("messages must retain native schema")
		}
		if !body.Stream {
			if body.Max != 4096 {
				t.Error("wrong default max_tokens")
			}
			fmt.Fprint(w, `{"type":"message","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":10,"output_tokens":5,"cache_read_input_tokens":0}}`)
			return
		}
		if body.Max != 256 {
			t.Error("overwrote user-supplied max_tokens")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, ev := range [][2]string{
			{"message_start", `"message":{"usage":{"input_tokens":6,"cache_creation_input_tokens":30,"cache_read_input_tokens":40,"output_tokens":1}}`},
			{"ping", ""},
			{"content_block_delta", `"delta":{"type":"text_delta","text":"hello"}`},
			{"message_delta", `"usage":{"output_tokens":3}`},
			{"message_delta", `"usage":{"output_tokens":10}`},
			{"message_stop", ""},
		} {
			suffix := ""
			if ev[1] != "" {
				suffix = "," + ev[1]
			}
			fmt.Fprintf(w, "event: %s\ndata: {\"type\":\"%s\"%s}\n\n", ev[0], ev[0], suffix)
			w.(http.Flusher).Flush()
		}
	}))
	defer s.Close()
	route := Route{BaseURL: s.URL + "/v1", APIKey: "upstream-key", UpstreamModel: "claude-example", Protocol: "anthropic"}
	rec, u := testRelay(t, "/v1/messages", `{"model":"c","messages":[]}`, route)
	if u.Input != 10 || u.Output != 5 || u.Estimated || u.Status != 200 || !strings.Contains(rec.Body.String(), `"text":"ok"`) {
		t.Fatal("wrong message usage")
	}
	rec, u = testRelay(t, "/v1/messages", `{"model":"c","stream":true,"max_tokens":256,"messages":[]}`, route)
	if u.Input != 76 || u.CacheRead != 40 || u.CacheWrite != 30 || u.Output != 10 || u.Estimated || u.Status != 200 || !rec.Flushed || !strings.Contains(rec.Body.String(), "event: message_stop") || !strings.Contains(rec.Body.String(), "hello") {
		t.Fatalf("wrong cumulative message usage: %d / %d (estimated %t), status %d", u.Input, u.Output, u.Estimated, u.Status)
	}
}

func TestAnthropicFailureIsSanitized(t *testing.T) {
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest("POST", "/v1/messages", nil)
	c.Request.Header.Set("Authorization", "Bearer first")
	c.Request.Header.Set("X-Api-Key", "second")
	new(App).relay(c)
	if rec.Code != 401 || !strings.Contains(rec.Body.String(), `"type":"error"`) {
		t.Fatal("missing Anthropic error envelope")
	}
	stream := strings.NewReader("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":22}}}\n\nevent: error\ndata: {\"type\":\"error\",\"error\":{\"message\":\"sensitive\"}}\n\n")
	rec = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest("POST", "/v1/messages", nil)
	u := Usage{Status: 200, Route: Route{Protocol: "anthropic"}}
	r := relayRequest{path: "/messages", stream: true}
	r.receiveStream(c, stream, &u)
	if u.Status != 502 || u.Input != 22 || !u.Estimated || !strings.Contains(rec.Body.String(), "event: error") || strings.Contains(rec.Body.String(), "sensitive") {
		t.Fatal("unsafe or incorrectly metered stream failure")
	}
}

func TestRelayEstimatedUsage(t *testing.T) {
	var r relayRequest
	if err := r.parse("/v1/chat/completions", []byte(`{"model":"m","max_tokens":20,"stream":true}`)); err != nil {
		t.Fatal(err)
	}
	var meter relayMeter
	for _, chunk := range []string{
		`{"choices":[{"delta":{"role":"assistant"}}]}`,
		`{"choices":[{"delta":{"content":"你好"}}]}`,
		`{"choices":[{"delta":{"content":"ABC"}}]}`,
		`{"choices":[{"delta":{},"finish_reason":"stop"}]}`,
	} {
		if !meter.observe([]byte(chunk), Route{}, true) {
			t.Fatal("valid event rejected")
		}
	}
	var u Usage
	meter.settle(&r, &u)
	if !meter.complete || !u.Estimated || !u.Uncertain || u.Input != 0 || u.Output != 0 {
		t.Error("unreported usage must not be derived from stream content")
	}
}

func TestRelaySanitizedFailoverAndStream(t *testing.T) {
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		if req.URL.Path == "/first/chat/completions" {
			http.Error(w, "secret from first", 429)
			return
		}
		if req.URL.Path != "/v1/chat/completions" || req.URL.RawQuery != "" || req.Header.Get("Authorization") != "Bearer second-private" || req.Header.Get("Cookie") != "" || req.Header.Get("X-Request-Id") != "sample-id" {
			t.Error("invalid upstream path, auth or forwarded client headers")
		}
		var body struct {
			Model   string
			Stream  bool
			Options map[string]bool `json:"stream_options"`
			Max     int             `json:"max_completion_tokens"`
		}
		if json.NewDecoder(req.Body).Decode(&body) != nil || !body.Stream || !body.Options["include_usage"] || !body.Options["extra"] || body.Model != "gpt-5-example" || body.Max != 4096 {
			t.Errorf("incorrect upstream payload: %+v", body)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Set-Cookie", "private=secret")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hello\"}}]}\r\n\r\n")
		w.(http.Flusher).Flush()
		fmt.Fprint(w, "data: {\"usage\":{\"prompt_tokens\":100,\ndata: \"completion_tokens\":12}}\n\ndata: [DONE]\n\n")
	}))
	defer s.Close()
	rec, u := testRelay(t, "/v1/chat/completions", `{"model":"public","stream":true,"stream_options":{"extra":true}}`,
		Route{BaseURL: s.URL + "/first", APIKey: "first-private"},
		Route{Channel: "second", BaseURL: s.URL + "/v1/", APIKey: "second-private", UpstreamModel: "gpt-5-example"})
	if calls.Load() != 2 || u.Route.Channel != "second" || u.Status != 200 || u.Estimated || u.Input != 100 || u.Output != 12 {
		t.Errorf("wrong final route/status or usage: %s %d %d %d", u.Route.Channel, u.Status, u.Input, u.Output)
	}
	if rec.Code != 200 || !rec.Flushed || strings.Contains(rec.Body.String(), "secret") || !strings.Contains(rec.Body.String(), "Hello") || !strings.Contains(rec.Body.String(), "[DONE]") || rec.Header().Get("Set-Cookie") != "" {
		t.Errorf("stream corrupted or leaked upstream details")
	}
}

func TestRelayResponsesAndEmbedding(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		switch req.URL.Path {
		case "/responses":
			if !strings.Contains(string(body), `"max_output_tokens":4096`) {
				t.Error("wrong max_output_tokens")
			}
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			fmt.Fprint(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"error\":null,\"usage\":{\"input_tokens\":30,\"output_tokens\":5}}}\n\n")
		case "/embeddings":
			if strings.Contains(string(body), "max_tokens") {
				t.Error("unexpected output limit on embeddings")
			}
			fmt.Fprint(w, `{"data":[],"usage":{"prompt_tokens":12,"total_tokens":12}}`)
		case "/chat/completions":
			fmt.Fprint(w, `{"choices":[{"message":{"content":"hi"}}],"usage":{"total_tokens":10,"completion_tokens":0}}`)
		}
	}))
	defer s.Close()
	rec, u := testRelay(t, "/v1/responses", `{"model":"r","stream":true}`, Route{BaseURL: s.URL})
	if !strings.Contains(rec.Body.String(), "event: response.completed") || u.Status != 200 || u.Input != 30 || u.Output != 5 || u.Estimated {
		t.Fatal("responses usage or event not preserved")
	}
	_, u = testRelay(t, "/v1/embeddings", `{"model":"e"}`, Route{BaseURL: s.URL})
	if u.Input != 12 || u.Output != 0 || u.Estimated || u.Status != 200 {
		t.Fatal("embedding usage not preserved")
	}
	_, u = testRelay(t, "/v1/chat/completions", `{"model":"c"}`, Route{BaseURL: s.URL})
	if u.Input != 10 || u.Output != 0 || u.Estimated || u.Status != 200 {
		t.Fatal("explicit zero not preserved")
	}
}

func TestRelayInterruptedStreamNeverRetried(t *testing.T) {
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\ndata: {\"error\":{\"message\":\"private diagnostic\"}}\n\n")
	}))
	defer s.Close()
	rec, u := testRelay(t, "/v1/chat/completions", `{"model":"m","stream":true}`, Route{BaseURL: s.URL}, Route{BaseURL: s.URL})
	if calls.Load() != 1 || u.Status != 502 || !u.Estimated || !u.Uncertain || u.Input != 0 || u.Output != 0 || strings.Contains(rec.Body.String(), "private") || !strings.Contains(rec.Body.String(), "partial") || !strings.Contains(rec.Body.String(), `"error"`) {
		t.Fatal("interrupted streams must only return safe errors and charge no unreported usage")
	}
}

func TestRelaySuppressesUpstreamErrorsAndRedirects(t *testing.T) {
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		switch req.URL.Path {
		case "/bad/responses":
			http.Error(w, "private diagnostic", 400)
		case "/redirect/responses":
			http.Redirect(w, req, "/elsewhere", 307)
		case "/json/responses":
			fmt.Fprint(w, `{"error":{"message":"private diagnostic"}}`)
		case "/echo/responses":
			fmt.Fprint(w, `{"output":"private-secret"}`)
		default:
			t.Error("followed redirect or retried a rejected request")
		}
	}))
	defer s.Close()
	for _, test := range []struct {
		route  string
		status int
	}{{"bad", 400}, {"redirect", 502}, {"json", 502}, {"echo", 502}} {
		rec, u := testRelay(t, "/v1/responses", `{"model":"r"}`, Route{BaseURL: s.URL + "/" + test.route, APIKey: "private-secret"}, Route{BaseURL: s.URL})
		if u.Status != test.status || rec.Code != test.status || u.Input != 0 || u.Output != 0 || strings.Contains(rec.Body.String(), "private") {
			t.Errorf("wrong handling of %s", test.route)
		}
	}
	if calls.Load() != 4 {
		t.Error("unexpected retry")
	}
}
