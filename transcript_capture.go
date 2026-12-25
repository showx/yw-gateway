package main

import (
	"bytes"
	"encoding/json"
	"iter"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	transcriptByteLimit = 256 << 10 // independently for input and output
	transcriptItemLimit = 512
)

type transcriptMessage struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

type callTranscript struct {
	Input           []transcriptMessage `json:"input"`
	Output          []transcriptMessage `json:"output"`
	InputTruncated  bool                `json:"input_truncated"`
	OutputTruncated bool                `json:"output_truncated"`

	inputBytes, outputBytes int
	types                   transcriptTypes
	streams                 map[transcriptSlot]*transcriptStream
}

// A streamed response can interleave choices, content blocks and tool calls.
// A terminal snapshot replaces its deltas, so the UI displays it only once.
type transcriptSlot struct {
	item, part int
	role       string
}

type transcriptStream struct {
	index     int
	text      strings.Builder
	filter    transcriptFilter
	imageCall bool
}

func (t *callTranscript) addInput(_ int, role, text string) {
	if text == "" {
		return
	}
	if role == "tool_call" {
		text, _ = transcriptImageCall(text)
	}
	var filter transcriptFilter
	text = filter.apply(t.types, text, false)
	// Replayed history may dwarf the actual question. Keep the newest turns.
	if len(text) > transcriptByteLimit {
		t.InputTruncated = true
		t.Input, t.inputBytes = nil, 0
		text = strings.Clone(transcriptTail(text, len(text)-transcriptByteLimit))
	}
	for len(t.Input) > 0 {
		excess := t.inputBytes + len(text) - transcriptByteLimit
		if len(t.Input) < transcriptItemLimit && excess <= 0 {
			break
		}
		t.InputTruncated = true
		t.inputBytes -= len(t.Input[0].Text)
		if len(t.Input) < transcriptItemLimit && excess < len(t.Input[0].Text) {
			t.Input[0].Text = transcriptTail(t.Input[0].Text, excess)
			t.inputBytes += len(t.Input[0].Text)
			if t.Input[0].Text != "" {
				break
			}
		}
		t.Input[0] = transcriptMessage{}
		t.Input = t.Input[1:]
	}
	t.inputBytes += len(text)
	t.Input = append(t.Input, transcriptMessage{role, text})
}

func transcriptTail(text string, start int) string {
	for start < len(text) && !utf8.RuneStart(text[start]) {
		start++
	}
	return text[start:]
}

func (t *callTranscript) addOutput(role, text string) {
	t.writeOutput(len(t.Output), 0, role, text, false)
}

func (t *callTranscript) writeOutput(item, part int, role, text string, delta bool) {
	kind := role
	if role != "tool" && role != "tool_call" {
		kind = "assistant"
	}
	if text == "" || t.OutputTruncated || !t.types.has(kind) {
		return
	}
	key := transcriptSlot{item, part, role}
	s := t.streams[key]
	if s != nil && !delta {
		t.outputBytes -= s.text.Len()
		s.text.Reset()
		s.filter = transcriptFilter{}
	}
	if s == nil {
		if len(t.Output) >= transcriptItemLimit {
			t.OutputTruncated = true
			return
		}
		if t.streams == nil {
			t.streams = make(map[transcriptSlot]*transcriptStream)
		}
		s = &transcriptStream{index: len(t.Output)}
		t.streams[key] = s
		t.Output = append(t.Output, transcriptMessage{Role: role})
	}
	if role == "tool_call" {
		// Argument deltas don't identify their fields and can end mid-image.
		// Keep the name on interruption and use the completed snapshot for text.
		if s.imageCall && delta {
			return
		}
		text, s.imageCall = transcriptImageCall(text)
	}
	t.appendOutput(s, s.filter.apply(t.types, text, delta))
}

func (t *callTranscript) appendOutput(s *transcriptStream, text string) {
	if n := transcriptByteLimit - t.outputBytes; len(text) > n {
		t.OutputTruncated = true
		for n > 0 && !utf8.RuneStart(text[n]) {
			n--
		}
		text = text[:n]
	}
	t.outputBytes += len(text)
	s.text.WriteString(text)
	t.Output[s.index].Text = s.text.String()
}

func (t *callTranscript) finalize() {
	// Flush any split delimiters in original message order, even on interrupted streams.
	var pending []*transcriptStream
	for _, s := range t.streams {
		if s.filter.pending.Len() > 0 {
			pending = append(pending, s)
		}
	}
	slices.SortFunc(pending, func(a, b *transcriptStream) int { return a.index - b.index })
	for _, s := range pending {
		t.appendOutput(s, s.filter.apply(t.types, "", false))
	}
	t.Output = slices.DeleteFunc(t.Output, func(m transcriptMessage) bool { return m.Text == "" })
	t.streams = nil
	if t.Input == nil {
		t.Input = []transcriptMessage{}
	}
	if t.Output == nil {
		t.Output = []transcriptMessage{}
	}
}

// Decode arrays incrementally, never materializing arbitrary JSON trees or
// retaining a reference to an SSE buffer after the current event.
func transcriptList[T any](raw json.RawMessage) iter.Seq2[int, T] {
	return func(yield func(int, T) bool) {
		if len(raw) == 0 || raw[0] != '[' {
			return
		}
		d := json.NewDecoder(bytes.NewReader(raw))
		if _, err := d.Token(); err != nil {
			return
		}
		var v, zero T
		for i := 0; d.More(); i++ {
			v = zero
			if err := d.Decode(&v); err != nil {
				// Extensions may introduce other item shapes. The decoder
				// consumes type mismatches, so later messages still matter.
				if _, ok := err.(*json.UnmarshalTypeError); ok {
					continue
				}
				return
			}
			if !yield(i, v) {
				return
			}
		}
	}
}

// Only extract known conversation fields. In particular, do not fall back
// to serializing unknown parts, reasoning, media, tool definitions or errors.
type transcriptItem struct {
	Type, Role, Name, Namespace, Text, Refusal string
	Content, Input, Output, Arguments          json.RawMessage
	Index                                      *int
	ToolCalls                                  json.RawMessage `json:"tool_calls"`
	FunctionCall                               json.RawMessage `json:"function_call"`
	Function, Custom                           json.RawMessage
	Partial                                    string `json:"partial_json"`
}

func transcriptString(raw json.RawMessage) string {
	var s string
	if len(raw) != 0 && raw[0] == '"' {
		_ = json.Unmarshal(raw, &s)
	}
	return s
}

func (v transcriptItem) toolText() string {
	name, raw := v.Name, v.Arguments
	if v.Namespace != "" {
		name = v.Namespace + "." + name
	}
	if v.Type == "tool_search_call" {
		name = "tool_search"
	}
	if len(v.Input) > 0 {
		raw = v.Input
	}
	if name != "" {
		name += "\n"
	}
	if len(raw) > 0 && raw[0] == '{' {
		return name + string(raw)
	}
	return name + transcriptString(raw)
}

// An imagegen edit carries structured reference images inside a JSON string.
// Keep those attachments out of transcripts even when inline images in prose
// are enabled. Both namespace and flattened MCP names occur in client history.
func transcriptImageCall(text string) (string, bool) {
	name, raw, ok := strings.Cut(text, "\n")
	if !ok || !(name == "imagegen" || strings.HasSuffix(name, ".imagegen") || strings.HasSuffix(name, "__imagegen")) {
		return text, false
	}
	var args struct {
		Prompt      string `json:"prompt,omitempty"`
		Transparent *bool  `json:"transparent_background,omitempty"`
	}
	if raw == "" || json.Unmarshal([]byte(raw), &args) != nil {
		return name, true
	}
	var filter transcriptFilter
	args.Prompt = filter.apply(transcriptTypes{"code", "video"}, args.Prompt, false)
	body, _ := json.Marshal(args)
	return name + "\n" + string(body), true
}

type transcriptEmit func(part int, role, text string)

func transcriptContent(role string, raw json.RawMessage, emit transcriptEmit) {
	if len(raw) > 0 && raw[0] == '"' {
		emit(0, role, transcriptString(raw))
		return
	}
	for i, p := range transcriptList[transcriptItem](raw) {
		switch p.Type {
		case "text", "input_text", "output_text":
			emit(i, role, p.Text)
		case "refusal":
			emit(i, role, p.Refusal)
		case "tool_use", "server_tool_use":
			emit(i, "tool_call", p.toolText())
		case "tool_result":
			if role != "tool" {
				transcriptContent("tool", p.Content, emit)
			}
		}
	}
}

func (v transcriptItem) emit(emit transcriptEmit) {
	switch v.Type {
	case "", "message":
		role := v.Role
		switch role {
		case "user", "system", "developer", "assistant", "tool":
		case "function":
			role = "tool"
		case "":
			role = "assistant"
		default:
			return
		}
		transcriptContent(role, v.Content, emit)
		emit(0, role, v.Refusal)
		var f transcriptItem
		if len(v.FunctionCall) != 0 && json.Unmarshal(v.FunctionCall, &f) == nil {
			emit(0, "tool_call", f.toolText())
		}
		for i, tool := range transcriptList[transcriptItem](v.ToolCalls) {
			raw := tool.Function
			if len(tool.Custom) != 0 {
				raw = tool.Custom
			}
			if tool.Index != nil {
				i = *tool.Index
			}
			var fn transcriptItem
			if json.Unmarshal(raw, &fn) == nil {
				emit(i, "tool_call", fn.toolText())
			}
		}
	case "function_call", "custom_tool_call", "tool_search_call":
		emit(0, "tool_call", v.toolText())
	case "function_call_output", "custom_tool_call_output":
		transcriptContent("tool", v.Output, emit)
	case "tool_search_output":
		emit(0, "tool", "工具搜索结果（已省略工具定义）")
	}
}

// Tool results in Messages can be wrapped in a user turn of their own.
// They must not displace the actual question when history is disabled.
func lastUserMessage(raw json.RawMessage) int {
	last := -1
	type header struct {
		Type, Role string
		Content    json.RawMessage
	}
	for i, h := range transcriptList[header](raw) {
		if h.Role != "user" || (h.Type != "" && h.Type != "message") {
			continue
		}
		if len(h.Content) > 0 && h.Content[0] == '[' {
			for _, p := range transcriptList[struct{ Type string }](h.Content) {
				if p.Type != "tool_result" {
					last = i
					break
				}
			}
		} else {
			last = i
		}
	}
	return last
}

func (t *callTranscript) captureInput(r *relayRequest) {
	history := false
	emit := func(part int, role, text string) {
		kind := role
		switch role {
		case "system", "developer":
			kind = "instructions"
		case "assistant":
			kind = "history"
		case "user":
			if history {
				kind = "history"
			}
		}
		if t.types.has(kind) {
			t.addInput(part, role, text)
		}
	}
	raw := r.fields["messages"]
	switch r.path {
	case "/responses":
		transcriptContent("system", r.fields["instructions"], emit)
		raw = r.fields["input"]
		if len(raw) > 0 && raw[0] == '"' {
			emit(0, "user", transcriptString(raw))
			return
		}
	case "/messages":
		transcriptContent("system", r.fields["system"], emit)
	case "/chat/completions":
	default:
		return
	}
	last := -1
	if t.types.has("user") != t.types.has("history") {
		last = lastUserMessage(raw)
	}
	for i, item := range transcriptList[transcriptItem](raw) {
		history = i != last
		item.emit(emit)
	}
}

func (t *callTranscript) writer(item int, delta bool) transcriptEmit {
	return func(part int, role, text string) {
		t.writeOutput(item, part, role, text, delta)
	}
}

func (t *callTranscript) captureResponse(path, event string, data []byte, stream bool) {
	if t.OutputTruncated || (!t.types.has("assistant") && !t.types.has("tool_call") && !t.types.has("tool")) {
		return
	}
	// A synchronous response can be much larger than an SSE event. Avoid
	// making additional copies of huge nested payloads for optional capture.
	if len(data) > 8<<20 {
		t.OutputTruncated = true
		return
	}
	var e struct {
		Type                                           string
		Index                                          int
		OutputIndex                                    int            `json:"output_index"`
		ContentIndex                                   int            `json:"content_index"`
		ContentBlock                                   transcriptItem `json:"content_block"`
		Choices, Content, Output, Delta, Text, Refusal json.RawMessage
		Item                                           transcriptItem
		Response                                       struct{ Output json.RawMessage }
	}
	if json.Unmarshal(data, &e) != nil {
		return
	}
	if e.Type == "" {
		e.Type = event
	}
	switch path {
	case "/chat/completions":
		type choice struct {
			Index          *int
			Message, Delta *transcriptItem
		}
		for i, c := range transcriptList[choice](e.Choices) {
			if c.Index != nil {
				i = *c.Index
			}
			if c.Message != nil {
				c.Message.emit(t.writer(i, false))
			} else if c.Delta != nil {
				c.Delta.emit(t.writer(i, true))
			}
		}
	case "/messages":
		if !stream {
			transcriptContent("assistant", e.Content, t.writer(0, false))
			return
		}
		switch e.Type {
		case "content_block_start":
			p := e.ContentBlock
			switch p.Type {
			case "text":
				t.writeOutput(e.Index, 0, "assistant", p.Text, false)
			case "tool_use", "server_tool_use":
				if bytes.Equal(p.Input, []byte("{}")) {
					p.Input = nil
				}
				t.writeOutput(e.Index, 0, "tool_call", p.toolText(), false)
			}
		case "content_block_delta":
			var p transcriptItem
			if json.Unmarshal(e.Delta, &p) != nil {
				return
			}
			switch p.Type {
			case "text_delta":
				t.writeOutput(e.Index, 0, "assistant", p.Text, true)
			case "input_json_delta":
				t.writeOutput(e.Index, 0, "tool_call", p.Partial, true)
			}
		}
	case "/responses":
		if stream {
			switch e.Type {
			case "response.output_text.delta", "response.refusal.delta":
				t.writeOutput(e.OutputIndex, e.ContentIndex, "assistant", transcriptString(e.Delta), true)
			case "response.output_text.done":
				t.writeOutput(e.OutputIndex, e.ContentIndex, "assistant", transcriptString(e.Text), false)
			case "response.refusal.done":
				t.writeOutput(e.OutputIndex, e.ContentIndex, "assistant", transcriptString(e.Refusal), false)
			case "response.function_call_arguments.delta", "response.custom_tool_call_input.delta":
				t.writeOutput(e.OutputIndex, 0, "tool_call", transcriptString(e.Delta), true)
			case "response.output_item.added", "response.output_item.done":
				e.Item.emit(t.writer(e.OutputIndex, false))
			case "response.completed", "response.incomplete":
				e.Output = e.Response.Output
			default:
				return
			}
		}
		for i, item := range transcriptList[transcriptItem](e.Output) {
			item.emit(t.writer(i, false))
		}
	}
}
