package main

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
)

// Match product names such as codex_cli_rs and gpt-5.3-codex without
// treating arbitrary substrings like "codexpert" as a coding client.
var codexMarker = regexp.MustCompile(`(?i)(^|[^a-z0-9])codex(app|desktop|cli)?([^a-z0-9]|$)`)

// A provider prefix or a dated version does not change the model family.
var reasoningFamily = regexp.MustCompile(`(^|/)(o1|o3|o4-mini|deepseek-r1|deepseek-reasoner|gpt-[56](\.[0-9]+)?-pro)([-_:]|$)`)
var reasoningVariant = regexp.MustCompile(`(^|[-_:/])(thinking|reasoning|deep-research)(-[0-9-]+)?(:[a-z0-9-]+)?$`)

func reasoningModel(model string) bool {
	model = strings.ToLower(strings.TrimSpace(model))
	return reasoningFamily.MatchString(model) ||
		(!strings.Contains(model, "non-thinking") && !strings.Contains(model, "non-reasoning") && reasoningVariant.MatchString(model))
}

func deepEffort(effort string) bool {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "high", "xhigh", "max", "ultra", "persistent":
		return true
	}
	return false
}

func (r *relayRequest) deepThinking() bool {
	var effort string
	if raw := r.fields["reasoning_effort"]; len(raw) > 0 && json.Unmarshal(raw, &effort) == nil && deepEffort(effort) {
		return true
	}
	var reasoning struct {
		Effort    string
		Enabled   bool
		MaxTokens int64 `json:"max_tokens"`
	}
	if raw := r.fields["reasoning"]; len(raw) > 0 && json.Unmarshal(raw, &reasoning) == nil {
		if deepEffort(reasoning.Effort) || reasoning.Effort == "" && (reasoning.Enabled || reasoning.MaxTokens > 0) {
			return true
		}
	}
	var thinking struct{ Type string }
	if raw := r.fields["thinking"]; len(raw) > 0 && json.Unmarshal(raw, &thinking) == nil {
		switch strings.ToLower(thinking.Type) {
		case "enabled", "adaptive":
			return true
		}
	}
	if string(r.fields["enable_thinking"]) == "true" {
		return true
	}
	var output struct{ Effort string }
	raw := r.fields["output_config"]
	return r.path == "/messages" && len(raw) > 0 && json.Unmarshal(raw, &output) == nil && deepEffort(output.Effort)
}

func (r *relayRequest) codexClient(headers http.Header) bool {
	if codexMarker.MatchString(headers.Get("User-Agent")) || codexMarker.MatchString(headers.Get("Originator")) {
		return true
	}
	// The same turn identifiers used by offerCodexImages survive clients
	// that replace the User-Agent with a generic SDK identifier.
	var md struct {
		Thread string `json:"thread_id"`
		Turn   string `json:"turn_id"`
	}
	raw := r.fields["client_metadata"]
	return len(raw) > 0 && json.Unmarshal(raw, &md) == nil && strings.TrimSpace(md.Thread) != "" && strings.TrimSpace(md.Turn) != ""
}

// Only explicit client, model and generation options select a longer
// deadline. Never inspect prompts, prior turns, attachments or tool schemas.
func (r *relayRequest) timeoutClass(upstreamModel string, headers http.Header) string {
	switch r.path {
	case "/chat/completions", "/messages", "/responses", "/responses/compact":
		if r.deepThinking() || reasoningModel(upstreamModel) || reasoningModel(r.model) {
			return "reasoning"
		}
	case "/alpha/search":
		// Standalone search can be part of a Codex turn.
	default:
		return "default"
	}
	if r.path == "/responses/compact" || r.codexClient(headers) || codexMarker.MatchString(upstreamModel) || codexMarker.MatchString(r.model) {
		return "codex"
	}
	if r.path == "/alpha/search" {
		return "default"
	}
	return "chat"
}
