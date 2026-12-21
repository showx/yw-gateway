package main

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
)

type Usage struct {
	quota         *Limits
	Uncertain     bool
	Route         Route
	Input, Output int64
	Status        int
	Error         string
	Estimated     bool
}

func relayError(c *gin.Context, status int, message string) {
	kind := "invalid_request_error"
	switch {
	case status == 401:
		kind = "authentication_error"
		c.Header("WWW-Authenticate", "Bearer")
	case status == 429:
		kind = "rate_limit_error"
	case status >= 500:
		kind = "api_error"
	}
	if c.Request.URL.Path == "/v1/messages" {
		switch status {
		case 403:
			kind = "permission_error"
		case 404:
			kind = "not_found_error"
		case 413:
			kind = "request_too_large"
		}
		c.JSON(status, gin.H{"type": "error", "error": gin.H{"message": message, "type": kind}})
		return
	}
	c.JSON(status, gin.H{"error": gin.H{"message": message, "type": kind, "code": status}})
}

func relayKey(req *http.Request) string {
	var key string
	if h := req.Header.Values("Authorization"); len(h) > 0 {
		auth := strings.Fields(h[0])
		if len(h) != 1 || len(auth) != 2 || !strings.EqualFold(auth[0], "Bearer") || len(auth[1]) > 512 {
			return ""
		}
		key = auth[1]
	}
	if req.URL.Path == "/v1/messages" || req.URL.Path == "/v1/models" {
		if h := req.Header.Values("X-Api-Key"); len(h) > 0 {
			if len(h) != 1 || len(h[0]) > 512 || (key != "" && h[0] != key) {
				return ""
			}
			key = h[0]
		}
	}
	return key
}

// Keep failover and budget reservation within the requested protocol.
func relayRoutes(routes []Route, path string) []Route {
	matching := make([]Route, 0, len(routes))
	for _, r := range routes {
		if (path == "/messages" && r.Protocol == "anthropic") || (path != "/messages" && (r.Protocol == "" || r.Protocol == "openai")) {
			matching = append(matching, r)
		}
	}
	return matching
}

func (a *App) relay(c *gin.Context) {
	generation := a.transcripts.current()
	id := hex.EncodeToString(random(16))
	c.Header("X-Request-Id", id)
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	key := relayKey(c.Request)
	if key == "" {
		relayError(c, 401, "请提供有效且唯一的员工 API Key")
		return
	}
	p, err := a.authorize(key)
	if err != nil {
		relayError(c, 401, err.Error())
		return
	}
	p.Local = chatGPTDirect(c.Request, false)
	list := c.Request.Method == http.MethodGet && c.Request.URL.Path == "/v1/models"
	var r relayRequest
	if !list {
		body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, a.maxBody))
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				relayError(c, 413, "请求体超出大小限制")
			} else {
				relayError(c, 400, "请求体读取失败")
			}
			return
		}
		if err = r.parse(c.Request.URL.Path, body); err != nil {
			relayError(c, 400, err.Error())
			return
		}
	}
	routes, err := a.routes(p, r.model)
	if err != nil {
		relayError(c, 500, "读取模型配置失败")
		return
	}
	if !p.Local && p.ChannelIDs != nil && !chatGPTDirect(c.Request, true) {
		routes = slices.DeleteFunc(routes, func(r Route) bool { return r.ChatProfile != "" })
	}
	if list {
		seen := make(map[string]bool)
		models := make([]gin.H, 0, len(routes))
		for _, route := range routes {
			if !seen[route.Name] {
				seen[route.Name] = true
				models = append(models, gin.H{"id": route.Name, "object": "model", "created": 0, "owned_by": "yw-gateway"})
			}
		}
		c.JSON(200, gin.H{"object": "list", "data": models})
		return
	}
	routes = relayRoutes(routes, r.path)
	// Do not retry an API-key request in an interactive account, or vice versa.
	filtered := routes[:0]
	for _, route := range routes {
		if route.ChatProfile != "" && r.path == "/embeddings" {
			continue
		}
		if len(filtered) > 0 && (filtered[0].ChatProfile != "" || route.ChatProfile != "") {
			continue
		}
		filtered = append(filtered, route)
	}
	routes = filtered
	if len(routes) == 0 {
		relayError(c, 404, "模型不存在、协议不匹配、未启用或未向该员工开放")
		return
	}
	finish, status, err := a.reserve(p, routes, r.maxInput, r.maxOutput, id)
	if err != nil {
		relayError(c, status, err.Error())
		return
	}
	result := Usage{Route: routes[0], Status: 502, Error: "转发中断"}
	defer func() {
		finish(result)
		a.saveTranscript(id, generation, r.transcript, key, result.Route.APIKey)
		if result.quota != nil {
			a.observeProfileQuota(result.Route, *result.quota)
		}
	}()
	if generation != 0 && r.path != "/embeddings" {
		r.transcript = &callTranscript{}
		r.transcript.captureInput(&r)
	}
	if routes[0].ChatProfile != "" {
		r.codexTimeout = time.Duration(a.cfg.Timeout) * time.Second
		r.forwardChatGPT(c, routes[0], id, &result)
		return
	}
	r.observeLimits = a.observeLimits
	r.breakers = &a.breakers
	r.forward(c, a.client, routes, id, &result)
}

type relayRequest struct {
	transcript          *callTranscript
	breakers            *channelBreakers
	codexTimeout        time.Duration
	observeLimits       func(Route, http.Header)
	fields              map[string]json.RawMessage
	model, path         string
	stream              bool
	choices             int
	maxInput, maxOutput int64
}

func (r *relayRequest) parse(path string, body []byte) error {
	if json.Unmarshal(body, &r.fields) != nil || r.fields == nil {
		return errors.New("请求体必须为 JSON 对象")
	}
	if json.Unmarshal(r.fields["model"], &r.model) != nil || strings.TrimSpace(r.model) == "" || len(r.model) > 600 {
		return errors.New("请指定有效的模型名称 model")
	}
	if raw := r.fields["stream"]; raw != nil && json.Unmarshal(raw, &r.stream) != nil {
		return errors.New("stream 必须为布尔值")
	}
	// Reserve on bytes, not characters: token counts depend on the upstream tokenizer.
	r.path = strings.TrimPrefix(path, "/v1")
	r.maxInput = int64(len(body)) + 32
	limit := "max_output_tokens"
	n := int64(1)
	switch r.path {
	case "/embeddings":
		if r.stream {
			return errors.New("embeddings 不支持流式响应")
		}
		return nil
	case "/messages":
		limit = "max_tokens"
	case "/chat/completions":
		limit = "max_tokens"
		if raw := r.fields["max_completion_tokens"]; raw != nil && string(raw) != "null" {
			limit = "max_completion_tokens"
			if v := r.fields["max_tokens"]; v != nil && string(v) != "null" {
				return errors.New("请仅指定一个输出上限")
			}
			delete(r.fields, "max_tokens")
		}
		if raw := r.fields["n"]; raw != nil && (json.Unmarshal(raw, &n) != nil || n < 1 || n > 128) {
			return errors.New("n 需要在 1 至 128 之间")
		}
		if r.stream {
			var options map[string]json.RawMessage
			if raw := r.fields["stream_options"]; raw != nil && json.Unmarshal(raw, &options) != nil {
				return errors.New("stream_options 必须为 JSON 对象")
			}
			if options == nil {
				options = map[string]json.RawMessage{}
			}
			options["include_usage"] = json.RawMessage("true")
			r.fields["stream_options"], _ = json.Marshal(options)
		}
	case "/responses":
		if raw := r.fields["background"]; raw != nil && string(raw) != "false" && string(raw) != "null" {
			return errors.New("暂不支持后台生成，请使用 stream 或同步请求")
		}
	default:
		return errors.New("不支持此接口")
	}
	if raw := r.fields[limit]; raw == nil || string(raw) == "null" {
		r.maxOutput = 4096
	} else if json.Unmarshal(raw, &r.maxOutput) != nil || r.maxOutput < 1 || r.maxOutput > 1<<24 {
		return fmt.Errorf("%s 必须是有效的正整数", limit)
	}
	r.maxOutput *= n
	r.choices = int(n)
	return nil
}

func (r *relayRequest) upstreamBody(route Route) ([]byte, error) {
	name := route.UpstreamModel
	if name == "" {
		name = r.model
	}
	fields := make(map[string]json.RawMessage, len(r.fields)+1)
	for k, v := range r.fields {
		if (k == "max_tokens" || k == "max_completion_tokens" || k == "max_output_tokens") && string(v) == "null" {
			continue
		}
		fields[k] = v
	}
	fields["model"], _ = json.Marshal(name)
	if r.path == "/responses" && fields["max_output_tokens"] == nil {
		fields["max_output_tokens"] = json.RawMessage("4096")
	}
	if r.path == "/messages" && fields["max_tokens"] == nil {
		fields["max_tokens"] = json.RawMessage("4096")
	}
	if r.path == "/chat/completions" && fields["max_tokens"] == nil && fields["max_completion_tokens"] == nil {
		limit := "max_tokens"
		for _, prefix := range []string{"gpt-5", "o1", "o3", "o4"} {
			if strings.HasPrefix(name, prefix) {
				limit = "max_completion_tokens"
			}
		}
		fields[limit] = json.RawMessage("4096")
	}
	return json.Marshal(fields)
}

var anthropicBetaName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,80}-[0-9]{4}-[0-9]{2}-[0-9]{2}$`)

func anthropicHeaders(dst, src http.Header, apiKey string) bool {
	version := "2023-06-01"
	if vv := src.Values("Anthropic-Version"); len(vv) > 0 {
		if _, err := time.Parse(time.DateOnly, vv[0]); err != nil || len(vv) > 1 {
			return false
		}
		version = vv[0]
	}
	dst.Set("Anthropic-Version", version)
	dst.Set("X-Api-Key", apiKey)
	var betas []string
	for _, v := range src.Values("Anthropic-Beta") {
		for _, b := range strings.Split(v, ",") {
			b = strings.TrimSpace(b)
			if len(betas) >= 24 || !anthropicBetaName.MatchString(b) {
				return false
			}
			betas = append(betas, b)
		}
	}
	if len(betas) > 0 {
		dst.Set("Anthropic-Beta", strings.Join(betas, ","))
	}
	return true
}

func (r *relayRequest) forward(c *gin.Context, client *http.Client, routes []Route, id string, u *Usage) {
	ctx := c.Request.Context()
	skipped, retryAfter := 0, 0
	for i, route := range routes {
		hasNext := i+1 < len(routes)
		body, err := r.upstreamBody(route)
		if err != nil {
			u.Status, u.Error = 400, "请求 JSON 无法编码"
			break
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(route.BaseURL, "/")+r.path, bytes.NewReader(body))
		if err != nil {
			u.Status, u.Error = 502, "上游地址配置错误"
			if hasNext {
				continue
			}
			break
		}
		// Never forward the employee key, client cookies, query parameters, or custom headers.
		req.Header.Set("Content-Type", "application/json")
		if r.stream {
			req.Header.Set("Accept", "text/event-stream")
		}
		if r.path == "/messages" {
			if !anthropicHeaders(req.Header, c.Request.Header, route.APIKey) {
				u.Status, u.Error = 400, "请检查 anthropic-version 和 anthropic-beta 请求头"
				break
			}
		} else {
			req.Header.Set("X-Request-Id", id)
			if route.APIKey != "" {
				req.Header.Set("Authorization", "Bearer "+route.APIKey)
			}
		}
		trial, wait := r.breakers.acquire(route)
		if wait > 0 {
			skipped++
			if retryAfter == 0 || wait < retryAfter {
				retryAfter = wait
			}
			continue
		}
		defer trial.finish(499, false)
		u.Route = route
		var connected atomic.Bool
		trace := &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }}
		resp, err := client.Do(req.WithContext(httptrace.WithClientTrace(ctx, trace)))
		if err != nil {
			if connected.Load() {
				u.Uncertain = true
			}
			if ctx.Err() != nil {
				u.Status, u.Error = 499, "客户端中断"
				return
			}
			trial.finish(502, connected.Load())
			u.Status, u.Error = 502, "上游连接失败或超时"
			// A timeout after sending the request is ambiguous. Retrying can double bill.
			if hasNext && !connected.Load() {
				continue
			}
			break
		}
		status := resp.StatusCode
		if r.observeLimits != nil && (status == 429 || status >= 200 && status < 300) {
			r.observeLimits(route, resp.Header)
		}
		if status < 200 || status >= 300 {
			resp.Body.Close()
			trial.finish(status, true)
			if status >= 500 {
				u.Uncertain = true
			}
			u.Status, u.Error = 502, fmt.Sprintf("上游返回 HTTP %d，请检查渠道或模型配置", status)
			if status == 400 || status == 413 || status == 422 || status == 429 {
				u.Status, u.Error = status, fmt.Sprintf("上游拒绝请求 (HTTP %d)", status)
			}
			if hasNext && (status == 401 || status == 403 || status == 404 || status == 429 || status >= 500) {
				continue
			}
			break
		}
		defer resp.Body.Close()
		u.Status, u.Error = status, ""
		ct := strings.ToLower(resp.Header.Get("Content-Type"))
		if strings.HasPrefix(ct, "text/event-stream") || (r.stream && !strings.Contains(ct, "json")) {
			r.receiveStream(c, resp.Body, u)
		} else {
			r.receiveJSON(c, resp.Body, u)
		}
		if u.Status >= 400 && (u.Estimated || u.Input == 0 && u.Output == 0) {
			u.Uncertain = true
		}
		if ctx.Err() == nil {
			trial.finish(u.Status, true)
		}
		return
	}
	if skipped > 0 && skipped == len(routes) {
		c.Header("Retry-After", fmt.Sprint(retryAfter))
		u.Route = routes[0]
		u.Status, u.Error = 503, fmt.Sprintf("上游连续故障，已暂停转发，请在 %d 秒后重试", retryAfter)
	}
	relayError(c, u.Status, u.Error)
}

// Keep missing counters distinct from an explicit zero. Embedding endpoints
// often report only prompt_tokens and total_tokens.
type relayCounters struct {
	Prompt     *int64 `json:"prompt_tokens"`
	Completion *int64 `json:"completion_tokens"`
	Input      *int64 `json:"input_tokens"`
	Output     *int64 `json:"output_tokens"`
	Total      *int64 `json:"total_tokens"`
	CacheRead  *int64 `json:"cache_read_input_tokens"`
	CacheWrite *int64 `json:"cache_creation_input_tokens"`
}

type relayMeter struct {
	counters          relayCounters
	outputBytes       int64
	started, complete bool
	initialOutput     bool
	path, event       string
	choices           int
	finished          map[int]bool
}

func validCount(v *int64) bool { return v != nil && *v >= 0 && *v < 1<<34 }

// Streams can repeat cumulative counters or send each field separately.
// The last available value for each counter wins, including an explicit zero.
func (m *relayMeter) mergeUsage(v *relayCounters, initial bool) {
	if v == nil {
		return
	}
	if validCount(v.Input) {
		m.counters.Input = v.Input
	} else if validCount(v.Prompt) {
		m.counters.Input = v.Prompt
	}
	if validCount(v.Output) {
		m.counters.Output = v.Output
		m.initialOutput = initial
	} else if validCount(v.Completion) {
		m.counters.Output = v.Completion
		m.initialOutput = initial
	}
	if validCount(v.Total) {
		m.counters.Total = v.Total
	}
	if validCount(v.CacheRead) {
		m.counters.CacheRead = v.CacheRead
	}
	if validCount(v.CacheWrite) {
		m.counters.CacheWrite = v.CacheWrite
	}
}

// Do not count the per-chunk JSON envelope as generated tokens. For streamed
// chat, {"content":"hi"} can otherwise cost several times more than "hi".
type relayMessage struct {
	Content          string
	Reasoning        string
	ReasoningContent string `json:"reasoning_content"`
	Refusal          string
	Text, Thinking   string
	Partial          string `json:"partial_json"`
	Tools            []struct {
		Function struct{ Name, Arguments string }
	} `json:"tool_calls"`
}

func (m relayMessage) size() int64 {
	n := len(m.Content) + len(m.Reasoning) + len(m.ReasoningContent) + len(m.Refusal) + len(m.Text) + len(m.Thinking) + len(m.Partial)
	for _, tool := range m.Tools {
		n += len(tool.Function.Name) + len(tool.Function.Arguments)
	}
	return int64(n)
}

func estimatedPayload(raw json.RawMessage) int64 {
	if len(raw) == 0 || string(raw) == "null" {
		return 0
	}
	if raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return int64(len(s))
		}
	}
	if raw[0] == '{' {
		var v relayMessage
		if json.Unmarshal(raw, &v) == nil {
			return v.size()
		}
	}
	// Unknown extensions, including structured multi-modal content.
	return int64(len(raw))
}

// Messages has a list of content blocks. Responses wraps that list in
// output items. Measure known text, not JSON keys or duplicated SSE envelopes.
func estimatedBlocks(raw json.RawMessage) int64 {
	return blockSize(raw, true)
}

func blockSize(raw json.RawMessage, nested bool) int64 {
	if len(raw) == 0 || raw[0] != '[' {
		return estimatedPayload(raw)
	}
	// Avoid allocating a slice of decoded blocks for a large upstream response.
	dec := json.NewDecoder(bytes.NewReader(raw))
	if _, err := dec.Token(); err != nil {
		return int64(len(raw))
	}
	var n int64
	for dec.More() {
		var block struct {
			Text, Thinking, Refusal, Arguments string
			Content, Input                     json.RawMessage
		}
		if dec.Decode(&block) != nil {
			return int64(len(raw))
		}
		n += int64(len(block.Text) + len(block.Thinking) + len(block.Refusal) + len(block.Arguments) + len(block.Input))
		if nested {
			n += blockSize(block.Content, false)
		} else {
			n += estimatedPayload(block.Content)
		}
	}
	return n
}

func failedEvent(name string) bool {
	return name == "error" || name == "response.failed" || name == "response.cancelled"
}

func (m *relayMeter) observe(data []byte, route Route, stream bool) bool {
	if len(data) == 0 || data[0] != '{' || (len(route.APIKey) >= 8 && bytes.Contains(data, []byte(route.APIKey))) {
		return false
	}
	var msg struct {
		Type, Status string
		Error        any
		Usage        *relayCounters
		Response     *struct {
			Usage  *relayCounters
			Error  any
			Status string
			Output json.RawMessage
		}
		Output, Delta, Message, Content json.RawMessage
		Choices                         []struct {
			Message, Delta json.RawMessage
			Finish         *string `json:"finish_reason"`
			Index          int
		}
	}
	if json.Unmarshal(data, &msg) != nil {
		return false
	}
	if msg.Type == "" {
		msg.Type = m.event
	}
	// A failed generation may still report billable tokens. Retain only
	// those counters, never the upstream diagnostic body.
	m.mergeUsage(msg.Usage, msg.Type == "message_start")
	if msg.Response != nil {
		m.mergeUsage(msg.Response.Usage, false)
		if msg.Response.Error != nil || msg.Response.Status == "failed" || msg.Response.Status == "cancelled" {
			return false
		}
	}
	if msg.Error != nil || failedEvent(msg.Type) || failedEvent(m.event) || msg.Status == "failed" || msg.Status == "cancelled" {
		return false
	}
	if route.Protocol == "anthropic" {
		switch msg.Type {
		case "ping":
			return true
		case "message_start":
			var start struct{ Usage *relayCounters }
			if json.Unmarshal(msg.Message, &start) != nil {
				return false
			}
			m.mergeUsage(start.Usage, true)
		case "message_stop":
			if !m.started {
				return false
			}
			m.complete = true
		}
		if !stream && m.counters.Output == nil {
			m.outputBytes += estimatedBlocks(msg.Content)
		}
	}
	for _, choice := range msg.Choices {
		if choice.Finish != nil && *choice.Finish != "" && (m.path == "/chat/completions" || m.path == "") {
			if *choice.Finish == "error" || *choice.Finish == "failed" {
				return false
			}
			if m.choices <= 1 {
				m.complete = true
			} else if choice.Index >= 0 && choice.Index < m.choices {
				if m.finished == nil {
					m.finished = make(map[int]bool)
				}
				m.finished[choice.Index] = true
				m.complete = len(m.finished) == m.choices
			}
		}
		m.outputBytes += estimatedPayload(choice.Message) + estimatedPayload(choice.Delta)
	}
	if stream {
		if m.path == "/responses" && (msg.Type == "response.completed" || msg.Type == "response.incomplete") {
			m.complete = true
			if msg.Response != nil && m.counters.Output == nil && m.outputBytes == 0 {
				m.outputBytes = estimatedBlocks(msg.Response.Output)
			}
		}
		m.outputBytes += estimatedPayload(msg.Delta)
	} else if m.counters.Output == nil {
		m.outputBytes += estimatedBlocks(msg.Output)
	}
	m.started = true
	return true
}

func (m *relayMeter) settle(r *relayRequest, u *Usage) {
	c := m.counters
	in, out := c.Input, c.Output
	if !m.started && in == nil && out == nil && c.Total == nil {
		return
	}
	estimatedOutput := min(r.maxOutput, (m.outputBytes+2)/3)
	if validCount(c.Total) {
		if in == nil && out == nil {
			// Embeddings have no output tokens. For generated text, keep the
			// known total while estimating its input/output split.
			n := min(*c.Total, estimatedOutput)
			if r.path == "/embeddings" {
				n = 0
			} else if *c.Total > 0 {
				u.Estimated = true
			}
			out = &n
		}
		if validCount(in) && !validCount(out) {
			n := *c.Total - *in
			out = &n
		}
		if validCount(out) && !validCount(in) {
			n := *c.Total - *out
			in = &n
		}
	}
	// Usage is authoritative. When missing, use a rough estimate of 3 bytes
	// per token, capped to the reservation, and mark the call for review.
	if validCount(in) {
		u.Input = *in
	} else {
		if m.started {
			u.Input = max(1, (r.maxInput-32+2)/3)
		}
		u.Estimated = true
	}
	if r.path == "/embeddings" {
		return
	}
	if r.path == "/messages" {
		// Cache hits and writes have different upstream rates. This gateway
		// has a single input price, so flag such bills as estimated.
		for _, count := range []*int64{c.CacheRead, c.CacheWrite} {
			if validCount(count) && *count > 0 {
				u.Input += *count
				u.Estimated = true
			}
		}
	}
	if validCount(out) && !m.initialOutput {
		u.Output = *out
	} else {
		u.Output = estimatedOutput
		if validCount(out) {
			u.Output = max(u.Output, *out)
		}
		u.Estimated = true
	}
}

func (r *relayRequest) receiveJSON(c *gin.Context, body io.Reader, u *Usage) {
	const maxResponse = 64 << 20
	data, err := io.ReadAll(io.LimitReader(body, maxResponse+1))
	var meter relayMeter
	if err != nil || len(data) > maxResponse || !meter.observe(bytes.TrimSpace(data), u.Route, false) {
		meter.settle(r, u)
		u.Status, u.Error = 502, "上游未返回有效 JSON 结果"
		relayError(c, u.Status, u.Error)
		return
	}
	meter.settle(r, u)
	c.Header("Content-Type", "application/json; charset=utf-8")
	c.Status(u.Status)
	if _, err := c.Writer.Write(data); err != nil {
		u.Status, u.Error = 499, "客户端中断"
	} else if r.transcript != nil {
		r.transcript.captureResponse(r.path, "", data, false)
	}
}

func (r *relayRequest) receiveStream(c *gin.Context, body io.Reader, u *Usage) {
	const maxEvent = 8 << 20
	meter := relayMeter{path: r.path, choices: r.choices}
	defer meter.settle(r, u)
	scan := bufio.NewScanner(body)
	scan.Buffer(make([]byte, 16<<10), maxEvent)
	var event string
	var data bytes.Buffer
	done := false
	flush := func() bool {
		defer data.Reset()
		if data.Len() == 0 {
			return !failedEvent(event)
		}
		line := bytes.TrimSpace(data.Bytes())
		done = bytes.Equal(line, []byte("[DONE]"))
		meter.event = event
		// A generic [DONE] must not hide a missing message_stop, missing
		// Responses terminal event, or an unfinished multi-choice chat.
		if done && (!meter.started || failedEvent(event) || (!meter.complete && (r.path != "/chat/completions" || r.choices > 1))) {
			return false
		}
		if !done && !meter.observe(line, u.Route, true) {
			return false
		}
		if !c.Writer.Written() {
			c.Header("Content-Type", "text/event-stream; charset=utf-8")
			c.Header("X-Accel-Buffering", "no")
			c.Status(u.Status)
		}
		if event != "" {
			if _, err := fmt.Fprintf(c.Writer, "event: %s\n", event); err != nil {
				return false
			}
		}
		for _, part := range bytes.Split(line, []byte("\n")) {
			if _, err := fmt.Fprintf(c.Writer, "data: %s\n", part); err != nil {
				return false
			}
		}
		if _, err := c.Writer.Write([]byte("\n")); err != nil {
			return false
		}
		c.Writer.Flush()
		if !done && r.transcript != nil {
			r.transcript.captureResponse(r.path, event, line, true)
		}
		return true
	}
	// Buffer a single SSE event, not the stream, so errors never expose raw
	// upstream diagnostics. Keep Responses event names and multi-line data.
	valid := true
	for scan.Scan() {
		line := scan.Bytes()
		switch {
		case len(line) == 0:
			valid = flush()
			event = ""
		case bytes.HasPrefix(line, []byte("event:")):
			if failedEvent(event) {
				valid = false
				break
			}
			event = strings.TrimSpace(string(line[6:]))
			valid = len(event) <= 128 && !strings.ContainsAny(event, "\r\n") && (u.Route.APIKey == "" || !strings.Contains(event, u.Route.APIKey))
		case bytes.HasPrefix(line, []byte("data:")):
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.Write(bytes.TrimPrefix(line[5:], []byte(" ")))
			valid = data.Len() <= maxEvent
		}
		if !valid || done || (r.path == "/messages" && meter.complete) {
			break
		}
	}
	if valid && scan.Err() == nil && flush() && (done || meter.complete) {
		return
	}
	if c.Request.Context().Err() != nil {
		u.Status, u.Error = 499, "客户端中断"
		return
	}
	u.Status, u.Error = 502, "上游流式响应中断或格式错误"
	if !c.Writer.Written() {
		relayError(c, u.Status, u.Error)
		return
	}
	// HTTP status is already committed. Signal failure in-band, never retry.
	if r.path == "/messages" {
		_, _ = c.Writer.Write([]byte("event: error\ndata: {\"type\":\"error\",\"error\":{\"message\":\"上游流式响应中断\",\"type\":\"api_error\"}}\n\n"))
	} else {
		_, _ = c.Writer.Write([]byte("data: {\"error\":{\"message\":\"上游流式响应中断\",\"type\":\"api_error\",\"code\":502}}\n\n"))
	}
	c.Writer.Flush()
}
