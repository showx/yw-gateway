package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"
)

const hostedImageHint = "This session has a built-in image_generation tool hosted by the connected ChatGPT account. For user-requested image creation or editing, use that tool directly, including for attached images. The gateway delivers the result. No CLI, separate API key, file path or placeholder link is needed."
const mcpImageHint = "The connected ChatGPT account provides image generation and editing through the imagegen tool in the mcp__yw_gateway namespace. Use it for user-requested images and show its result. No separate API key or CLI is needed."

// A client may put our temporary link back into the next turn's history.
// Keep the real image_generation_call so the model can reference its image.
var generatedURL = regexp.MustCompile(`https?://(?:localhost|[0-9.]+|\[[0-9a-fA-F:.\x25]+\])(?::[0-9]+)?/v1/generated/[A-Za-z0-9_-]{43}\.(?:png|jpg|webp|gif)`)
var generatedThumbnail = regexp.MustCompile(`!\[生成的图片\]\(data:image/(?:png|jpeg|webp|gif);base64,[A-Za-z0-9+/]+=*\)`)

// Strip only our Markdown duplicate in assistant history. User attachments
// and native generation results are still available for follow-up edits.
func (r *relayRequest) stripPreviewHistory() {
	input := r.fields["input"]
	if !bytes.Contains(input, []byte("![生成的图片](data:image/")) {
		return
	}
	var items []json.RawMessage
	if json.Unmarshal(input, &items) != nil {
		return
	}
	changed := false
	for i, item := range items {
		if !bytes.Contains(item, []byte("![生成的图片](data:image/")) {
			continue
		}
		var msg struct{ Role, Type string }
		if json.Unmarshal(item, &msg) != nil || msg.Role != "assistant" || (msg.Type != "" && msg.Type != "message") {
			continue
		}
		items[i] = generatedThumbnail.ReplaceAllLiteral(item, []byte("[图片已生成]"))
		changed = true
	}
	if changed {
		clean, err := json.Marshal(items)
		if err == nil {
			r.fields["input"] = clean
			r.maxInput += int64(len(clean) - len(input))
		}
	}
}

type codexImageStream struct {
	cache     *generatedPreviews
	nextIndex int
	pictures  []deliveredImage
	redisplay bool
	previous  string
}

// Recover a preview from the current request's own image item, including
// conversations created before inline previews were supported. Never query
// other threads or regenerate (and charge for) a missing image.
func redisplayRequest(input []byte) (string, bool) {
	const action = "重新显示上一张图"
	if !bytes.Contains(input, []byte(action)) {
		return "", false
	}
	var last struct {
		Type, Role      string
		Content, Result json.RawMessage
	}
	var previous json.RawMessage
	for _, item := range transcriptList[json.RawMessage](input) {
		last.Type, last.Role, last.Content, last.Result = "", "", nil, nil
		if json.Unmarshal(item, &last) != nil {
			return "", false
		}
		if last.Type == "image_generation_call" {
			previous = last.Result
		}
	}
	if last.Role != "user" || (last.Type != "" && last.Type != "message") {
		return "", false
	}
	var text string
	if json.Unmarshal(last.Content, &text) != nil {
		var parts []struct{ Type, Text string }
		if json.Unmarshal(last.Content, &parts) != nil || len(parts) != 1 || parts[0].Type != "input_text" {
			return "", false
		}
		text = parts[0].Text
	}
	if strings.TrimSpace(text) != action {
		return "", false
	}
	var b64 string
	_ = json.Unmarshal(previous, &b64)
	return b64, true
}

func (s *codexImageStream) displayPrevious(c *gin.Context, r *relayRequest, u *Usage) {
	pic := s.cache.prepare(c.Request, s.previous)
	text := "这次会话没有带回上一张原图，无法恢复预览。没有重新生成图片。"
	if pic != (deliveredImage{}) {
		text = pic.markdown()
	}
	out := newChatGPTOutput(c, r, requestUUID())
	out.timing = u.timing
	out.limit = 0 // bounded preview and local download link, no model output
	u.Status, u.Error = 200, ""
	err := out.delta(text)
	if err == nil {
		err = out.finish(u)
	}
	switch err {
	case nil:
		u.end("completed")
	case errClientWrite:
		u.writeFailed()
	default:
		u.Status, u.Error = 502, "图片预览响应编码失败"
	}
}

// Older custom-provider Codex clients list local tools in input.additional_tools
// and may send no top-level tools at all. Add a real server-side tool to the
// same turn. No prompt classification, second model call or client function.
func (r *relayRequest) offerCodexImages(req *http.Request, cache *generatedPreviews) {
	r.stripPreviewHistory()
	fields := r.fields
	input := fields["input"]
	if !r.stream || len(input) == 0 || input[0] != '[' {
		return
	}
	var md struct {
		Thread string `json:"thread_id"`
		Turn   string `json:"turn_id"`
	}
	if (json.Unmarshal(fields["client_metadata"], &md) != nil || md.Thread == "" || md.Turn == "") &&
		!strings.Contains(strings.ToLower(req.UserAgent()), "codex") && !strings.HasPrefix(strings.ToLower(req.Header.Get("Originator")), "codex") {
		return
	}
	switch string(fields["tool_choice"]) {
	case "", "null", `"auto"`:
	default:
		return
	}
	var text struct{ Format struct{ Type string } }
	if v := fields["text"]; v != nil && (json.Unmarshal(v, &text) != nil || (text.Format.Type != "" && text.Format.Type != "text")) {
		return
	}
	if previous, ok := redisplayRequest(input); ok {
		r.hostedImages = &codexImageStream{cache: cache, redisplay: true, previous: previous}
		return
	}
	var tools []json.RawMessage
	if raw := fields["tools"]; raw != nil && json.Unmarshal(raw, &tools) != nil {
		return
	}
	var instructions string
	if v := fields["instructions"]; v != nil && json.Unmarshal(v, &instructions) != nil {
		return
	}
	var native, mcp bool
	check := func(raw []byte) {
		native = native || bytes.Contains(raw, []byte(`"image_generation"`)) || bytes.Contains(raw, []byte(`"image_gen"`)) || bytes.Contains(raw, []byte("image_gen__imagegen"))
		mcp = mcp || bytes.Contains(raw, []byte("mcp__yw_gateway"))
	}
	check(fields["tools"])
	check(fields["instructions"])
	// Skill names and old user/assistant messages are not tool declarations.
	// Avoid decoding large attachments on ordinary turns.
	if bytes.Contains(input, []byte("mcp__yw_gateway")) || bytes.Contains(input, []byte("image_gen")) {
		for _, item := range transcriptList[struct {
			Type, Role     string
			Tools, Content json.RawMessage
		}](input) {
			if item.Type == "additional_tools" {
				check(item.Tools)
			} else if item.Role == "developer" {
				check(item.Content)
			}
			if native || mcp {
				break
			}
		}
	}
	if native {
		return
	}
	hint := mcpImageHint
	if !mcp {
		tools = append(tools, json.RawMessage(`{"type":"image_generation","model":"gpt-image-2"}`))
		before := len(fields["tools"])
		fields["tools"], _ = json.Marshal(tools)
		r.maxInput += int64(len(fields["tools"]) - before)
		r.hostedImages = &codexImageStream{cache: cache}
		hint = hostedImageHint
	}
	before := len(fields["instructions"])
	fields["instructions"], _ = json.Marshal(instructions + "\n\n" + hint)
	r.maxInput += int64(len(fields["instructions"]) - before)
}

// Keep the original SSE items intact. Some Codex versions only retain an
// image_generation_call in raw events, so also send a visible assistant item.
func (s *codexImageStream) process(c *gin.Context, event string, line []byte) ([]byte, error) {
	if event == "" {
		var kind struct{ Type string }
		if json.Unmarshal(line, &kind) != nil {
			return line, nil
		}
		event = kind.Type
	}
	switch event {
	case "response.output_item.done":
		var ev struct {
			Index int `json:"output_index"`
			Item  struct{ Type, Status, Result string }
		}
		if json.Unmarshal(line, &ev) == nil {
			s.nextIndex = max(s.nextIndex, ev.Index+1)
			if ev.Item.Type == "image_generation_call" && ev.Item.Status == "completed" {
				if img := s.cache.prepare(c.Request, ev.Item.Result); img != (deliveredImage{}) {
					s.pictures = append(s.pictures, img)
				}
			}
		}
	case "response.completed":
		if len(s.pictures) > 0 {
			return s.finish(c, line)
		}
	}
	return line, nil
}

func (s *codexImageStream) finish(c *gin.Context, line []byte) ([]byte, error) {
	var ev, resp map[string]json.RawMessage
	if json.Unmarshal(line, &ev) != nil || json.Unmarshal(ev["response"], &resp) != nil || resp == nil {
		return line, nil
	}
	var o chatGPTOutput
	o.c, o.message, o.textIndex = c, "msg_"+requestUUID(), s.nextIndex
	_ = json.Unmarshal(resp["id"], &o.id)
	_ = json.Unmarshal(ev["sequence_number"], &o.sequence)
	var output []json.RawMessage
	_ = json.Unmarshal(resp["output"], &output)
	o.textIndex = max(o.textIndex, len(output))
	for i, img := range s.pictures {
		if i > 0 {
			o.text.WriteString("\n\n")
		}
		o.text.WriteString(img.markdown())
	}
	if err := o.startTextItem(); err != nil {
		return nil, err
	}
	if err := o.emitTextDelta(o.text.String()); err != nil {
		return nil, err
	}
	if err := o.endTextItem("completed"); err != nil {
		return nil, err
	}
	// ChatGPT commonly omits items already delivered via output_item.done.
	if len(output) > 0 {
		item, _ := json.Marshal(o.responseItem("completed"))
		resp["output"], _ = json.Marshal(append(output, item))
		ev["response"], _ = json.Marshal(resp)
	}
	ev["sequence_number"], _ = json.Marshal(o.sequence)
	return json.Marshal(ev)
}

func (img deliveredImage) markdown() string {
	var parts []string
	if img.thumbnail != "" {
		parts = append(parts, "![生成的图片]("+img.thumbnail+")")
	}
	if img.url != "" {
		parts = append(parts, fmt.Sprintf("[打开原图（%.0f 分钟内有效）](%s)", previewTTL.Minutes(), img.url))
	}
	return strings.Join(parts, "\n\n")
}
