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

func TestTranscriptImageMCP(t *testing.T) {
	// Simulate an edit, the tool response sent by Codex, and a subsequent replay.
	// Structured media must be omitted even with all text capture options enabled.
	image := "data:image/png;base64," + strings.Repeat("QUJD", transcriptByteLimit/4+1)
	args, _ := json.Marshal(map[string]any{
		"prompt": "换成白色背景", "transparent_background": false,
		"images": []string{image}, "headers": map[string]string{"Authorization": "secret"},
	})
	call := map[string]any{"type": "function_call", "namespace": "mcp__yw_gateway", "name": "imagegen", "arguments": string(args)}
	items, _ := json.Marshal([]any{call, map[string]any{
		"type": "function_call_output", "output": []any{
			map[string]string{"type": "input_image", "image_url": image},
			map[string]string{"type": "input_text", "text": "图片已生成。"},
		},
	}})
	want := transcriptMessage{"tool_call", "mcp__yw_gateway.imagegen\n" + `{"prompt":"换成白色背景","transparent_background":false}`}
	tr := callTranscript{types: allTranscriptTypes}
	tr.captureInput(&relayRequest{path: "/responses", fields: map[string]json.RawMessage{
		"input": items, "headers": json.RawMessage(`{"Authorization":"secret"}`),
	}})
	tr.captureResponse("/responses", "", []byte(`{"output":`+string(items)+`}`), false)
	tr.finalize()
	expected := []transcriptMessage{want, {"tool", "图片已生成。"}}
	if tr.InputTruncated || tr.OutputTruncated || !slices.Equal(tr.Input, expected) || !slices.Equal(tr.Output, expected) {
		t.Fatalf("image edit replay: input %d bytes, output %d bytes", tr.inputBytes, tr.outputBytes)
	}

	for _, interrupted := range []bool{true, false} {
		tr := callTranscript{types: allTranscriptTypes}
		tr.captureResponse("/responses", "response.output_item.added", []byte(`{"item":{"type":"function_call","namespace":"mcp__yw_gateway","name":"imagegen","arguments":""}}`), true)
		for _, delta := range []string{string(args[:15]), string(args[15:])} {
			event, _ := json.Marshal(map[string]string{"delta": delta})
			tr.captureResponse("/responses", "response.function_call_arguments.delta", event, true)
		}
		tool := want
		if interrupted {
			tool.Text = "mcp__yw_gateway.imagegen"
		} else {
			event, _ := json.Marshal(map[string]any{"item": call})
			tr.captureResponse("/responses", "response.output_item.done", event, true)
		}
		tr.captureResponse("/responses", "response.output_text.delta", []byte(`{"output_index":1,"delta":"reply"}`), true)
		tr.finalize()
		if tr.OutputTruncated || !slices.Equal(tr.Output, []transcriptMessage{tool, {"assistant", "reply"}}) {
			t.Fatalf("image edit stream interrupted=%t: got %d bytes", interrupted, tr.outputBytes)
		}
	}
}

func TestTranscriptImageToolNames(t *testing.T) {
	var tr callTranscript
	for _, name := range []string{"imagegen", "image_gen.imagegen", "mcp__yw_gateway__imagegen"} {
		tr.addOutput("tool_call", name+"\n"+`{"prompt":"edit data:image/png;base64,SECRETDATA","images":["private"]}`)
	}
	tr.addOutput("tool_call", "other\n"+`{"images":["normal argument"]}`)
	tr.finalize()
	if len(tr.Output) != 4 || tr.Output[3].Text != "other\n"+`{"images":["normal argument"]}` {
		t.Fatal("unrelated tool arguments changed")
	}
	for _, m := range tr.Output[:3] {
		if !strings.HasSuffix(m.Text, `{"prompt":"edit [图片已省略]"}`) {
			t.Fatal("imagegen arguments were not filtered")
		}
	}
}

func TestTranscriptMessageSelection(t *testing.T) {
	r := relayRequest{path: "/messages"}
	if err := json.Unmarshal([]byte(`{"system":"system","messages":[
		{"role":"user","content":"earlier"},
		{"role":"assistant","content":"previous answer"},
		{"role":"user","content":[{"type":"text","text":"latest"},{"type":"text","text":"question"}]},
		{"role":"assistant","content":[{"type":"tool_use","name":"read","input":{"path":"file.go"}}]},
		{"role":"user","content":[{"type":"tool_result","content":"file contents"}]}
	]}`), &r.fields); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		types   transcriptTypes
		in, out []transcriptMessage
	}{
		{transcriptTypes{"user", "assistant"}, []transcriptMessage{{"user", "latest"}, {"user", "question"}}, []transcriptMessage{{"assistant", "reply"}}},
		{transcriptTypes{"history"}, []transcriptMessage{{"user", "earlier"}, {"assistant", "previous answer"}}, nil},
		{transcriptTypes{"instructions", "tool"}, []transcriptMessage{{"system", "system"}, {"tool", "file contents"}}, nil},
		{transcriptTypes{"tool_call"}, []transcriptMessage{{"tool_call", "read\n" + `{"path":"file.go"}`}}, []transcriptMessage{{"tool_call", "list\n{}"}}},
	} {
		tr := callTranscript{types: tc.types}
		tr.captureInput(&r)
		tr.captureResponse(r.path, "", []byte(`{"content":[{"type":"text","text":"reply"},{"type":"tool_use","name":"list","input":{}}]}`), false)
		tr.finalize()
		if !slices.Equal(tr.Input, tc.in) || !slices.Equal(tr.Output, tc.out) {
			t.Errorf("selection %v: input %v, output %v", tc.types, tr.Input, tr.Output)
		}
	}
}

func TestTranscriptInlineSelection(t *testing.T) {
	const img = "data:image/png;base64,iVBORw0KGgo="
	const vid = "DATA:video/mp4;BASE64,AAAAIGZ0eXBpc29t"
	const code = "```go\npackage main\n```"
	const body = "begin ![image](" + img + ") " + vid + "\n" + code + "\nend"
	for _, tc := range []struct {
		types      transcriptTypes
		text, want string
	}{
		{allTranscriptTypes, body, body},
		{transcriptTypes{"user", "image", "code"}, body, "begin ![image](" + img + ") [视频已省略]\n" + code + "\nend"},
		{transcriptTypes{"user", "video"}, body, "begin ![image]([图片已省略]) " + vid + "\n[代码已省略]\nend"},
		{transcriptTypes{"user"}, `{"image":"data:image\/jpeg;base64,\/9j\/abc","video_base64":"abc","b64_json":"abc"}`,
			`{"image":"[图片已省略]","video_base64":"[视频已省略]","b64_json":"[图片已省略]"}`},
		{transcriptTypes{"user"}, `{"media_type":"video/mp4","data":"aaaaaaaa","file_content":"foo \"bar\""}`,
			`{"media_type":"video/mp4","data":"[视频已省略]","file_content":"[代码已省略]"}`},
		{transcriptTypes{"user"}, `{"file_path":"main.go","content":"package main"}`,
			`{"file_path":"main.go","content":"[代码已省略]"}`},
		{transcriptTypes{"user"}, "edit\n*** Begin Patch\n+secret\n*** End Patch\ndone", "edit\n[代码已省略]\ndone"},
		{transcriptTypes{"user"}, "q <file path=\"x.go\">func f() {}</file> end\n~~~js\nlet n=1", "q [代码已省略] end\n[代码已省略]"},
		{transcriptTypes{"user"}, "链接 https://example.org/image.jpg 和 main.go", "链接 https://example.org/image.jpg 和 main.go"},
	} {
		tr := callTranscript{types: tc.types}
		tr.addInput(0, "user", tc.text)
		if len(tr.Input) != 1 || tr.Input[0].Text != tc.want {
			t.Errorf("selection %v: got %v, want %q", tc.types, tr.Input, tc.want)
		}
	}
}

func TestTranscriptFilterBeforeLimitsAndAcrossDeltas(t *testing.T) {
	large := strings.Repeat("A", transcriptByteLimit+123)
	prefix := strings.Repeat("问", 85)
	text := prefix + "data:image/png;base64," + large + " 中 <file_content path=\"a.go\">" + large + "</file_content> 末"
	want := prefix + "[图片已省略] 中 [代码已省略] 末"
	tr := callTranscript{types: transcriptTypes{"user", "assistant", "tool_call"}}
	tr.addInput(0, "user", text)
	tr.writeOutput(0, 0, "assistant", text[:260], true)
	tr.writeOutput(1, 0, "tool_call", `run {"arg":"data:vid`, true)
	for offset := 260; offset < len(text); {
		end := min(len(text), offset+257)
		for end < len(text) && !utf8.RuneStart(text[end]) {
			end++
		}
		tr.writeOutput(0, 0, "assistant", text[offset:end], true)
		offset = end
	}
	tr.writeOutput(1, 0, "tool_call", `eo/mp4;base64,`+large+`"}`, true)
	tr.writeOutput(2, 0, "assistant", "old ```"+large, true)
	tr.writeOutput(2, 0, "assistant", "final "+text, false)
	tr.finalize()
	if tr.InputTruncated || tr.OutputTruncated || !slices.Equal(tr.Input, []transcriptMessage{{"user", want}}) ||
		!slices.Equal(tr.Output, []transcriptMessage{{"assistant", want}, {"tool_call", `run {"arg":"[视频已省略]"}`}, {"assistant", "final " + want}}) {
		t.Fatalf("filtered content lost or exceeded limits: input %d bytes, output %d bytes", tr.inputBytes, tr.outputBytes)
	}
}
