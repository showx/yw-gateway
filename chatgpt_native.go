package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

// Codex owns the tool catalog and its execution environment. Forward the
// Responses protocol to inference directly, without starting a model turn on
// the gateway. This preserves namespaces, hosted tools, skills, citations,
// parallel calls, and new item shapes that the App Server bridge cannot replay.
func (r *relayRequest) nativeCodexRequest() bool {
	switch r.path {
	case "/responses/compact", "/alpha/search", "/images/generations", "/images/edits":
		return true
	case "/responses":
		// Keep the existing text adapter for plain prompts from simple clients.
		input := r.fields["input"]
		if len(input) == 0 || input[0] != '"' {
			return true
		}
		for key := range r.fields {
			switch key {
			case "model", "input", "stream", "store", "instructions", "max_output_tokens":
			default:
				return true
			}
		}
	}
	return false
}

type codexSender func(context.Context, string, string, []byte, http.Header) (*http.Response, error)

// Closing the transport can unblock a pending read with EOF or a pipe error.
// Preserve the upstream deadline so the relay can distinguish 504 from 502.
type codexResponseBody struct {
	io.ReadCloser
	ctx  context.Context
	stop func() bool
}

func (b *codexResponseBody) Read(p []byte) (int, error) {
	if err := b.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := b.ReadCloser.Read(p)
	if cause := b.ctx.Err(); cause != nil {
		err = cause
	}
	return n, err
}

func (b *codexResponseBody) Close() error {
	// Either cancellation or the caller closes the upstream, never both.
	if b.stop() {
		return b.ReadCloser.Close()
	}
	return nil
}

// Errors inside an HTTP 200 response may be part of JSON or of the SSE
// envelope. Only explicit authentication codes qualify, never message text.
func chatGPTAuthError(data []byte) bool {
	type detail struct {
		Code any
		Type string
	}
	var event struct {
		Code     any
		Error    detail
		Response struct{ Error detail }
	}
	if json.Unmarshal(data, &event) != nil {
		return false
	}
	for _, e := range []detail{event.Error, event.Response.Error, {Code: event.Code}} {
		switch e.Code {
		case "invalid_token", "token_expired", "token_invalidated", "invalid_access_token",
			"access_token_expired", "refresh_token_reused", "refresh_token_expired", "refresh_token_revoked",
			"unauthorized", "authentication_error", float64(401):
			return true
		case nil:
			if e.Type == "authentication_error" {
				return true
			}
		}
	}
	return false
}

func (r *relayRequest) codexBody(route Route) ([]byte, error) {
	fields := r.fields
	model := route.UpstreamModel
	if model == "" {
		model = route.Name
	}
	fields["model"], _ = json.Marshal(model)
	if r.path == "/responses" || r.path == "/responses/compact" {
		// Never join a different employee's conversation on a shared account.
		for _, k := range []string{"previous_response_id", "conversation"} {
			if v := fields[k]; v != nil && string(v) != "null" {
				return nil, errors.New("请随请求附带对话历史，不能引用其他会话")
			}
			delete(fields, k)
		}
		input := fields["input"]
		if len(input) == 0 || (input[0] != '[' && input[0] != '"') {
			return nil, errors.New("缺少有效的 input")
		}
		if bytes.Contains(input, []byte("/v1/generated/")) {
			input = generatedURL.ReplaceAllLiteral(input, []byte("generated-image"))
			fields["input"] = input
		}
		if input[0] == '"' {
			fields["input"], _ = json.Marshal([]gin.H{{"type": "message", "role": "user", "content": []gin.H{{"type": "input_text", "text": input}}}})
		}
	}
	if r.path == "/responses" {
		if raw := fields["store"]; raw != nil && string(raw) != "false" && string(raw) != "null" {
			return nil, errors.New("此渠道不保存会话，请设置 store=false")
		}
		fields["store"], fields["stream"] = json.RawMessage("false"), json.RawMessage("true")
		delete(fields, "background")
		if string(fields["max_output_tokens"]) == "null" {
			delete(fields, "max_output_tokens")
		}
	}
	return json.Marshal(fields)
}

// The transport is shared by Responses, standalone web search and Images.
// Caller owns the body on success. Never echo an upstream diagnostic body.
func requestCodex(ctx context.Context, route Route, path string, body []byte, u *Usage, send codexSender) (*http.Response, error) {
	if err := ctx.Err(); err != nil {
		u.transportFailure(ctx, err)
		return nil, err
	}
	headers := make(http.Header)
	headers.Set("Accept", "application/json")
	switch path {
	case "/responses":
		headers.Set("Accept", "text/event-stream")
	case "/images/generations", "/images/edits":
		headers.Set("X-Codex-Image-Turn-Id", requestUUID())
	}
	start := time.Now()
	u.profile.started = start.UTC()
	resp, err := send(ctx, route.ChatProfile, path, body, headers)
	if u.timing != nil {
		ms := time.Since(start).Milliseconds()
		u.timing.CodexStartMS = &ms
	}
	if err == nil && ctx.Err() != nil {
		resp.Body.Close()
		err = ctx.Err()
	}
	if err != nil {
		u.profile.reject(ctx, err)
		u.Status, u.Error = 502, "ChatGPT 连接或授权失败，请检查网关的 Codex 登录及网络"
		if u.profile.failure != "" {
			u.Error = u.profile.failure
		} else {
			u.transportFailure(ctx, err)
		}
		return nil, errors.New(u.Error)
	}
	now := time.Now().UTC()
	five, seven := headerWindows(resp.Header, now)
	if five != nil || seven != nil {
		u.quota = &Limits{Five: five, Seven: seven, UpdatedAt: &now}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		resp.Body.Close()
		u.Status, u.Error = 502, fmt.Sprintf("ChatGPT 上游返回 HTTP %d", resp.StatusCode)
		switch resp.StatusCode {
		case 400, 413, 422:
			u.Status, u.Error = resp.StatusCode, "ChatGPT 未接受本次请求，请检查模型、工具和输入参数"
		case 401:
			// sendChatGPT already tried refreshing once. Only the final
			// rejection is evidence of an invalid grant.
			u.profile.reject(ctx, errProfileRejected)
			u.Error = errProfileRejected.Error()
		case 403, 404:
			u.Error = "ChatGPT 未开放此功能或模型，请检查账号和工作区权限"
		case 429:
			u.Status, u.Error = 429, "ChatGPT 已达到用量或速率限制"
		}
		return nil, errors.New(u.Error)
	}
	u.Status, u.Error = 200, ""
	src := resp.Body
	resp.Body = &codexResponseBody{
		ReadCloser: src, ctx: ctx,
		stop: context.AfterFunc(ctx, func() { src.Close() }),
	}
	return resp, nil
}

func (r *relayRequest) forwardCodex(c *gin.Context, route Route, u *Usage, send codexSender) {
	u.Route = route
	if route.ChatProfile == "" || !chatGPTDirect(c.Request, route.ChatLAN) {
		u.Status, u.Error = 403, "请使用已分配此渠道的员工密钥，直接访问网关"
		relayError(c, u.Status, u.Error)
		return
	}
	body, err := r.codexBody(route)
	if err != nil {
		u.Status, u.Error = 400, err.Error()
		relayError(c, u.Status, u.Error)
		return
	}
	r.fields = nil
	if r.hostedImages != nil && r.hostedImages.redisplay {
		r.hostedImages.displayPrevious(c, r, u)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), r.codexTimeout)
	defer cancel()
	resp, err := requestCodex(ctx, route, r.path, body, u, send)
	if err != nil {
		if u.Status != 499 {
			relayError(c, u.Status, u.Error)
		}
		return
	}
	defer resp.Body.Close()
	var src io.Reader = resp.Body
	sse := strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream")
	if r.path == "/responses" && !sse {
		// ChatGPT may omit Content-Type even when it honors stream=true.
		// Inspect this response in place, without losing or replaying the first event.
		buf := bufio.NewReader(src)
		sse = startsWithCodexEvent(buf)
		src = buf
	}
	if !sse {
		r.receiveJSON(c, src, u)
	} else if r.stream {
		r.receiveStream(c, src, u)
	} else {
		r.collectCodex(c, src, u)
	}
	if u.Status == 499 {
		// A failed write can precede request cancellation. Stop upstream
		// generation before waiting for transport cleanup.
		cancel()
	}
}

func startsWithCodexEvent(src *bufio.Reader) bool {
	// Peek only as far as the field name so small, live events never wait for EOF.
	for i := 0; i < src.Size(); i++ {
		first, err := src.Peek(1)
		if err != nil {
			return false
		}
		switch first[0] {
		case ' ', '\t', '\r', '\n':
			_, _ = src.Discard(1)
			continue
		case 0xef:
			if bom, _ := src.Peek(3); bytes.Equal(bom, []byte("\xef\xbb\xbf")) {
				_, _ = src.Discard(3)
				continue
			}
		}
		for _, field := range []string{":", "event:", "data:", "id:", "retry:"} {
			if first[0] == field[0] {
				prefix, _ := src.Peek(len(field))
				return string(prefix) == field
			}
		}
		return false
	}
	return false
}

// ChatGPT streams model responses even for clients that requested JSON.
// A terminal event can omit output items already sent as output_item.done.
func (r *relayRequest) collectCodex(c *gin.Context, src io.Reader, u *Usage) {
	const limit = 64 << 20
	scan := newRelayEventScanner(src, limit, u.Route.APIKey)
	type outputItem struct {
		index int
		data  json.RawMessage
	}
	var items []outputItem
	indexed := true
	size := 0
	var meter relayMeter
	meter.path = r.path
	defer meter.settle(r, u)
	for scan.next() {
		line := bytes.TrimSpace(scan.data.Bytes())
		meter.event = scan.name
		var ev struct {
			Type     string
			Index    int `json:"output_index"`
			Item     json.RawMessage
			Response map[string]json.RawMessage
		}
		ev.Index = -1
		if !meter.observe(line, u.Route, true) || json.Unmarshal(line, &ev) != nil {
			break
		}
		if meter.phase != "" {
			u.timing.outputPhase(time.Now(), meter.phase)
		}
		if ev.Type == "" {
			ev.Type = scan.name
		}
		if ev.Type == "response.output_item.done" && len(ev.Item) != 0 {
			size += len(ev.Item)
			if size > limit {
				break
			}
			indexed = indexed && ev.Index >= 0
			items = append(items, outputItem{ev.Index, ev.Item})
		}
		if meter.complete {
			if ev.Response == nil {
				break
			}
			out := ev.Response["output"]
			emptyArray := len(out) >= 2 && out[0] == '[' && len(bytes.TrimSpace(out[1:len(out)-1])) == 0
			if len(items) > 0 && (len(out) == 0 || emptyArray || string(out) == "null") {
				// Parallel tools can finish out of order. Replay each slot once,
				// preserving arrival order if the provider omits indexes.
				if indexed {
					slices.SortStableFunc(items, func(a, b outputItem) int { return cmp.Compare(a.index, b.index) })
					items = slices.CompactFunc(items, func(a, b outputItem) bool { return a.index == b.index })
				}
				output := make([]json.RawMessage, len(items))
				for i, item := range items {
					output[i] = item.data
				}
				ev.Response["output"], _ = json.Marshal(output)
			}
			ev.Response["model"], _ = json.Marshal(r.model)
			data, err := json.Marshal(ev.Response)
			if err != nil || len(data) > limit {
				break
			}
			if !writeRelayJSON(c, data, u) {
				return
			}
			meter.recordEnd(u)
			if r.transcript != nil {
				r.transcript.captureResponse(r.path, "", data, false)
			}
			return
		}
	}
	if scan.invalid || !u.transportFailure(c.Request.Context(), scan.lines.Err()) {
		u.Status, u.Error = 502, "ChatGPT 未返回完整的 Responses 结果"
		u.end("upstream_interrupted")
	}
	if u.Status != 499 {
		relayError(c, u.Status, u.Error)
	}
}
