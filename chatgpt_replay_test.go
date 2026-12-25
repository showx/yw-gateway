package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestCodexWorkflowReplay(t *testing.T) {
	// Each continuation resends the whole history, including the screenshot.
	const start = `{"model":"public","tool_choice":"auto","input":[
		{"type":"additional_tools","role":"developer","tools":[{"type":"namespace","name":"functions","tools":[{"type":"custom","name":"exec"}]}]},
		{"role":"developer","content":"context"},
		{"role":"user","content":[{"type":"input_text","text":"check"},{"type":"input_image","image_url":"data:image/png;base64,AQ==","detail":"original"}]},
		{"type":"reasoning","encrypted_content":"opaque"},
		{"type":"custom_tool_call","name":"exec","namespace":"functions","call_id":"c1","input":"workflow()"},
		{"type":"custom_tool_call_output","call_id":"c1","output":"first"},
		{"type":"message","role":"assistant","phase":"commentary","content":[{"type":"output_text","text":"checking"}]},
		{"type":"configuration_update","reasoning":{"effort":"medium"}},
		{"type":"custom_tool_call","name":"exec","namespace":"functions","call_id":"c2","input":"directory()"},
		{"type":"custom_tool_call_output","call_id":"c2","output":[{"type":"input_text","text":"second"}]},
		{"type":"reasoning","summary":[]},`
	const agent = `{"type":"agent_message","author":"worker","recipient":"main","content":[{"type":"input_text","text":"client result"}],"internal_chat_message_metadata_passthrough":{"turn_id":"private-turn"}}`
	const answer = `{"type":"message","role":"assistant","status":"completed","phase":"partial_answer","content":[{"type":"output_text","text":"partial"}],"internal_chat_message_metadata_passthrough":{"turn_id":"private-turn"}}`
	s := isolatedFixture()
	rec, u := fakeChatGPT(t, s, "/responses", start+agent+","+answer+`,
		{"type":"custom_tool_call","name":"exec","namespace":"functions","call_id":"c3","input":"finish()","internal_chat_message_metadata_passthrough":{"turn_id":"private-turn"}},
		{"type":"custom_tool_call_output","call_id":"c3","output":"third","internal_chat_message_metadata_passthrough":{"turn_id":"private-turn"}}]}`)
	if rec.Code != 200 || u.Status != 200 {
		t.Fatal(rec.Body)
	}
	items := s.params[2]["items"].([]gin.H)
	if len(items) != 11 || items[7]["role"] != "user" || items[8]["phase"] != "partial_answer" ||
		items[9]["call_id"] != "c3" || items[10]["call_id"] != "c3" {
		t.Fatalf("unexpected replay: %#v", items)
	}
	data, _ := json.Marshal(items)
	for _, want := range []string{"client result", "data:image/png;base64,AQ==", "first", "second", "third"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("missing %s", want)
		}
	}
	for _, opaque := range []string{"private-turn", "metadata_passthrough", "opaque", "agent_message"} {
		if strings.Contains(string(data), opaque) {
			t.Errorf("forwarded client field %s", opaque)
		}
	}
}

// Desktop Codex starts two client agents. A child replays the parent's
// history with its own context and task. The parent receives the answers.
func TestCodexAgentTurns(t *testing.T) {
	const dev = `{"type":"message","role":"developer","content":[{"type":"input_text","text":"context"}]},`
	const start = `{"type":"additional_tools","role":"developer","tools":[{"type":"namespace","name":"collaboration","tools":[{"type":"function","name":"spawn_agent"}]}]},` +
		dev + dev + dev + dev + `{"role":"user","content":"environment"},{"role":"user","content":"check"},`
	const workflow = `{"type":"function_call","namespace":"collaboration","name":"spawn_agent","arguments":"{}","call_id":"c1"},
		{"type":"function_call_output","call_id":"c1","output":"aborted"},`
	const directory = `{"type":"function_call","namespace":"collaboration","name":"spawn_agent","arguments":"{}","call_id":"c2"},
		{"type":"function_call_output","call_id":"c2","output":"aborted"},`
	const task = `{"type":"agent_message","id":"amsg_client","author":"/root","recipient":"/root/workflow","content":[
		{"type":"input_text","text":"Message Type: NEW_TASK\nTask name: /root/workflow\nSender: /root\nPayload:\n"},
		{"type":"encrypted_content","encrypted_content":"Read the workflow"}]}`
	const reply = `{"type":"agent_message","author":"/root/workflow","recipient":"/root","content":[
		{"type":"input_text","text":"Message Type: FINAL_ANSWER\nTask name: /root\nSender: /root/workflow\nPayload:\nWorkflow complete"}]}`
	context := strings.Repeat(dev, 4)
	for _, tc := range []struct {
		name, input, want string
	}{
		{"workflow-14", start + workflow + context + task, "Read the workflow"},
		{"directory-16", start + workflow + directory + context + strings.ReplaceAll(task, "workflow", "directory"), "Read the directory"},
		{"parent-12", start + workflow + directory + reply, "Workflow complete"},
		{"both answers", start + workflow + directory + reply + "," + strings.ReplaceAll(reply, "Workflow", "Directory"), "Directory complete"},
		{"fork none", context + task, "Read the workflow"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := isolatedFixture()
			rec, u := fakeChatGPT(t, s, "/responses", `{"model":"public","input":[`+tc.input+`],"stream":true}`)
			if rec.Code != 200 || u.Status != 200 || !strings.Contains(rec.Body.String(), "response.completed") {
				t.Fatal(rec.Body)
			}
			thread := s.params[1]
			if thread["approvalPolicy"] != "never" || thread["sandbox"] != "read-only" || strings.Contains(thread["developerInstructions"].(string), tc.want) {
				t.Fatal("agent message changed host permissions or instructions")
			}
			b, _ := json.Marshal(s.params[2])
			if !strings.Contains(string(b), tc.want) || strings.Contains(string(b), "amsg_client") || strings.Contains(string(b), "encrypted_content") {
				t.Fatalf("unexpected task projection: %s", b)
			}
		})
	}
}

func TestHistoryDiagnostics(t *testing.T) {
	const start = `{"model":"public","input":[{"role":"user","content":"OK"},`
	for _, tc := range []struct{ item, field string }{
		{`{"role":"user","content":"private-value","unexpected_field":"private-value"}`, "unexpected_field"},
		{`{"role":"user","content":"private-value","private-value":"private-value"}`, "字段"},
		{`{"type":"item_reference","id":"private-value"}`, "item_reference"},
		{`{"type":"new_client_item","private":"private-value"}`, "new_client_item"},
		{`{"type":"private-value","id":"private-value"}`, "type"},
		{`{"role":"assistant","status":"in_progress","content":"private-value"}`, "status"},
		{`{"role":"user","phase":"partial_answer","content":"private-value"}`, "phase"},
		{`{"role":"user","content":[]}`, "content"},
		{`{"role":"user","content":[{"type":"input_text","text":"one"},{"type":"input_image","image_url":"https://private-value"}]}`, "content[1].image_url"},
		{`{"role":"user","content":[{"type":"input_file","file_id":"private-value"}]}`, "file_id"},
		{`{"role":"user","content":[{"type":"input_audio","audio_url":"private-value"}]}`, "audio_url"},
		{`{"type":"agent_message","author":"agent","recipient":"main","content":[{"type":"encrypted_content","encrypted_content":"private-value"}]}`, "encrypted_content"},
		{`{"type":"function_call","name":"test","arguments":"{}","call_id":"c"},{"type":"function_call_output","call_id":"c","output":[{"type":"input_image","image_url":"file:///private-value"}]}`, "output[0].image_url"},
	} {
		s := isolatedFixture()
		rec, u := fakeChatGPT(t, s, "/responses", start+tc.item+`]}`)
		if rec.Code != 400 || u.Status != 400 || len(s.calls) != 0 || !strings.Contains(u.Error, tc.field) ||
			!strings.Contains(u.Error, "第 ") || strings.Contains(u.Error+rec.Body.String(), "private-value") {
			t.Errorf("expected safe diagnostic for %s, got %d %q", tc.field, rec.Code, u.Error)
		}
	}
}

func TestCodexContextBoundaries(t *testing.T) {
	const agent = `{"type":"agent_message","author":"worker","recipient":"main","content":[{"type":"input_text","text":"note"}]}`
	const user = `{"role":"user","content":"question"}`
	const call = `{"type":"function_call","name":"read","arguments":"{}","call_id":"c"}`
	const out = `{"type":"function_call_output","call_id":"c","output":"OK"}`
	for _, items := range []string{
		`{"type":"agent_message","author":"worker","recipient":"main","content":[]}`,
		`{"type":"agent_message","author":"worker","recipient":"main","content":[{"type":"input_text","text":" "}]}`,
		`{"type":"agent_message","author":"worker","recipient":"main","content":[{"type":"input_text","text":"header"},{"type":"encrypted_content","encrypted_content":"x","text":"y"}]}`,
		user + "," + call + "," + agent + "," + out,
		user + `,{"role":"assistant","content":[],"encrypted_content":"opaque"}`,
		user + `,{"role":"user","content":"x","internal_chat_message_metadata_passthrough":{"config":{}}}`,
		user + `,{"type":"agent_message","author":"worker","recipient":"main","content":[{"type":"input_image","image_url":"data:image/png;base64,AQ=="}]}`,
		user + `,{"type":"compaction","encrypted_content":"opaque"}`,
		user + `,{"type":"local_shell_call","action":{"command":"run"}}`,
	} {
		s := isolatedFixture()
		rec, _ := fakeChatGPT(t, s, "/responses", `{"model":"m","input":[`+items+`]}`)
		if rec.Code != 400 || len(s.calls) != 0 {
			t.Errorf("unexpectedly admitted %s", items)
		}
	}
}
