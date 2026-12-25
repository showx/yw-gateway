package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func isolatedFixture() *textSessionFixture {
	s := textFixture()
	s.reply["thread/start"] = `{"isolatedDynamicTools":true,` + s.reply["thread/start"][1:]
	s.reply["thread/inject_items"] = `{}`
	return s
}

func callEvents(alias, args string) []rpcEvent {
	return []rpcEvent{
		textRPC("item/started", `{"threadId":"a","turnId":"b","item":{"type":"dynamicToolCall","status":"inProgress","id":"privateID","tool":"`+alias+`","arguments":`+args+`}}`),
		textRPC("item/tool/call", `{"threadId":"a","turnId":"b","callId":"privateID","tool":"`+alias+`","arguments":`+args+`}`),
	}
}

const desktopHistory = `{"type":"additional_tools","role":"developer","tools":[{"type":"namespace","name":"functions","tools":[{"type":"custom","name":"exec","description":"run code","format":{"type":"grammar","definition":"raw source"}}]}]},
{"role":"developer","content":"client context"},
{"role":"user","content":"check computer configuration"},
{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"previous answer","annotations":[]}]},
{"role":"developer","content":"model switched"},
{"role":"user","content":"please run the check"}`

func TestChatGPTDesktopToolRoundTrip(t *testing.T) {
	s := isolatedFixture()
	s.events = callEvents("yw_client_0_exec", `{"input":"text(\"HELLO\")"}`)
	const head = `{"model":"public","tool_choice":"auto","reasoning":{"effort":"ultra"},"input":[` + desktopHistory
	rec, u := fakeChatGPTAccess(t, s, true, "/responses", head+`]}`)
	if rec.Code != 200 || u.Status != 200 || !u.Estimated || !u.Uncertain || u.Input != 0 || u.Output != 0 || !s.closed {
		t.Fatalf("bad result %d %#v", rec.Code, u)
	}
	var response struct{ Output []json.RawMessage }
	if json.Unmarshal(rec.Body.Bytes(), &response) != nil || len(response.Output) != 1 {
		t.Fatal(rec.Body)
	}
	var call map[string]any
	if json.Unmarshal(response.Output[0], &call) != nil || call["namespace"] != "functions" || call["name"] != "exec" || call["type"] != "custom_tool_call" || call["input"] != `text("HELLO")` || call["call_id"] != "call_traceid" {
		t.Fatal(call)
	}
	if strings.Contains(rec.Body.String(), "privateID") || strings.Contains(rec.Body.String(), "yw_client_") {
		t.Fatal("leaked private identifiers")
	}
	if strings.Join(s.calls, ",") != "account/read,thread/start,thread/inject_items,turn/start" {
		t.Fatal(s.calls)
	}
	th := s.params[1]
	if th["isolatedDynamicTools"] != true || th["approvalPolicy"] != "never" || th["sandbox"] != "read-only" || len(th["environments"].([]any)) != 0 || len(th["dynamicTools"].([]gin.H)) != 1 || th["config"].(gin.H)["features"].(gin.H)["shell_tool"] != false || strings.Contains(th["developerInstructions"].(string), "client context") {
		t.Fatal("unsafe thread")
	}
	if s.params[3]["effort"] != "ultra" || len(s.params[3]["input"].([]gin.H)) != 0 {
		t.Fatal("unexpected continuation input")
	}
	again := isolatedFixture()
	body := head + `,` + string(response.Output[0]) + `,{"type":"custom_tool_call_output","call_id":"call_traceid","output":[{"type":"input_text","text":"HELLO"},{"type":"input_image","image_url":"data:image/png;base64,iVBORw0KGgo="}]}]}`
	rec, u = fakeChatGPTAccess(t, again, true, "/responses", body)
	if u.Status != 200 || !strings.Contains(rec.Body.String(), "你好世界") {
		t.Fatal(rec.Body)
	}
	items := again.params[2]["items"].([]gin.H)
	if len(items) != 7 || items[0]["role"] != "user" || items[2]["role"] != "assistant" ||
		items[5]["type"] != "function_call" || items[5]["name"] != "yw_client_0_exec" || items[5]["arguments"] != `{"input":"text(\"HELLO\")"}` ||
		items[6]["type"] != "function_call_output" || items[6]["call_id"] != items[5]["call_id"] || len(items[6]["output"].([]gin.H)) != 2 {
		t.Fatal(items)
	}
}

const clientFunction = `{"model":"public","input":"go","tools":[{"type":"function","name":"exec_command","parameters":{"type":"object"}},{"type":"web_search"}]`

func TestClientToolIsolation(t *testing.T) {
	const alias = "yw_client_0_exec_command"
	const args = `{"cmd":"echo HELLO"}`
	for _, tc := range []struct {
		name, from, to, options string
		index                   int
	}{
		{"wrong alias", alias, "shell", "", 0},
		{"wrong thread", `"threadId":"a"`, `"threadId":"c"`, "", 1},
		{"wrong turn", `"turnId":"b"`, `"turnId":"c"`, "", 1},
		{"wrong id", "privateID", "other", "", 1},
		{"unexpected namespace", `"tool":`, `"namespace":"local","tool":`, "", 1},
		{"invalid arguments", args, `"not an object"`, "", 1},
		{"oversize", "", "", `,"max_output_tokens":3`, 1},
		{"disabled", "", "", `,"tool_choice":"none"`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := isolatedFixture()
			s.events = callEvents(alias, args)
			e := &s.events[tc.index]
			e.Params = []byte(strings.Replace(string(e.Params), tc.from, tc.to, 1))
			rec, u := fakeChatGPT(t, s, "/responses", clientFunction+tc.options+"}")
			if u.Status != 502 || rec.Code != 502 || strings.Contains(rec.Body.String(), "HELLO") || strings.Contains(rec.Body.String(), "function_call") {
				t.Fatal(rec.Body)
			}
		})
	}
	s := textFixture()
	rec, u := fakeChatGPT(t, s, "/responses", clientFunction+"}")
	if u.Status != 502 || len(s.calls) != 2 || !strings.Contains(rec.Body.String(), "隔离") {
		t.Fatal("legacy CLI admitted")
	}
	s = isolatedFixture()
	s.events = callEvents(alias, args)[1:]
	if _, u := fakeChatGPT(t, s, "/responses", clientFunction+"}"); u.Status != 502 {
		t.Fatal("unannounced call")
	}
}

func TestInvalidClientToolHistory(t *testing.T) {
	const call = `{"type":"function_call","call_id":"a","name":"run","arguments":"{}"}`
	const out = `{"type":"function_call_output","call_id":"a","output":"ok"}`
	for _, raw := range []string{
		call, out, call + "," + call + "," + out, call + "," + out + "," + out, call + "," + out + "," + call + "," + out,
		call + `,{"type":"function_call_output","call_id":"other","output":"ok"}`,
		call + `,{"type":"custom_tool_call_output","call_id":"a","output":"ok"}`,
		call + `,{"type":"function_call_output","call_id":"a","output":[{"type":"input_image","image_url":"file:///private"}]}`,
		`{"role":"user","content":[{"type":"input_image","image_url":"http://localhost/image"}]}`,
		`{"type":"additional_tools","role":"developer","tools":[{"type":"function","name":"a/b"}]}`,
	} {
		s := isolatedFixture()
		rec, u := fakeChatGPT(t, s, "/responses", `{"model":"public","input":[{"role":"user","content":"hi"},`+raw+`]}`)
		if u.Status != 400 || rec.Code != 400 || len(s.calls) != 0 {
			t.Errorf("invalid history sent to CLI %s", raw)
		}
	}
}

func TestChatGPTClientHistoryReplay(t *testing.T) {
	for _, limit := range []string{"", `,"max_output_tokens":5`} {
		rec, _ := fakeChatGPT(t, textFixture(), "/responses", `{"model":"public","input":"hi"`+limit+"}")
		var first struct{ Output []json.RawMessage }
		if json.Unmarshal(rec.Body.Bytes(), &first) != nil || len(first.Output) != 1 {
			t.Fatal(rec.Body)
		}
		body := `{"model":"public","service_tier":"priority","input":[{"role":"user","content":"hi"},` + string(first.Output[0]) + `,{"role":"user","content":"continue"}]}`
		s := textFixture()
		rec, u := fakeChatGPT(t, s, "/responses", body)
		if u.Status != 200 || s.params[1]["serviceTier"] != nil || s.params[2]["serviceTier"] != nil {
			t.Fatal(rec.Body)
		}
	}
}

func TestClientToolSearchAndDiscovery(t *testing.T) {
	const base = `{"model":"public","tool_choice":"auto","tools":[{"type":"tool_search","execution":"client"}],"input":[{"role":"user","content":"find a tool"}`
	s := isolatedFixture()
	s.events = callEvents("yw_client_0_tool_search", `{"query":"read"}`)
	rec, u := fakeChatGPT(t, s, "/responses", base+"]}")
	var first struct{ Output []json.RawMessage }
	if u.Status != 200 || json.Unmarshal(rec.Body.Bytes(), &first) != nil || len(first.Output) != 1 {
		t.Fatal(rec.Body)
	}
	again := isolatedFixture()
	again.events = callEvents("yw_client_1_read", `{"path":"test"}`)
	rec, u = fakeChatGPT(t, again, "/responses", base+","+string(first.Output[0])+`,
		{"type":"tool_search_output","call_id":"call_traceid","execution":"client","status":"completed",
		"tools":[{"type":"namespace","name":"client","tools":[{"type":"function","name":"read"}]}]}]}`)
	if u.Status != 200 || !strings.Contains(rec.Body.String(), `"namespace":"client"`) || !strings.Contains(rec.Body.String(), `"name":"read"`) {
		t.Fatal(rec.Body)
	}
}

type rpcBuffer struct{ bytes.Buffer }

func (*rpcBuffer) Close() error { return nil }

func TestClientToolRPCGate(t *testing.T) {
	for _, test := range []struct {
		enabled bool
		method  string
		allowed bool
	}{
		{true, "item/tool/call", true},
		{false, "item/tool/call", false},
		{true, "item/commandExecution/requestApproval", false},
		{true, "item/fileChange/requestApproval", false},
		{true, "item/permissions/requestApproval", false},
	} {
		input := new(rpcBuffer)
		p := codexRPC{clientTools: test.enabled, input: input, scan: bufio.NewScanner(strings.NewReader(`{"id":1,"method":"` + test.method + `","params":{}}`))}
		ev, err := p.Next()
		if (err == nil) != test.allowed || (test.allowed && (input.Len() != 0 || ev.Method != test.method)) ||
			(!test.allowed && !strings.Contains(input.String(), "Unsupported operation")) {
			t.Fatalf("invalid RPC handling: %+v", test)
		}
	}
}
