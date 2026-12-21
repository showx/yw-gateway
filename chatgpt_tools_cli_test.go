package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// Only the login check and provider identity are simulated. The CLI must
// accept the real isolation settings, tools, history and turn parameters.
type localToolCLI struct{ *codexRPC }

func (p localToolCLI) Call(method string, params, result any) error {
	switch method {
	case "account/read":
		return json.Unmarshal([]byte(`{"account":{"type":"chatgpt"}}`), result)
	case "thread/start":
		args := params.(gin.H)
		if args["modelProvider"] != "openai" {
			return fmt.Errorf("unexpected provider %v", args["modelProvider"])
		}
		args["modelProvider"] = "localmock"
		var reply map[string]json.RawMessage
		if err := p.codexRPC.Call(method, args, &reply); err != nil {
			return err
		}
		if string(reply["modelProvider"]) != `"localmock"` {
			return fmt.Errorf("CLI did not select the local test provider")
		}
		reply["modelProvider"] = json.RawMessage(`"openai"`)
		data, err := json.Marshal(reply)
		if err != nil {
			return err
		}
		return json.Unmarshal(data, result)
	}
	return p.codexRPC.Call(method, params, result)
}

func TestChatGPTToolsCLI(t *testing.T) {
	if os.Getenv("YW_CHECK_CODEX_TOOLS") != "1" {
		t.Skip("requires a local Codex CLI with isolatedDynamicTools")
	}
	root := t.TempDir()
	t.Chdir(root)
	for _, key := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "CODEX_HOME"} {
		t.Setenv(key, root)
	}
	for _, key := range []string{"HTTPS_PROXY", "HTTP_PROXY", "ALL_PROXY"} {
		t.Setenv(key, "http://127.0.0.1:1")
	}
	t.Setenv("NO_PROXY", "localhost,127.0.0.1,::1")

	const arguments = `{"cmd":"echo test"}`
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/responses" || r.Header.Get("Authorization") != "" {
			t.Errorf("unexpected request to local model: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		type tool struct{ Type, Name string }
		var body struct {
			Tools []tool
			Input []struct {
				Type, Name, Arguments, Output string
				CallID                        string `json:"call_id"`
				Tools                         []tool
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		tools := body.Tools
		for _, input := range body.Input {
			if input.Type == "additional_tools" {
				tools = append(tools, input.Tools...)
			}
		}
		if len(tools) != 1 || tools[0].Type != "function" || !strings.HasPrefix(tools[0].Name, "yw_client_") {
			t.Errorf("unexpected tools in isolated thread: %+v", tools)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var item gin.H
		switch requests.Add(1) {
		case 1:
			item = gin.H{"type": "function_call", "id": "fc_private", "call_id": "call_private", "name": tools[0].Name, "arguments": arguments, "status": "completed"}
		case 2:
			n := len(body.Input)
			if n < 2 || body.Input[n-2].Type != "function_call" || body.Input[n-2].Name != tools[0].Name ||
				body.Input[n-2].Arguments != arguments || body.Input[n-2].CallID == "" || body.Input[n-2].CallID != body.Input[n-1].CallID ||
				body.Input[n-1].Type != "function_call_output" || body.Input[n-1].Output != "client result" {
				t.Errorf("missing or mismatched tool history: %+v", body.Input)
			}
			item = gin.H{"type": "message", "id": "msg_done", "status": "completed", "role": "assistant", "content": []gin.H{{"type": "output_text", "text": "result received"}}}
		default:
			t.Error("unexpected extra generation")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		send := func(event string, data gin.H) {
			data["type"] = event
			payload, _ := json.Marshal(data)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, payload)
		}
		resp := gin.H{"id": "resp_mock", "object": "response", "status": "in_progress", "output": []gin.H{}}
		send("response.created", gin.H{"response": resp})
		send("response.output_item.done", gin.H{"output_index": 0, "item": item})
		resp["status"], resp["output"] = "completed", []gin.H{item}
		resp["usage"] = gin.H{"input_tokens": 16, "output_tokens": 8, "total_tokens": 24}
		send("response.completed", gin.H{"response": resp})
	}))
	defer server.Close()

	id, err := createProfile()
	if err != nil {
		t.Fatal(err)
	}
	dir, err := profileDir(id)
	if err != nil {
		t.Fatal(err)
	}
	cfg := fmt.Sprintf(`model_provider = "localmock"
check_for_update_on_startup = false
analytics.enabled = false
[model_providers.localmock]
name = "Local Mock"
base_url = "%s/v1"
wire_api = "responses"
requires_openai_auth = false
supports_websockets = false
`, server.URL)
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}

	turn := func(trace string, input []gin.H) gin.H {
		t.Helper()
		body, err := json.Marshal(gin.H{
			"model": "public", "input": input, "tool_choice": "auto",
			"tools": []gin.H{{"type": "function", "name": "exec_command", "description": "Client-side test function",
				"parameters": json.RawMessage(`{"type":"object","properties":{"cmd":{"type":"string"}},"required":["cmd"]}`)}},
		})
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "http://127.0.0.1/v1/responses", bytes.NewReader(body))
		c.Request.RemoteAddr = "127.0.0.1:12345"
		r := relayRequest{codexTimeout: 20 * time.Second}
		if err := r.parse(c.Request.URL.Path, body); err != nil {
			t.Fatal(err)
		}
		var u Usage
		r.runChatGPT(c, Route{ChatProfile: id, UpstreamModel: "gpt-5.4"}, trace, &u, func(ctx context.Context, profile string) (chatGPTSession, error) {
			p, err := openCodex(ctx, profile)
			if err != nil {
				t.Fatal(err)
			}
			return localToolCLI{p}, nil
		})
		var result struct {
			Status string
			Output []gin.H
		}
		if rec.Code != 200 || u.Status != 200 || json.Unmarshal(rec.Body.Bytes(), &result) != nil || result.Status != "completed" || len(result.Output) != 1 {
			t.Fatalf("%s: status %d, error %q, body %s", trace, rec.Code, u.Error, rec.Body)
		}
		return result.Output[0]
	}
	user := gin.H{"role": "user", "content": "Test a client tool"}
	call := turn("first", []gin.H{user})
	callID, _ := call["call_id"].(string)
	if call["type"] != "function_call" || call["name"] != "exec_command" || call["arguments"] != arguments || callID == "" || callID == "call_private" {
		t.Fatalf("invalid client call: %+v", call)
	}
	reply := turn("second", []gin.H{user, call, {"type": "function_call_output", "call_id": callID, "output": "client result"}})
	content, _ := json.Marshal(reply["content"])
	if requests.Load() != 2 || reply["type"] != "message" || !bytes.Contains(content, []byte(`"text":"result received"`)) {
		t.Fatalf("unexpected final response: %+v", reply)
	}
}
