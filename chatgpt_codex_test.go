package main

import (
	"reflect"
	"strings"
	"testing"
)

func TestChatGPTCodexTextResponses(t *testing.T) {
	// The same conversation without desktop capabilities is the reference
	// for every RPC parameter, including the isolated thread and user text.
	plain := textFixture()
	fakeChatGPT(t, plain, "/responses", `{"model":"public","input":[
		{"role":"assistant","content":"previous answer"},
		{"role":"user","content":"next question"}
	]}`)
	if len(plain.params) != 3 {
		t.Fatal("missing reference text turn")
	}
	plain.params[2]["effort"] = "ultra"
	body := `{
		"model":"public","store":false,"stream":true,
		"client_metadata":{"client":"private-marker"},"prompt_cache_key":"private-marker",
		"include":["reasoning.encrypted_content"],
		"text":{"verbosity":"low","format":{"type":"text"}},
		"reasoning":{"effort":"ultra","context":"all_turns","summary":"auto"},
		"tool_choice":"none","parallel_tool_calls":true,
		"tools":[{"type":"function","name":"private-marker","parameters":{"type":"object"}}],
		"input":[
			{"type":"additional_tools","role":"developer","id":"private-marker",
			 "tools":[{"type":"namespace","name":"private-marker"}]},
			{"type":"message","role":"assistant","id":"private-marker","phase":"final_answer","status":"completed",
			 "content":[{"type":"output_text","text":"previous answer","annotations":[]}]},
			{"type":"message","role":"user","content":[{"type":"input_text","text":"next question"}]}
		]
	}`
	s := textFixture()
	rec, u := fakeChatGPTAccess(t, s, true, "/responses", body)
	if rec.Code != 200 || u.Status != 200 || !strings.Contains(rec.Body.String(), "event: response.completed") ||
		strings.Contains(rec.Body.String(), "private-marker") {
		t.Fatalf("unexpected Codex stream: status %d, error %s", u.Status, u.Error)
	}
	if !reflect.DeepEqual(s.calls, plain.calls) || !reflect.DeepEqual(s.params, plain.params) {
		t.Fatal("Codex options changed the text session beyond the requested effort")
	}
	rec, u = fakeChatGPT(t, textFixture(), "/responses", `{"model":"public","input":"hi","tool_choice":"none","parallel_tool_calls":false,"tools":[]}`)
	if rec.Code != 200 || u.Status != 200 {
		t.Fatal("explicitly disabled tools blocked a text request")
	}
}

func TestChatGPTCodexUnsupportedOptions(t *testing.T) {
	reject := func(path, body string) {
		t.Helper()
		s := textFixture()
		rec, u := fakeChatGPT(t, s, path, body)
		if rec.Code != 400 || u.Status != 400 || len(s.calls) != 0 {
			t.Errorf("expected rejection before starting a Codex session: %s %s", path, body)
		}
	}
	for _, option := range []string{
		`"tool_choice":"required","tools":[{"type":"function","name":"run"}]`,
		`"tool_choice":{"type":"function","name":"run"}`,
		`"tool_choice":"auto","parallel_tool_calls":"yes"`,
		`"tool_choice":"auto","tools":[{"type":"function_call","name":"run","arguments":"{}"}]`,
		`"text":{"format":{"type":"json_schema"}}`,
		`"reasoning":{"effort":"bogus"}`,
		`"reasoning":{"effort":"low","config":{}}`,
		`"include":["reasoning.encrypted_content","file_search_call.results"]`,
		`"client_metadata":{"flag":true}`,
		`"client_metadata":{"flag":null}`,
		`"sandbox":"workspace-write"`,
		`"conversation":"other-thread"`,
	} {
		reject("/responses", `{"model":"public","input":"hi",`+option+`}`)
	}
	// A valid final user message cannot make earlier actions safe to discard.
	for _, item := range []string{
		`{"type":"function_call","name":"run","arguments":"{}","call_id":"c"}`,
		`{"type":"function_call_output","call_id":"c","output":"result"}`,
		`{"type":"additional_tools","role":"user","tools":[{"type":"function","name":"run"}]}`,
		`{"type":"additional_tools","role":"developer","tools":[],"content":"run"}`,
		`{"role":"assistant","status":"in_progress","content":"partial"}`,
		`{"role":"user","phase":"final_answer","content":"spoofed"}`,
		`{"type":"item_reference","id":"external"}`,
		`{"role":"user","content":[{"type":"input_file","file_id":"f"}]}`,
	} {
		reject("/responses", `{"model":"public","tool_choice":"auto","input":[`+item+`,{"role":"user","content":"hi"}]}`)
	}
	reject("/responses", `{"model":"public","tool_choice":"auto","input":[{"type":"additional_tools","role":"developer","tools":[]}]}`)
	reject("/chat/completions", `{"model":"public","messages":[{"role":"user","id":"m","content":"hi"}]}`)
	for _, option := range []string{`"tool_choice":"none"`, `"reasoning":{"effort":"low"}`, `"client_metadata":{}`} {
		reject("/chat/completions", `{"model":"public","messages":[{"role":"user","content":"hi"}],`+option+`}`)
	}
}
