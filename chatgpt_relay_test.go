package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
)

// No Codex installation, profile, credentials, or remote endpoint is used.
type textSessionFixture struct {
	calls  []string
	params []gin.H
	reply  map[string]string
	events []rpcEvent
	closed bool
}

func (s *textSessionFixture) Call(method string, params, result any) error {
	s.calls = append(s.calls, method)
	s.params = append(s.params, params.(gin.H))
	if raw, ok := s.reply[method]; ok {
		if result == nil {
			return nil
		}
		return json.Unmarshal([]byte(raw), result)
	}
	return errors.New("unexpected RPC")
}
func (s *textSessionFixture) Close() { s.closed = true }
func (s *textSessionFixture) Next() (rpcEvent, error) {
	if len(s.events) == 0 {
		return rpcEvent{}, io.EOF
	}
	n := s.events[0]
	s.events = s.events[1:]
	return n, nil
}
func textRPC(method, params string) rpcEvent {
	return rpcEvent{Method: method, Params: json.RawMessage(params)}
}
func textFixture() *textSessionFixture {
	return &textSessionFixture{
		reply: map[string]string{
			"account/read": `{"account":{"type":"chatgpt","email":"fake@example.invalid"}}`,
			"thread/start": `{"thread":{"id":"a","ephemeral":true,"environments":[]},"model":"model-private","modelProvider":"openai","approvalPolicy":"never","sandbox":{"type":"readOnly","networkAccess":false}}`,
			"turn/start":   `{"turn":{"id":"b","status":"inProgress","items":[]}}`,
		},
		events: []rpcEvent{
			textRPC("remoteControl/status/changed", `{}`),
			textRPC("thread/started", `{}`),
			textRPC("turn/started", `{"threadId":"a","turn":{"id":"b","status":"inProgress","items":[]}}`),
			textRPC("item/started", `{"threadId":"a","turnId":"b","item":{"id":"reason","type":"reasoning"}}`),
			textRPC("item/reasoning/textDelta", `{"threadId":"a","turnId":"b","itemId":"reason","delta":"internal-marker"}`),
			textRPC("item/completed", `{"threadId":"a","turnId":"b","item":{"id":"reason","type":"reasoning","text":"internal-marker"}}`),
			textRPC("item/started", `{"threadId":"a","turnId":"b","item":{"id":"progress","type":"agentMessage","phase":"commentary"}}`),
			textRPC("item/agentMessage/delta", `{"threadId":"a","turnId":"b","itemId":"progress","delta":"internal-marker"}`),
			textRPC("item/started", `{"threadId":"a","turnId":"b","item":{"id":"answer","type":"agentMessage","phase":"final_answer"}}`),
			textRPC("item/agentMessage/delta", `{"threadId":"a","turnId":"b","itemId":"answer","delta":"你好"}`),
			textRPC("item/agentMessage/delta", `{"threadId":"a","turnId":"b","itemId":"answer","delta":"世界"}`),
			textRPC("item/completed", `{"threadId":"a","turnId":"b","item":{"id":"answer","type":"agentMessage","text":"你好世界","phase":"final_answer"}}`),
			textRPC("thread/tokenUsage/updated", `{"threadId":"a","turnId":"b","tokenUsage":{"total":{"inputTokens":91,"outputTokens":6},"last":{"inputTokens":3,"outputTokens":2}}}`),
			textRPC("turn/completed", `{"threadId":"a","turn":{"id":"b","status":"completed","items":[]}}`),
		},
	}
}

func fakeChatGPT(t *testing.T, s *textSessionFixture, path, body string, change ...func(*http.Request)) (*httptest.ResponseRecorder, Usage) {
	t.Helper()
	return fakeChatGPTAccess(t, s, false, path, body, change...)
}

func fakeChatGPTAccess(t *testing.T, s *textSessionFixture, assigned bool, path, body string, change ...func(*http.Request)) (*httptest.ResponseRecorder, Usage) {
	t.Helper()
	return fakeChatGPTLimit(t, s, assigned, defaultChatGPTOutputKiB, path, body, change...)
}

func fakeChatGPTLimit(t *testing.T, s *textSessionFixture, assigned bool, kib int, path, body string, change ...func(*http.Request)) (*httptest.ResponseRecorder, Usage) {
	t.Helper()
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	req := httptest.NewRequest("POST", "http://127.0.0.1:27831/v1"+path, strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:50000"
	c.Request = req
	for _, edit := range change {
		edit(req)
	}
	r := relayRequest{codexTimeout: time.Second * 15, chatGPTDefaultKiB: kib}
	if err := r.parse(req.URL.Path, []byte(body)); err != nil {
		t.Fatal(err)
	}
	u := Usage{timing: newRequestTiming()}
	r.runChatGPT(c, Route{ChatProfile: "isolated-test", ChatLAN: assigned, UpstreamModel: "model-private"}, "traceid", &u, func(ctx context.Context, id string) (chatGPTSession, error) {
		if _, ok := ctx.Deadline(); !ok || id != "isolated-test" {
			t.Fatal("missing isolation or timeout")
		}
		return s, nil
	})
	if len(s.calls) > 0 && !s.closed {
		t.Fatal("session not closed")
	}
	for _, marker := range []string{"model-private", "isolated-test", "internal-marker", "example.invalid"} {
		if strings.Contains(rec.Body.String(), marker) || strings.Contains(u.Error, marker) {
			t.Fatal("internal data leaked")
		}
	}
	return rec, u
}

const simpleChatGPT = `{"model":"public","input":"test prompt"}`

func TestChatGPTAssignedChannelLAN(t *testing.T) {
	lan := func(r *http.Request) {
		r.RemoteAddr = net.IPv4(10, 1, 1, 2).String() + ":48888"
		r.Host = net.IPv4(10, 1, 1, 3).String() + ":27831"
	}
	s := textFixture()
	rec, u := fakeChatGPTAccess(t, s, true, "/responses", simpleChatGPT, lan)
	if rec.Code != 200 || u.Output != 6 || !strings.Contains(rec.Body.String(), "你好世界") {
		t.Fatal("assigned channel should accept direct LAN calls")
	}
	for _, test := range []struct {
		assigned bool
		edit     func(*http.Request)
	}{
		{false, lan},
		{true, func(r *http.Request) { r.Header.Set("X-Forwarded-For", "127.0.0.1") }},
		{true, func(r *http.Request) { r.Header.Set("Origin", "http://other.invalid") }},
		{true, func(r *http.Request) { r.RemoteAddr = "192.0.2.6:50001" }},
		{true, func(r *http.Request) { r.Host = "127.0.0.1:27831" }},
	} {
		s := textFixture()
		rec, _ := fakeChatGPTAccess(t, s, test.assigned, "/responses", simpleChatGPT, lan, test.edit)
		if rec.Code != 403 || len(s.calls) != 0 {
			t.Fatal("unexpected access to a ChatGPT session")
		}
	}
}

func TestChatGPTTextOnly(t *testing.T) {
	for _, tc := range []struct {
		path, body string
		parts      []string
	}{
		{"/responses", simpleChatGPT, []string{`"object":"response"`, `"text":"你好世界"`, `"status":"completed"`}},
		{"/responses", `{"model":"public","stream":true,"store":false,"instructions":"you may use no tools","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"test prompt"}]}]}`, []string{"event: response.created", "event: response.output_text.delta", "event: response.output_text.done", "event: response.completed"}},
		{"/chat/completions", `{"model":"public","messages":[{"role":"system","content":"test system"},{"role":"assistant","content":"test assistant"},{"role":"user","content":"test prompt"}]}`, []string{`"object":"chat.completion"`, `"content":"你好世界"`, `"finish_reason":"stop"`}},
		{"/chat/completions", `{"model":"public","stream":true,"n":1,"messages":[{"role":"user","content":[{"type":"text","text":"test prompt"}]}]}`, []string{`"object":"chat.completion.chunk"`, `"content":"你好"`, `"content":"世界"`, "data: [DONE]"}},
	} {
		s := textFixture()
		rec, u := fakeChatGPT(t, s, tc.path, tc.body)
		if rec.Code != 200 || u.Status != 200 || u.Estimated || u.Input != 91 || u.Output != 6 {
			t.Fatalf("invalid result %d %d %d", u.Status, u.Input, u.Output)
		}
		out := rec.Body.String()
		for _, part := range append(tc.parts, `"model":"public"`, `"total_tokens":97`) {
			if !strings.Contains(out, part) {
				t.Errorf("missing %s", part)
			}
		}
		if strings.Join(s.calls, ",") != "account/read,thread/start,turn/start" {
			t.Fatalf("unexpected calls %v", s.calls)
		}
		thread, turn := s.params[1], s.params[2]
		if thread["model"] != "model-private" || thread["ephemeral"] != true || thread["sandbox"] != "read-only" || thread["approvalPolicy"] != "never" || len(thread["dynamicTools"].([]any)) != 0 || len(thread["environments"].([]any)) != 0 {
			t.Fatal("unsafe thread")
		}
		config := thread["config"].(gin.H)
		for _, feature := range []string{"shell_tool", "multi_agent", "apps", "plugins", "unified_exec"} {
			if config["features"].(gin.H)[feature] != false {
				t.Fatalf("enabled %s", feature)
			}
		}
		policy := turn["sandboxPolicy"].(gin.H)
		input := turn["input"].([]gin.H)
		if turn["threadId"] != "a" || len(turn["environments"].([]any)) != 0 || policy["networkAccess"] != false || policy["type"] != "readOnly" || turn["approvalPolicy"] != "never" || len(input) != 1 || input[0]["type"] != "text" || !strings.Contains(input[0]["text"].(string), "test prompt") {
			t.Fatal("unsafe turn")
		}
		if strings.Contains(thread["developerInstructions"].(string), "test system") {
			t.Fatal("user input elevated to developer instructions")
		}
	}
}

func TestChatGPTRejectsUnsupportedRequests(t *testing.T) {
	for _, body := range []string{
		`{"model":"m","input":"x","tools":[{"type":"web_search"}]}`,
		`{"model":"m","input":"x","previous_response_id":"prior"}`,
		`{"model":"m","input":"x","config":{"features.shell_tool":true}}`,
		`{"model":"m","input":"x","threadId":"remote"}`,
		`{"model":"m","input":"x","store":true}`,
		`{"model":"m","input":[{"role":"user","content":[{"type":"image","url":"file:///x"}]}]}`,
		`{"model":"m","input":[{"role":"tool","content":"ok"}]}`,
		`{"model":"m","input":[{"role":"user","content":"ok","tool_calls":[]}]}`,
		`{"model":"m","input":[{"type":"function_call_output","content":"data"}]}`,
	} {
		s := textFixture()
		rec, u := fakeChatGPT(t, s, "/responses", body)
		if rec.Code != 400 || u.Status != 400 || len(s.calls) != 0 {
			t.Errorf("accepted unsupported input %s", body)
		}
	}
	for _, edit := range []func(*http.Request){
		func(r *http.Request) { r.RemoteAddr = "192.0.2.6:40000" },
		func(r *http.Request) { r.Host = "other.invalid:27831" },
		func(r *http.Request) { r.Header.Set("X-Forwarded-For", "127.0.0.1") },
		func(r *http.Request) { r.Header.Set("Origin", "http://other.invalid:27831") },
	} {
		s := textFixture()
		rec, _ := fakeChatGPT(t, s, "/responses", simpleChatGPT, edit)
		if rec.Code != 403 || len(s.calls) != 0 {
			t.Fatal("failed to block nonlocal request")
		}
	}
}

func TestChatGPTFailClosed(t *testing.T) {
	for old, replacement := range map[string]string{`"readOnly"`: `"workspaceWrite"`, `"never"`: `"on-request"`, `"networkAccess":false`: `"networkAccess":true`, `"ephemeral":true`: `"ephemeral":false`, `"environments":[]`: `"environments":[{}]`} {
		s := textFixture()
		s.reply["thread/start"] = strings.Replace(s.reply["thread/start"], old, replacement, 1)
		rec, _ := fakeChatGPT(t, s, "/responses", simpleChatGPT)
		if rec.Code != 502 || len(s.calls) != 2 {
			t.Errorf("accepted unsafe %s", replacement)
		}
	}
	for _, ev := range []rpcEvent{
		textRPC("item/started", `{"threadId":"a","turnId":"b","item":{"type":"commandExecution"}}`),
		textRPC("item/completed", `{"threadId":"a","turnId":"b","item":{"type":"fileChange"}}`),
		textRPC("item/mcpToolCall/progress", `{}`),
		textRPC("item/commandExecution/requestApproval", `{}`),
		textRPC("item/started", `{"threadId":"another","turnId":"b","item":{"type":"agentMessage"}}`),
		textRPC("turn/completed", `{"threadId":"a","turn":{"id":"b","status":"failed","error":{"message":"internal-marker"}}}`),
	} {
		s := textFixture()
		s.events = append([]rpcEvent{ev}, s.events...)
		rec, u := fakeChatGPT(t, s, "/responses", simpleChatGPT)
		if rec.Code != 502 || u.Status != 502 || u.Input != 0 || u.Output != 0 {
			t.Fatalf("failed to stop on %s", ev.Method)
		}
	}
}

func TestChatGPTTruncationAndFallback(t *testing.T) {
	s := textFixture()
	rec, u := fakeChatGPT(t, s, "/responses", `{"model":"m","input":"x","max_output_tokens":5,"stream":true}`)
	if u.Status != 200 || !u.Estimated || !utf8.Valid(rec.Body.Bytes()) || !strings.Contains(rec.Body.String(), "event: response.incomplete") || !strings.Contains(rec.Body.String(), `"delta":"你"`) || strings.Contains(rec.Body.String(), "好") {
		t.Fatal("invalid UTF-8 truncation")
	}
	s = textFixture()
	s.events = []rpcEvent{textRPC("turn/completed", `{"threadId":"a","turn":{"id":"b","status":"completed","items":[{"type":"agentMessage","text":"ok"}]}}`)}
	rec, u = fakeChatGPT(t, s, "/responses", simpleChatGPT)
	if !strings.Contains(rec.Body.String(), `"text":"ok"`) || !u.Estimated || !u.Uncertain || u.Output != 0 || u.Input != 0 || !strings.Contains(rec.Body.String(), `"usage":null`) {
		t.Error("missing final-only content")
	}
	s = textFixture()
	s.events = s.events[:len(s.events)-4] // break after the first answer delta
	rec, u = fakeChatGPT(t, s, "/chat/completions", `{"model":"m","messages":[{"role":"user","content":"hi"}],"stream":true}`)
	if u.Status != 502 || !u.Estimated || !strings.Contains(rec.Body.String(), `"error"`) || strings.Contains(rec.Body.String(), "[DONE]") {
		t.Error("stream failure incorrectly signalled success")
	}
}
