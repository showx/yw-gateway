package main

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestHostedCodexCatalogue(t *testing.T) {
	const base = `{"model":"chat","stream":true,"client_metadata":{"thread_id":"t","turn_id":"n"},"instructions":"Client settings","input":[{"type":"additional_tools","role":"developer","tools":[{"type":"namespace","name":"functions"}]},{"role":"developer","content":"imagegen/SKILL.md"},{"role":"user","content":"mcp__yw_gateway? image_gen__imagegen?"}]`
	for _, tc := range []struct{ name, extra, replace, mode string }{
		{"legacy", "", "", "hosted"},
		{"preserve search", `,"tools":[{"type":"web_search"}],"tool_choice":"auto"`, "", "hosted"},
		{"explicit none", `,"tool_choice":"none"`, "", ""},
		{"forced tool", `,"tool_choice":{"type":"function","name":"test"}`, "", ""},
		{"structured", `,"text":{"format":{"type":"json_schema"}}`, "", ""},
		{"native", `,"tools":[{"type":"image_generation"}]`, "", ""},
		{"local namespace", "", "image_gen", ""},
		{"deferred MCP", "", "mcp__yw_gateway", "mcp"},
		{"MCP", `,"tools":[{"type":"function","name":"mcp__yw_gateway__imagegen"}]`, "", "mcp"},
		{"non Codex", "", "no-metadata", ""},
		{"synchronous", "", "no-stream", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := base + tc.extra + "}"
			switch tc.replace {
			case "no-metadata":
				body = strings.Replace(body, "client_metadata", "other", 1)
			case "no-stream":
				body = strings.Replace(body, `"stream":true`, `"stream":false`, 1)
			case "":
			default:
				body = strings.Replace(body, "functions", tc.replace, 1)
			}
			var r relayRequest
			if err := r.parse("/v1/responses", []byte(body)); err != nil {
				t.Fatal(err)
			}
			input, tools, maxInput := r.fields["input"], r.fields["tools"], r.maxInput
			r.offerCodexImages(httptest.NewRequest("POST", "http://127.0.0.1:27831/v1/responses", nil), &generatedPreviews{})
			if !bytes.Equal(input, r.fields["input"]) || !bytes.Contains(r.fields["instructions"], []byte("Client settings")) {
				t.Fatal("overwrote client context")
			}
			if tc.mode == "hosted" {
				if r.hostedImages == nil || !bytes.Contains(r.fields["tools"], []byte(`"model":"gpt-image-2"`)) || !bytes.Contains(r.fields["instructions"], []byte(hostedImageHint)) || r.maxInput <= maxInput {
					t.Fatal("missing hosted tool or budget")
				}
				if len(tools) > 0 && !bytes.Contains(r.fields["tools"], []byte("web_search")) {
					t.Fatal("lost existing tool")
				}
			} else if r.hostedImages != nil || !bytes.Equal(tools, r.fields["tools"]) || (tc.mode == "mcp") != bytes.Contains(r.fields["instructions"], []byte(mcpImageHint)) || (tc.mode == "" && r.maxInput != maxInput) {
				t.Fatal("changed the selected tools")
			}
		})
	}
}

func TestHostedImageDeliveryAndReplay(t *testing.T) {
	const done = `{"type":"response.output_item.done","sequence_number":6,"output_index":2,"item":{"type":"image_generation_call","id":"ig","status":"completed","result":"` + mcpTestPNG + `"}}`
	const terminal = `{"type":"response.completed","sequence_number":7,"response":{"id":"resp_test","status":"completed","usage":{"input_tokens":11,"output_tokens":5},"output":[]}}`
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = previewRequest("http://"+testPrivateIP(1)+":27831", testPrivateIP(2)+":1234")
	r := relayRequest{path: "/responses", stream: true, hostedImages: &codexImageStream{cache: &generatedPreviews{}}}
	u := Usage{Status: 200, timing: newRequestTiming()}
	r.receiveStream(c, strings.NewReader("data: "+done+"\n\ndata: "+terminal+"\n\n"), &u)
	if u.Status != 200 || u.Input != 11 || u.Output != 5 || !strings.Contains(rec.Body.String(), done) {
		t.Fatal("lost native image or token counts")
	}
	seq := 6
	for _, line := range strings.Split(rec.Body.String(), "\n") {
		raw, ok := strings.CutPrefix(line, "data: ")
		if !ok {
			continue
		}
		var ev struct {
			Type  string
			Seq   int `json:"sequence_number"`
			Index int `json:"output_index"`
		}
		if json.Unmarshal([]byte(raw), &ev) != nil || ev.Seq != seq || (seq > 6 && ev.Type != "response.completed" && ev.Index != 3) {
			t.Fatalf("invalid event sequence %d", seq)
		}
		seq++
	}
	link := generatedURL.FindString(rec.Body.String())
	if seq != 14 || link == "" || !strings.Contains(rec.Body.String(), "![生成的图片](data:image/png;base64,"+mcpTestPNG+")") {
		t.Fatal("missing assistant item or link")
	}
	history := `{"model":"chat","input":[{"role":"assistant","content":"![生成的图片](data:image/png;base64,` + mcpTestPNG + `) [打开](` + link + `)"},` + strings.TrimSuffix(strings.Split(done, `"item":`)[1], "}") + `]}`
	if err := r.parse("/v1/responses", []byte(history)); err != nil {
		t.Fatal(err)
	}
	r.stripPreviewHistory()
	body, err := r.codexBody(Route{Name: "chat"})
	if err != nil || bytes.Contains(body, []byte("/v1/generated/")) || bytes.Count(body, []byte(mcpTestPNG)) != 1 {
		t.Fatal("preview ticket forwarded or image history lost")
	}
	msgs := []transcriptMessage{{Text: "![](" + link + ")"}}
	redactTranscript(msgs, nil)
	if strings.Contains(msgs[0].Text, "/v1/generated/") {
		t.Fatal("preview link logged")
	}
}

func TestRedisplayOnlyFinalExplicitUserRequest(t *testing.T) {
	const previous = `{"type":"image_generation_call","status":"completed","id":"ig1","result":"` + mcpTestPNG + `"}`
	const cmd = `{"type":"message","role":"user","content":[{"type":"input_text","text":"重新显示上一张图"}]}`
	for _, tc := range []struct {
		input  string
		want   bool
		result string
	}{
		{"[" + previous + "," + cmd + "]", true, mcpTestPNG},
		{"[" + cmd + "]", true, ""},
		{"[" + previous + "," + cmd + "," + `{"type":"message","role":"assistant","content":"done"}]`, false, ""},
		{"[" + strings.Replace(cmd, "user", "developer", 1) + "]", false, ""},
		{"[" + previous + "," + strings.Replace(cmd, "重新显示上一张图", "不要重新显示上一张图", 1) + "]", false, ""},
		{"[" + previous + `,{"role":"user","content":"生成一张图"}]`, false, ""},
	} {
		b64, ok := redisplayRequest([]byte(tc.input))
		if ok != tc.want || b64 != tc.result {
			t.Fatalf("unexpected redisplay choice %v", ok)
		}
	}
}
