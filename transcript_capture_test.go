package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTranscriptCaptureInput(t *testing.T) {
	for _, tc := range []struct {
		path, fields string
		want         []transcriptMessage
	}{
		{"/responses", `{"input":"你好","instructions":"answer","metadata":{"secret":"omit"}}`,
			[]transcriptMessage{{"system", "answer"}, {"user", "你好"}}},
		{"/responses", `{"input":[
			{"type":"additional_tools","role":"developer","tools":[{"description":"private"}]},
			{"role":"developer","content":"context"},
			{"role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,xxx"},{"type":"input_text","text":"question"}]},
			{"type":"reasoning","content":[{"type":"text","text":"secret"}],"encrypted_content":"private"},
			{"type":"message","role":"assistant","content":[{"type":"output_text","text":"check"}]},
			{"type":"custom_tool_call","namespace":"functions","name":"exec","input":"command"},
			{"type":"custom_tool_call_output","output":[{"type":"input_text","text":"result"},{"type":"input_image","image_url":"hidden"}]},
			{"type":"function_call","name":"open","arguments":"{}"},
			{"type":"function_call_output","output":"ok"}]}`,
			[]transcriptMessage{{"developer", "context"}, {"user", "question"}, {"assistant", "check"}, {"tool_call", "functions.exec\ncommand"}, {"tool", "result"}, {"tool_call", "open\n{}"}, {"tool", "ok"}}},
		{"/chat/completions", `{"messages":[
			{"role":"system","content":"rules"},
			{"role":"user","content":[{"type":"text","text":"start"},{"type":"image_url","image_url":{"url":"private"}}]},
			{"role":"assistant","content":null,"reasoning_content":"hidden","tool_calls":[{"type":"function","function":{"name":"read","arguments":"1"}}]},
			{"role":"tool","tool_call_id":"private","content":"done"},
			{"role":"user","content":"next"}]}`,
			[]transcriptMessage{{"system", "rules"}, {"user", "start"}, {"tool_call", "read\n1"}, {"tool", "done"}, {"user", "next"}}},
		{"/messages", `{"system":[{"type":"text","text":"context"}],"messages":[
			{"role":"assistant","content":[{"type":"thinking","text":"private"},{"type":"tool_use","name":"list","input":{"n":2}}]},
			{"role":"user","content":[{"type":"tool_result","content":[{"type":"text","text":"result"},{"type":"image","source":{"data":"private"}}]},{"type":"text","text":"next"}]}]}`,
			[]transcriptMessage{{"system", "context"}, {"tool_call", "list\n{\"n\":2}"}, {"tool", "result"}, {"user", "next"}}},
		{"/embeddings", `{"input":"embedding"}`, nil},
	} {
		r := relayRequest{path: tc.path}
		if err := json.Unmarshal([]byte(tc.fields), &r.fields); err != nil {
			t.Fatal(err)
		}
		var tr callTranscript
		tr.captureInput(&r)
		tr.finalize()
		if !slices.Equal(tr.Input, tc.want) || tr.InputTruncated || tr.Output == nil {
			t.Errorf("%s got %#v", tc.path, tr.Input)
		}
	}
}

func TestTranscriptCaptureOutput(t *testing.T) {
	for _, tc := range []struct {
		path   string
		stream bool
		data   []string
		want   []transcriptMessage
	}{
		{"/chat/completions", false, []string{`{"choices":[{"message":{"content":"hi","reasoning_content":"hidden","tool_calls":[{"function":{"name":"do","arguments":"{}"}}]}},{"message":{"refusal":"no"}}]}`},
			[]transcriptMessage{{"assistant", "hi"}, {"tool_call", "do\n{}"}, {"assistant", "no"}}},
		{"/chat/completions", true, []string{
			`{"choices":[{"index":0,"delta":{"role":"assistant","content":"你"}},{"index":1,"delta":{"content":"hello"}}]}`,
			`{"choices":[{"index":0,"delta":{"content":"好","reasoning":"hidden"}}]}`,
			`{"choices":[{"index":1,"delta":{"tool_calls":[{"index":0,"function":{"name":"first","arguments":"{"}},{"index":1,"function":{"name":"second","arguments":"2"}}]}}]}`,
			`{"choices":[{"index":1,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"}"}}]}}]}`,
			`{"choices":[],"usage":{"prompt_tokens":3}}`},
			[]transcriptMessage{{"assistant", "你好"}, {"assistant", "hello"}, {"tool_call", "first\n{}"}, {"tool_call", "second\n2"}}},
		{"/responses", false, []string{`{"output":[{"type":"reasoning","summary":"private"},{"type":"message","content":[{"type":"output_text","text":"reply"}]},{"type":"custom_tool_call","name":"exec","input":"abc"}]}`},
			[]transcriptMessage{{"assistant", "reply"}, {"tool_call", "exec\nabc"}}},
		{"/responses", true, []string{
			`{"type":"response.reasoning_text.delta","delta":"hidden"}`,
			`{"type":"response.output_text.delta","delta":"he"}`,
			`{"type":"response.output_text.delta","delta":"llo"}`,
			`{"type":"response.output_text.done","text":"hello"}`,
			`{"type":"response.output_item.done","item":{"type":"message","content":[{"type":"output_text","text":"hello"}]}}`,
			`{"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","name":"run","arguments":""}}`,
			`{"type":"response.function_call_arguments.delta","output_index":1,"delta":"{}"}`,
			`{"type":"response.completed","response":{"output":[{"type":"message","content":[{"type":"output_text","text":"hello"}]},{"type":"function_call","name":"run","arguments":"{}"}]}}`},
			[]transcriptMessage{{"assistant", "hello"}, {"tool_call", "run\n{}"}}},
		{"/responses", true, []string{
			`{"type":"response.output_text.delta","delta":"partial"}`,
			`{"type":"response.output_item.added","output_index":1,"item":{"type":"custom_tool_call","name":"function","input":""}}`,
			`{"type":"response.custom_tool_call_input.delta","output_index":1,"delta":"args"}`,
			`{"type":"response.failed","error":{"message":"secret"}}`},
			[]transcriptMessage{{"assistant", "partial"}, {"tool_call", "function\nargs"}}},
		{"/messages", false, []string{`{"content":[{"type":"text","text":"hi"},{"type":"thinking","thinking":"hidden"},{"type":"tool_use","name":"print","input":{}}]}`},
			[]transcriptMessage{{"assistant", "hi"}, {"tool_call", "print\n{}"}}},
		{"/messages", true, []string{
			`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"private"}}`,
			`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":"Hi"}}`,
			`{"index":1,"delta":{"type":"text_delta","text":"!"}}`,
			`{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","name":"print","input":{}}}`,
			`{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{"}}`,
			`{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"}"}}`},
			[]transcriptMessage{{"assistant", "Hi!"}, {"tool_call", "print\n{}"}}},
	} {
		var tr callTranscript
		for _, e := range tc.data {
			tr.captureResponse(tc.path, "content_block_delta", []byte(e), tc.stream)
		}
		tr.finalize()
		if !slices.Equal(tr.Output, tc.want) || tr.OutputTruncated || tr.Input == nil {
			t.Errorf("%s stream=%v: got %#v", tc.path, tc.stream, tr.Output)
		}
	}
}

func TestTranscriptCaptureBounds(t *testing.T) {
	var tr callTranscript
	tr.addInput(0, "user", "question")
	tr.addOutput("assistant", "partial")
	tr.captureResponse("/responses", "", make([]byte, (8<<20)+1), false)
	if !tr.OutputTruncated || tr.InputTruncated || tr.Input[0].Text != "question" || tr.Output[0].Text != "partial" {
		t.Fatal("oversize snapshot should preserve existing text")
	}
	tr = callTranscript{}
	large := strings.Repeat("我", transcriptByteLimit/3+1)
	tr.addInput(0, "user", "old")
	tr.addInput(0, "tool", large+"!")
	tr.addOutput("assistant", large)
	tr.finalize()
	if !tr.InputTruncated || !tr.OutputTruncated || len(tr.Input) != 1 || len(tr.Output) != 1 ||
		!strings.HasSuffix(tr.Input[0].Text, "!") || !strings.HasPrefix(large, tr.Output[0].Text) {
		t.Fatal("missing truncation or wrong direction")
	}
	for _, s := range []string{tr.Input[0].Text, tr.Output[0].Text} {
		if !utf8.ValidString(s) || len(s) > transcriptByteLimit || len(s) < transcriptByteLimit-3 {
			t.Fatal("unsafe cut", len(s))
		}
	}
	tr.addInput(0, "user", "next")
	if len(tr.Input) != 2 || !utf8.ValidString(tr.Input[0].Text) || tr.inputBytes > transcriptByteLimit || tr.Input[1].Text != "next" {
		t.Fatal("lost recent context")
	}
	tr = callTranscript{}
	for i := 0; i < transcriptItemLimit; i++ {
		tr.addInput(0, "system", "x")
		tr.addOutput("assistant", "x")
	}
	tr.addInput(0, "user", "new")
	tr.addOutput("assistant", "new")
	if !tr.InputTruncated || !tr.OutputTruncated || len(tr.Input) != transcriptItemLimit || len(tr.Output) != transcriptItemLimit ||
		tr.Input[transcriptItemLimit-1].Text != "new" || tr.Output[transcriptItemLimit-1].Text != "x" {
		t.Fatal("item limit")
	}
}
