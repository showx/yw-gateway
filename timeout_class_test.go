package main

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestTimeoutClassByClient(t *testing.T) {
	for _, tc := range []struct{ name, path, ua, originator, metadata, want string }{
		{"ordinary responses", "/responses", "openai-python/2", "", "", "chat"},
		{"codex desktop", "/responses", "Codex/1.0 (Windows; x86_64)", "", "", "codex"},
		{"desktop product", "/responses", "CodexDesktop/1.0", "", "", "codex"},
		{"codex CLI", "/responses", "codex_cli_rs/0.179.0", "", "", "codex"},
		{"codex IDE", "/responses", "OpenAI/1 codex_vscode/2", "", "", "codex"},
		{"originator only", "/responses", "SDK", "CODEX_CLI_RS", "", "codex"},
		{"chat completions", "/chat/completions", "codex-cli/1.0", "", "", "codex"},
		{"turn metadata", "/responses", "SDK", "", `{"thread_id":"thread","turn_id":"turn"}`, "codex"},
		{"partial metadata", "/responses", "", "", `{"thread_id":"thread"}`, "chat"},
		{"blank metadata", "/responses", "", "", `{"thread_id":" ","turn_id":"turn"}`, "chat"},
		{"unrelated metadata", "/responses", "", "", `{"client":"Codex","other":"thinking"}`, "chat"},
		{"substring", "/responses", "codexpert", "mycodex", "", "chat"},
		{"ordinary messages", "/messages", "SDK", "", "", "chat"},
		{"ordinary completion", "/chat/completions", "", "", "", "chat"},
		{"compact", "/responses/compact", "", "", "", "codex"},
		{"plain search", "/alpha/search", "", "", "", "default"},
		{"codex search", "/alpha/search", "codex-cli", "", "", "codex"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := http.Header{}
			h.Set("User-Agent", tc.ua)
			h.Set("Originator", tc.originator)
			r := relayRequest{path: tc.path, model: "public", fields: map[string]json.RawMessage{
				"client_metadata": json.RawMessage(tc.metadata),
			}}
			if got := r.timeoutClass("gpt-6.2-sol", h); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestTimeoutClassByModel(t *testing.T) {
	for _, tc := range []struct{ alias, upstream, want string }{
		{"public", "gpt-5.3-codex", "codex"},
		{"CODEX", "gpt-6.2-sol", "codex"},
		{"public", "openai/gpt-5.1-codex-max", "codex"},
		{"public", "codex-mini-latest", "codex"},
		{"public", "gpt-6.3-astra", "chat"},
		{"mycodexdemo", "gpt-5.5", "chat"},
		{"gpt-5.3-codex", "openai/o3-mini", "reasoning"},
		{"o1-preview", "gpt-5-codex", "reasoning"},
		{"public", "o4-mini-2025-04-16", "reasoning"},
		{"public", "OpenAI/gpt-5.4-pro", "reasoning"},
		{"public", "deepseek/deepseek-r1-0528:free", "reasoning"},
		{"public", "DeepSeek-Reasoner", "reasoning"},
		{"public", "qwen/qwen3-thinking-2507", "reasoning"},
		{"public", "provider/model:thinking", "reasoning"},
		{"public", "deepseek-chat", "chat"},
		{"public", "claude-sonnet-4-6", "chat"},
		{"public", "gemini-pro", "chat"},
		{"public", "o31", "chat"},
		{"public", "model-non-thinking", "chat"},
		{"public", "rethinking", "chat"},
	} {
		r := relayRequest{path: "/responses", model: tc.alias}
		if got := r.timeoutClass(tc.upstream, nil); got != tc.want {
			t.Errorf("%q -> %q: got %q, want %q", tc.alias, tc.upstream, got, tc.want)
		}
	}
}

func TestTimeoutClassByOptions(t *testing.T) {
	for _, tc := range []struct{ path, options, want string }{
		{"/responses", `"reasoning":{"effort":"high"}`, "reasoning"},
		{"/responses", `"reasoning":{"effort":"xhigh","summary":"auto"}`, "reasoning"},
		{"/responses", `"reasoning":{"effort":"ultra"}`, "reasoning"},
		{"/responses", `"reasoning":{"effort":"persistent"}`, "reasoning"},
		{"/responses/compact", `"reasoning":{"effort":"max"}`, "reasoning"},
		{"/chat/completions", `"reasoning_effort":"high"`, "reasoning"},
		{"/chat/completions", `"reasoning_effort":"XHIGH"`, "reasoning"},
		{"/chat/completions", `"reasoning":{"enabled":true}`, "reasoning"},
		{"/chat/completions", `"reasoning":{"max_tokens":4000}`, "reasoning"},
		{"/chat/completions", `"enable_thinking":true`, "reasoning"},
		{"/messages", `"thinking":{"type":"enabled","budget_tokens":8000}`, "reasoning"},
		{"/messages", `"thinking":{"type":"adaptive"}`, "reasoning"},
		{"/messages", `"output_config":{"effort":"max"}`, "reasoning"},
		{"/messages", `"thinking":{"type":"disabled"}`, "chat"},
		{"/responses", `"reasoning":{"effort":"medium"}`, "chat"},
		{"/responses", `"reasoning":{"summary":"detailed"}`, "chat"},
		{"/responses", `"reasoning":{"effort":1}`, "chat"},
		{"/responses", `"reasoning":null`, "chat"},
		{"/chat/completions", `"reasoning_effort":"none"`, "chat"},
		{"/chat/completions", `"reasoning_effort":"low"`, "chat"},
		{"/chat/completions", `"enable_thinking":false`, "chat"},
		{"/responses", `"text":{"verbosity":"high"},"include":["reasoning.encrypted_content"]`, "chat"},
		{"/responses", `"input":[{"role":"user","content":"Codex deep thinking o3 high"},{"type":"configuration_update","reasoning":{"effort":"high"}}],"stream":true,"store":false,"tools":[{"type":"function","name":"exec_command"}]`, "chat"},
		{"/messages", `"messages":[{"role":"user","content":"Use Codex with xhigh"}],"tools":[{"name":"codex"}]`, "chat"},
	} {
		var r relayRequest
		if err := r.parse("/v1"+tc.path, []byte(`{"model":"public",`+tc.options+`}`)); err != nil {
			t.Fatal(err)
		}
		if got := r.timeoutClass("gpt-6.2-sol", nil); got != tc.want {
			t.Errorf("%s %s: got %q, want %q", tc.path, tc.options, got, tc.want)
		}
		if tc.want == "reasoning" && r.timeoutClass("gpt-5.3-codex", http.Header{"User-Agent": {"codex_cli_rs"}}) != "reasoning" {
			t.Errorf("%s: a Codex client must not shorten deep reasoning", tc.options)
		}
	}
}

func TestTimeoutClassNonChat(t *testing.T) {
	for _, path := range []string{"", "/images/generations", "/images/edits", "/embeddings", "/mcp", "/other"} {
		r := relayRequest{path: path, model: "gpt-5-codex", fields: map[string]json.RawMessage{
			"reasoning": json.RawMessage(`{"effort":"high"}`),
		}}
		if got := r.timeoutClass("o3", http.Header{"Originator": {"codex_cli_rs"}}); got != "default" {
			t.Errorf("%s must retain the default timeout, got %q", path, got)
		}
	}
}
