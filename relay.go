package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

type Usage struct {
	timing    *requestTiming
	quota     *Limits
	profile   profileObservation
	Uncertain bool
	Route     Route
	// Input includes both cache buckets. An unreported side is zero and
	// flagged separately so a known counter on the other side is still usable.
	Input, Output                   int64
	CacheRead, CacheWrite           int64
	InputEstimated, OutputEstimated bool
	Status                          int
	Error                           string
	Estimated                       bool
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
	timing := newRequestTiming()
	generation, types := a.transcripts.snapshot()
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
		status, message := employeeKeyFailure(err)
		relayError(c, status, message)
		return
	}
	p.Local = chatGPTDirect(c.Request, false)
	timing.AuthMS = timing.checkpoint(time.Now())
	list := c.Request.Method == http.MethodGet && c.Request.URL.Path == "/v1/models"
	var r relayRequest
	if !list {
		reader := relayBodyReader{active: &a.largeBodyBytes}
		defer reader.release()
		body, ok := reader.readBody(c, id, a.relayBodyLimit(c.Request.URL.Path))
		if !ok {
			return
		}
		if err = r.parse(c.Request.URL.Path, body); err != nil {
			relayError(c, 400, err.Error())
			return
		}
	}
	timing.BodyMS = timing.checkpoint(time.Now())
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
	if routes[0].ChatProfile != "" && r.path == "/responses" {
		r.offerCodexImages(c.Request, &a.generated)
		if r.hostedImages != nil && r.hostedImages.redisplay {
			// Still re-check the employee, key and channel. No model request.
			r.maxInput, r.maxOutput = 0, 0
			routes[0].chatAccount = ""
		}
	}
	timing.RouteMS = timing.checkpoint(time.Now())
	finish, status, err := a.reserve(p, routes, r.maxInput, r.maxOutput, id)
	if err != nil {
		setLimitRetry(c, err)
		relayError(c, status, err.Error())
		return
	}
	timing.ReserveMS = timing.checkpoint(time.Now())
	result := Usage{Route: routes[0], Status: 502, Error: "转发中断", timing: timing}
	defer func() {
		timing.complete(time.Now())
		if c.Writer.Written() {
			timing.ResponseStatus = c.Writer.Status()
		}
		if result.Route.ChatProfile != "" {
			timing.Probe = a.network.near(timing.started)
		}
		finish(result)
		a.saveTranscript(id, generation, r.transcript, key, result.Route.APIKey)
		if result.Route.ChatProfile != "" {
			a.observeProfileUsage(result)
		}
	}()
	class := r.timeoutClass(routes[0].UpstreamModel, c.Request.Header)
	defer a.trackRequest(timing, id, p.EmployeeName, r.model, class)()
	if generation != 0 && (r.path == "/responses" || r.path == "/chat/completions" || r.path == "/messages") {
		r.transcript = &callTranscript{types: types}
		r.transcript.captureInput(&r)
	}
	if routes[0].ChatProfile != "" {
		a.network.onRequest()
		r.codexTimeout = time.Duration(timing.TimeoutSeconds) * time.Second
		r.chatGPTDefaultKiB = a.chatGPTOutputLimit().MaxKiB
		if r.nativeCodexRequest() {
			a.imageRefs.remember(p, routes[0], &r)
			r.forwardCodex(c, routes[0], &result, a.codexRequest)
		} else {
			r.forwardChatGPT(c, routes[0], id, &result)
		}
		return
	}
	r.observeLimits = a.observeLimits
	r.breakers = &a.breakers
	r.forward(c, a.client, routes, id, &result)
}

type relayRequest struct {
	hostedImages        *codexImageStream
	transcript          *callTranscript
	breakers            *channelBreakers
	codexTimeout        time.Duration
	chatGPTDefaultKiB   int
	outputLimitField    string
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
	case "/responses/compact", "/alpha/search", "/images/generations", "/images/edits":
		if r.stream {
			return errors.New("此接口只接受同步 JSON 请求")
		}
	default:
		return errors.New("不支持此接口")
	}
	if raw := r.fields[limit]; raw == nil || string(raw) == "null" {
		// This is the token reservation. The ChatGPT relay has a separate
		// byte limit, which must not change admission for short requests.
		r.maxOutput = 4096
	} else if json.Unmarshal(raw, &r.maxOutput) != nil || r.maxOutput < 1 || r.maxOutput > 1<<24 {
		return fmt.Errorf("%s 必须是有效的正整数", limit)
	} else {
		r.outputLimitField = limit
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
	var cancel context.CancelFunc
	if t := u.timing; t != nil && t.TimeoutSeconds > 0 {
		// One absolute deadline covers every attempt, body read and stream.
		// Reuse the connection pool without changing concurrent callers or
		// imposing the discovery client's shorter timeout on long requests.
		ctx, cancel = context.WithTimeout(ctx, time.Duration(t.TimeoutSeconds)*time.Second)
		defer cancel()
		original := c.Request
		c.Request = original.WithContext(ctx)
		defer func() { c.Request = original }()
		client = &http.Client{Transport: client.Transport, CheckRedirect: client.CheckRedirect, Jar: client.Jar}
	}
	skipped, retryAfter := 0, 0
	for i, route := range routes {
		if ctx.Err() != nil {
			u.transportFailure(ctx, ctx.Err())
			if u.Status == 499 {
				return
			}
			break
		}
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
		obs := newHTTPObservation(route.ChannelID)
		resp, err := client.Do(req.WithContext(httptrace.WithClientTrace(ctx, obs.trace())))
		if err != nil {
			connected := obs.connected()
			u.timing.attempt(obs.snapshot(0))
			if connected {
				u.Uncertain = true
			}
			// A subsequent route can supersede a failed connection attempt.
			if hasNext && !connected && ctx.Err() == nil {
				trial.finish(502, false)
				u.Status, u.Error = 502, "上游连接失败或超时"
				continue
			}
			if !u.transportFailure(ctx, err) {
				u.Status, u.Error = 502, "上游连接失败"
			}
			if u.Status == 499 {
				return
			}
			// A timeout after sending the request is ambiguous. Retrying can double bill.
			trial.finish(u.Status, connected)
			break
		}
		status := resp.StatusCode
		if r.observeLimits != nil && (status == 429 || status >= 200 && status < 300) {
			r.observeLimits(route, resp.Header)
		}
		if status < 200 || status >= 300 {
			resp.Body.Close()
			u.timing.attempt(obs.snapshot(status))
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
		if u.Status == 499 && cancel != nil {
			// Write failure is observable before the inbound socket reports
			// cancellation. Signal the upstream before closing its body.
			cancel()
		}
		u.timing.attempt(obs.snapshot(status))
		if u.Status >= 400 && (u.Estimated || u.Input == 0 && u.Output == 0) {
			u.Uncertain = true
		}
		if ctx.Err() == nil || u.Status == 504 {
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

// An absent counter is nil, an explicit zero is valid, and a malformed
// counter is negative. Bad metadata must neither break a valid reply nor
// silently turn a malformed cache discount into a full-price charge.
type tokenCount int64

const tokenCountLimit = 1 << 34

func (n *tokenCount) UnmarshalJSON(data []byte) error {
	v, err := strconv.ParseInt(string(data), 10, 64)
	if err != nil || v < 0 || v >= tokenCountLimit {
		v = -1
	}
	*n = tokenCount(v)
	return nil
}

func (n *tokenCount) value() int64 {
	if n == nil {
		return 0
	}
	return int64(*n)
}

type cacheDetails struct {
	Read     *tokenCount `json:"cached_tokens"`
	Write    *tokenCount `json:"cache_write_tokens"`
	Creation *tokenCount `json:"cache_creation_tokens"`
}

type relayCounters struct {
	Prompt     *tokenCount `json:"prompt_tokens"`
	Completion *tokenCount `json:"completion_tokens"`
	Input      *tokenCount `json:"input_tokens"`
	Output     *tokenCount `json:"output_tokens"`
	Total      *tokenCount `json:"total_tokens"`

	InputDetails     cacheDetails `json:"input_tokens_details"`
	PromptDetails    cacheDetails `json:"prompt_tokens_details"`
	CacheRead        *tokenCount  `json:"cache_read_input_tokens"`
	CacheWrite       *tokenCount  `json:"cache_creation_input_tokens"`
	ReadTokens       *tokenCount  `json:"cache_read_tokens"`
	Cached           *tokenCount  `json:"cached_tokens"`
	CachedInput      *tokenCount  `json:"cached_input_tokens"`
	PromptHit        *tokenCount  `json:"prompt_cache_hit_tokens"`
	WriteTokens      *tokenCount  `json:"cache_write_tokens"`
	WriteInputTokens *tokenCount  `json:"cache_write_input_tokens"`
	CreationTokens   *tokenCount  `json:"cache_creation_tokens"`
	Creation         struct {
		Short *tokenCount `json:"ephemeral_5m_input_tokens"`
		Long  *tokenCount `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation"`
}

func (c *relayCounters) UnmarshalJSON(data []byte) error {
	// All non-scalar usage fields here describe input. If a proxy sends a
	// malformed details object, still forward the response and retain any
	// separately reported output counter.
	type fields relayCounters
	if err := json.Unmarshal(data, (*fields)(c)); err != nil {
		invalid := tokenCount(-1)
		c.Input = &invalid
	}
	return nil
}

type relayMeter struct {
	counters           relayCounters
	profileRejected    bool
	outputBytes        int64
	started, complete  bool
	incomplete         bool
	initialOutput      bool
	path, event, phase string
	choices            int
	finished           map[int]bool
}

// Streams can repeat cumulative counters or send each field separately.
// The last available value for each counter wins, including an explicit zero.
// Alternate spellings report the same bucket, so never sum aliases.
func (m *relayMeter) mergeUsage(v *relayCounters, initial bool) {
	if v == nil {
		return
	}
	c := &m.counters
	c.Input = cmp.Or(v.Input, v.Prompt, c.Input)
	if out := cmp.Or(v.Output, v.Completion); out != nil {
		c.Output = out
		m.initialOutput = initial
	}
	c.Total = cmp.Or(v.Total, c.Total)
	c.CacheRead = cmp.Or(v.InputDetails.Read, v.PromptDetails.Read, v.CacheRead, v.ReadTokens, v.Cached, v.CachedInput, v.PromptHit, c.CacheRead)
	c.CacheWrite = cmp.Or(v.InputDetails.Write, v.PromptDetails.Write, v.InputDetails.Creation, v.PromptDetails.Creation,
		v.WriteTokens, v.CacheWrite, v.WriteInputTokens, v.CreationTokens, c.CacheWrite)
	// Anthropic's TTL breakdown is a fallback when the aggregate is absent.
	c.Creation.Short = cmp.Or(v.Creation.Short, c.Creation.Short)
	c.Creation.Long = cmp.Or(v.Creation.Long, c.Creation.Long)
}

func (c *relayCounters) cacheWriteTokens() int64 {
	if c.CacheWrite != nil {
		return c.CacheWrite.value()
	}
	short, long := c.Creation.Short.value(), c.Creation.Long.value()
	if short < 0 || long < 0 {
		return -1
	}
	return short + long
}

// Stream timing ignores JSON envelopes and role-only events. Payload length
// is used exclusively to detect when output arrives, never to compute a fee.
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
	size, _ := measuredPayload(raw)
	return size
}

// Classify only actual deltas. In particular, keep-alives, empty control
// frames and metadata must not reset the silence clock.
func measuredPayload(raw json.RawMessage) (int64, string) {
	if len(raw) == 0 || string(raw) == "null" {
		return 0, ""
	}
	if raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return int64(len(s)), "output"
		}
	}
	if raw[0] == '{' {
		var v relayMessage
		if json.Unmarshal(raw, &v) == nil {
			switch {
			case v.Content != "" || v.Text != "" || v.Refusal != "":
				return v.size(), "output"
			case v.Reasoning != "" || v.ReasoningContent != "" || v.Thinking != "":
				return v.size(), "reasoning"
			default:
				return v.size(), "tool"
			}
		}
	}
	// Unknown extensions, including structured multi-modal content.
	return int64(len(raw)), "output"
}

func (m *relayMeter) observeDelta(raw json.RawMessage, event string) {
	n, phase := measuredPayload(raw)
	if n == 0 {
		return
	}
	m.outputBytes += n
	switch event {
	case "response.reasoning.delta", "response.reasoning_text.delta", "response.reasoning_summary_text.delta":
		phase = "reasoning"
	case "response.function_call_arguments.delta", "response.custom_tool_call_input.delta", "response.code_interpreter_call_code.delta":
		phase = "tool"
	}
	m.phase = phase
}

func completedItemPhase(raw json.RawMessage) string {
	var item struct {
		Type                   string
		Content, Summary       json.RawMessage
		Name, Arguments, Input string
	}
	if json.Unmarshal(raw, &item) != nil {
		return ""
	}
	switch item.Type {
	case "reasoning":
		if estimatedBlocks(item.Summary) > 0 || estimatedBlocks(item.Content) > 0 {
			return "reasoning"
		}
	case "function_call", "custom_tool_call":
		if item.Name != "" || item.Arguments != "" || item.Input != "" {
			return "tool"
		}
	case "message":
		if estimatedBlocks(item.Content) > 0 {
			return "output"
		}
	}
	return ""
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
	m.phase = ""
	if len(data) == 0 || data[0] != '{' || (len(route.APIKey) >= 8 && bytes.Contains(data, []byte(route.APIKey))) {
		return false
	}
	var msg struct {
		Type, Status string
		StopReason   string `json:"stop_reason"`
		Error        any
		Usage        *relayCounters
		Response     *struct {
			Usage  *relayCounters
			Error  any
			Status string
			Output json.RawMessage
		}
		Delta, Message, Item json.RawMessage
		Choices              []struct {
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
			m.profileRejected = route.ChatProfile != "" && chatGPTAuthError(data)
			return false
		}
	}
	if msg.Error != nil || failedEvent(msg.Type) || failedEvent(m.event) || msg.Status == "failed" || msg.Status == "cancelled" {
		m.profileRejected = route.ChatProfile != "" && chatGPTAuthError(data)
		return false
	}
	if route.Protocol == "anthropic" {
		// Synchronous Messages puts the reason at the top level. SSE
		// carries it in a delta before the final message_stop.
		if msg.Type == "message_delta" {
			var delta struct {
				StopReason string `json:"stop_reason"`
			}
			if json.Unmarshal(msg.Delta, &delta) == nil && delta.StopReason != "" {
				msg.StopReason = delta.StopReason
			}
		}
		if msg.StopReason == "max_tokens" || msg.StopReason == "model_context_window_exceeded" {
			m.incomplete = true
		}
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
	}
	for _, choice := range msg.Choices {
		if choice.Finish != nil && *choice.Finish != "" && (m.path == "/chat/completions" || m.path == "") {
			if *choice.Finish == "error" || *choice.Finish == "failed" {
				return false
			}
			// A later choice or usage-only trailer must not erase a cut-off reply.
			if *choice.Finish == "length" || *choice.Finish == "content_filter" {
				m.incomplete = true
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
		if stream {
			m.observeDelta(choice.Message, "")
			m.observeDelta(choice.Delta, "")
		}
	}
	if !stream && m.path == "/responses" {
		m.incomplete = msg.Status == "incomplete" || msg.Type == "response.incomplete" ||
			(msg.Response != nil && msg.Response.Status == "incomplete")
	}
	if stream {
		if m.path == "/responses" && (msg.Type == "response.completed" || msg.Type == "response.incomplete") {
			m.complete = true
			m.incomplete = msg.Type == "response.incomplete" || (msg.Response != nil && msg.Response.Status == "incomplete")
			if msg.Response != nil && m.counters.Output == nil && m.outputBytes == 0 {
				m.outputBytes = estimatedBlocks(msg.Response.Output)
				if m.outputBytes > 0 {
					m.phase = "output"
				}
			}
		}
		if msg.Type == "response.output_item.done" {
			m.phase = completedItemPhase(msg.Item)
		}
		m.observeDelta(msg.Delta, msg.Type)
	}
	m.started = true
	return true
}

func (m *relayMeter) settle(r *relayRequest, u *Usage) {
	if m.profileRejected {
		u.profile.failure = errProfileRejected.Error()
	}
	c := &m.counters
	if !m.started && *c == (relayCounters{}) {
		return
	}
	read, write := c.CacheRead.value(), c.cacheWriteTokens()
	in, out := c.Input.value(), c.Output.value()
	knownIn, knownOut := c.Input != nil && in >= 0, c.Output != nil && out >= 0 && !m.initialOutput
	// OpenAI reports gross input, whereas Messages reports only uncached
	// input. Normalize before inferring a missing side from an exact total.
	if r.path == "/messages" {
		in += read + write
	}
	if r.path == "/embeddings" {
		out, knownOut = 0, true
	}
	// A total alone cannot determine the input/output price split for
	// generation. Keep only known sides. Never substitute request bytes,
	// output bytes or the reservation, even after a partially received SSE.
	if total := c.Total.value(); c.Total != nil && total >= 0 {
		switch {
		case c.Input == nil && knownOut && total >= out:
			in, knownIn = total-out, true
		case c.Output == nil && !knownOut && knownIn && total >= in && read >= 0 && write >= 0 && read+write <= in:
			out, knownOut = total-in, true
		}
	}
	u.Input, u.Output, u.CacheRead, u.CacheWrite = in, out, read, write
	u.InputEstimated, u.OutputEstimated = !knownIn, !knownOut
	u.excludeEstimates()
}

func (r *relayRequest) receiveJSON(c *gin.Context, body io.Reader, u *Usage) {
	const maxResponse = 64 << 20
	data, err := io.ReadAll(io.LimitReader(body, maxResponse+1))
	meter := relayMeter{path: r.path, choices: r.choices}
	if err != nil || len(data) > maxResponse || !meter.observe(bytes.TrimSpace(data), u.Route, false) {
		meter.settle(r, u)
		if err == nil || !u.transportFailure(c.Request.Context(), err) {
			u.Status, u.Error = 502, "上游未返回有效 JSON 结果"
		}
		if u.Status != 499 {
			relayError(c, u.Status, u.Error)
		}
		return
	}
	meter.settle(r, u)
	if !writeRelayJSON(c, data, u) {
		return
	}
	if r.path == "/responses" || r.path == "/chat/completions" || r.path == "/messages" {
		meter.recordEnd(u)
	}
	if r.transcript != nil {
		r.transcript.captureResponse(r.path, "", data, false)
	}
}

// Streaming clients and synchronous Codex clients must observe the same SSE
// boundaries, event names and errors. Retain at most one event between reads.
type relayEventScanner struct {
	lines   *bufio.Scanner
	limit   int
	key     string
	first   bool
	invalid bool
	name    string
	data    bytes.Buffer
}

func newRelayEventScanner(body io.Reader, limit int, key string) *relayEventScanner {
	lines := bufio.NewScanner(body)
	lines.Buffer(make([]byte, min(16<<10, limit)), limit)
	return &relayEventScanner{lines: lines, limit: limit, key: key, first: true}
}

func (s *relayEventScanner) next() bool {
	s.name = ""
	s.data.Reset()
	for s.lines.Scan() {
		line := s.lines.Bytes()
		if s.first {
			line = bytes.TrimPrefix(line, []byte("\xef\xbb\xbf"))
			s.first = false
		}
		switch {
		case len(line) == 0:
			if s.data.Len() > 0 {
				return true
			}
			s.invalid = failedEvent(s.name)
			s.name = ""
		case bytes.HasPrefix(line, []byte("event:")):
			// Do not let another field overwrite an explicit error.
			s.invalid = failedEvent(s.name)
			name := bytes.TrimSpace(line[6:])
			if len(name) > 128 || bytes.ContainsAny(name, "\r\n") || (s.key != "" && bytes.Contains(name, []byte(s.key))) {
				s.invalid = true
			} else {
				s.name = string(name)
			}
		case bytes.HasPrefix(line, []byte("data:")):
			part := bytes.TrimPrefix(line[5:], []byte(" "))
			size := s.data.Len() + len(part)
			if s.data.Len() > 0 {
				size++ // newline separating data fields
			}
			if size > s.limit {
				s.invalid = true
			} else {
				if s.data.Len() > 0 {
					s.data.WriteByte('\n')
				}
				s.data.Write(part)
			}
		}
		if s.invalid {
			return false
		}
	}
	// Accept the final frame without a blank line only on clean EOF.
	s.invalid = s.data.Len() == 0 && failedEvent(s.name)
	return s.lines.Err() == nil && s.data.Len() > 0
}

func (r *relayRequest) receiveStream(c *gin.Context, body io.Reader, u *Usage) {
	maxEvent := 8 << 20
	if r.path == "/responses" {
		// Images and several completed tool calls can arrive in one event.
		maxEvent = 64 << 20
	}
	meter := relayMeter{path: r.path, choices: r.choices}
	defer meter.settle(r, u)
	scan := newRelayEventScanner(body, maxEvent, u.Route.APIKey)
	done := false
	writeFailed := func() bool {
		u.writeFailed()
		return false
	}
	flush := func(event string, line []byte) bool {
		sourceEvent := line
		done = bytes.Equal(line, []byte("[DONE]"))
		meter.event = event
		// A generic [DONE] must not hide a missing message_stop, missing
		// Responses terminal event, or an unfinished multi-choice chat.
		if done && (!meter.started || failedEvent(event) || (!meter.complete && (r.path != "/chat/completions" || r.choices > 1))) {
			return false
		}
		if !done {
			if !meter.observe(line, u.Route, true) {
				return false
			}
			// A role announcement, heartbeat or usage-only event isn't output.
			if meter.phase != "" {
				u.timing.outputPhase(time.Now(), meter.phase)
			}
			if r.hostedImages != nil {
				var err error
				line, err = r.hostedImages.process(c, event, line)
				if errors.Is(err, errClientWrite) {
					return writeFailed()
				}
				if err != nil {
					return false
				}
			}
		}
		if !c.Writer.Written() {
			c.Header("Content-Type", "text/event-stream; charset=utf-8")
			c.Header("X-Accel-Buffering", "no")
			c.Status(u.Status)
		}
		if event != "" {
			if _, err := fmt.Fprintf(c.Writer, "event: %s\n", event); err != nil {
				return writeFailed()
			}
		}
		for _, part := range bytes.Split(line, []byte("\n")) {
			if _, err := fmt.Fprintf(c.Writer, "data: %s\n", part); err != nil {
				return writeFailed()
			}
		}
		if _, err := c.Writer.Write([]byte("\n")); err != nil || flushRelay(c.Writer) != nil {
			return writeFailed()
		}
		if !done && r.transcript != nil {
			r.transcript.captureResponse(r.path, event, sourceEvent, true)
		}
		return true
	}
	valid := true
	for scan.next() {
		valid = flush(scan.name, bytes.TrimSpace(scan.data.Bytes()))
		if !valid || done || (r.path == "/messages" && meter.complete) {
			break
		}
		// Native ChatGPT Responses clients can close immediately after the
		// terminal event. Once forwarded, do not wait for an upstream EOF
		// that may race the client disconnect. Preserve API-key trailers.
		if r.path == "/responses" && u.Route.ChatProfile != "" && meter.complete {
			meter.recordEnd(u)
			return
		}
	}
	valid = valid && !scan.invalid
	if valid && scan.lines.Err() == nil && (done || meter.complete) {
		meter.recordEnd(u)
		return
	}
	if u.Status == 499 {
		return
	}
	if !valid || !u.transportFailure(c.Request.Context(), scan.lines.Err()) {
		u.Status, u.Error = 502, "上游流式响应中断或格式错误"
		u.end("upstream_interrupted")
	}
	if u.Status == 499 {
		return
	}
	if !c.Writer.Written() {
		relayError(c, u.Status, u.Error)
		return
	}
	// HTTP status is already committed. Signal failure in-band, never retry.
	payload := gin.H{"message": u.Error, "type": "api_error"}
	if r.path == "/messages" {
		data, _ := json.Marshal(gin.H{"type": "error", "error": payload})
		_, _ = fmt.Fprintf(c.Writer, "event: error\ndata: %s\n\n", data)
	} else {
		payload["code"] = u.Status
		data, _ := json.Marshal(gin.H{"error": payload})
		_, _ = fmt.Fprintf(c.Writer, "data: %s\n\n", data)
	}
	c.Writer.Flush()
}
