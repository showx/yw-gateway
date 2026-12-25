package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Exercise the employee API through the real router and test database.
// All model traffic terminates in this process.
func TestNativeEmployeeToolsMySQL(t *testing.T) {
	a := integrationApp(t)
	a.network.running = true
	create := func(v any) {
		t.Helper()
		if err := a.db.Create(v).Error; err != nil {
			t.Fatal(err)
		}
	}
	ch := Channel{Name: "account", Protocol: "openai", ChatProfile: "fixture", AuthType: "chatgpt", Enabled: true}
	create(&ch)
	create(&Model{Name: "public", UpstreamModel: "chat", ChannelID: ch.ID, Enabled: true, InputPrice: 1, OutputPrice: 2})
	emp := Employee{Name: "employee", ChannelIDs: []uint64{ch.ID}, Enabled: true}
	create(&emp)
	key, err := createKey(a.db, emp.ID, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	router := a.router()
	var calls []string
	a.codexRequest = func(ctx context.Context, profile, path string, body []byte, h http.Header) (*http.Response, error) {
		calls = append(calls, path)
		raw := string(body)
		if profile != "fixture" || strings.Contains(raw, key) || h.Get("Authorization") != "" {
			t.Fatal("wrong auth scope")
		}
		switch path {
		case "/responses":
			if !strings.Contains(raw, "new_provider_tool") || !strings.Contains(raw, `"model":"chat"`) {
				t.Fatal("lost tool or model")
			}
			return nativeResponse(200, "text/event-stream", nativeEvents), nil
		case "/alpha/search":
			return nativeResponse(200, "application/json", `{"output":"ok","usage":{"input_tokens":1,"output_tokens":2}}`), nil
		case "/images/generations", "/images/edits":
			if !strings.Contains(raw, `"model":"gpt-image-2"`) || (path == "/images/edits") != strings.Contains(raw, mcpTestPNG) {
				t.Fatal("wrong image request")
			}
			return nativeResponse(200, "application/json", `{"data":[{"b64_json":"`+mcpTestPNG+`"}],"usage":{"input_tokens":11,"output_tokens":17}}`), nil
		default:
			t.Fatal("unexpected path", path)
		}
		return nil, nil
	}
	post := func(path, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "http://127.0.0.1:27831/v1"+path, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:3333"
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)
		if rec.Code != want || strings.Contains(rec.Body.String(), key) {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
		return rec
	}
	withImage := strings.Replace(nativeToolBody, `"stream":true`, `"stream":true,"client_metadata":{"thread_id":"th","turn_id":"turn"}`, 1)
	post("/responses", strings.Replace(withImage, "base64,AQ==", "base64,"+mcpTestPNG, 1), 200)
	post("/alpha/search", `{"model":"public","commands":{"search_query":[{"q":"test"}]}}`, 200)
	const mcp = "/mcp?model=public"
	const call = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"imagegen","arguments":{"prompt":"test"}}}`
	edit := strings.Replace(call, `"prompt":"test"`, `"prompt":"edit","images":["data:image/png;base64,`+mcpTestPNG+`"]`, 1)
	const reference = `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"imagegen",
		"_meta":{"threadId":"th","sessionId":"th","x-codex-turn-metadata":{"thread_id":"th","session_id":"th","turn_id":"turn"}},
		"arguments":{"prompt":"edit","num_last_images_to_include":1}}}`
	for _, body := range []string{call, edit, reference} {
		rec := post(mcp, body, 200)
		if !strings.Contains(rec.Body.String(), mcpTestPNG) {
			t.Fatal(rec.Body)
		}
		var stored Call
		if err := a.db.Where("request_id=?", rec.Header().Get("X-Request-Id")).First(&stored).Error; err != nil || stored.Status != 200 ||
			stored.EmployeeID != emp.ID || stored.ChannelID != ch.ID || stored.Model != "public" || stored.UpstreamModel != "gpt-image-2" ||
			stored.InputTokens != 11 || stored.OutputTokens != 17 || stored.Amount != 45000 || stored.Held != 0 {
			t.Fatalf("wrong accounting: %+v %v", stored, err)
		}
	}
	if err := a.db.Model(&emp).Update("daily", 1).Error; err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(post(mcp, call, 200).Body.String(), `"isError":true`) {
		t.Fatal("budget ignored")
	}
	if err := a.db.Model(&ch).Update("enabled", false).Error; err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(post(mcp, call, 200).Body.String(), `"isError":true`) {
		t.Fatal("disabled channel used")
	}
	post("/responses", nativeToolBody, 404)
	if err := a.db.Model(&emp).Update("enabled", false).Error; err != nil {
		t.Fatal(err)
	}
	post(mcp, call, 401)
	if strings.Join(calls, ",") != "/responses,/alpha/search,/images/generations,/images/edits,/images/edits" {
		t.Fatal(calls)
	}
}
