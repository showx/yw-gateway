package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Persist a real CLI thread and resume it in a second process. The client
// must supply the original image item without an attachment or another call
// to the model, even when the previous assistant message has a preview.
func TestRedisplayCodexClientCLI(t *testing.T) {
	if os.Getenv("YW_CHECK_CODEX_TOOLS") != "1" {
		t.Skip("requires local desktop Codex CLI")
	}
	a := integrationApp(t)
	a.network.running = true
	path, err := codexExecutable()
	if err != nil {
		t.Fatal(err)
	}
	const model = "gpt-6.2-sol"
	ch := Channel{Name: "offline", Protocol: "openai", AuthType: "chatgpt", ChatProfile: "fixture", Enabled: true}
	if err := a.db.Create(&ch).Error; err != nil {
		t.Fatal(err)
	}
	if err := a.db.Create(&Model{Name: model, UpstreamModel: model, ChannelID: ch.ID, Enabled: true}).Error; err != nil {
		t.Fatal(err)
	}
	e := Employee{Name: "test", ChannelIDs: []uint64{ch.ID}, Enabled: true}
	if err := a.db.Create(&e).Error; err != nil {
		t.Fatal(err)
	}
	key, err := createKey(a.db, e.ID, "test")
	if err != nil {
		t.Fatal(err)
	}

	const image = `{"type":"image_generation_call","id":"ig_test","status":"completed","result":"` + mcpTestPNG + `"}`
	const message = `{"type":"message","role":"assistant","status":"completed","id":"msg_test","content":[{"type":"output_text","text":"done"}]}`
	const events = `event: response.created
data: {"type":"response.created","response":{"id":"resp_test","object":"response","status":"in_progress","output":[]}}

event: response.output_item.done
data: {"type":"response.output_item.done","output_index":0,"item":` + image + `}

event: response.output_item.done
data: {"type":"response.output_item.done","output_index":1,"item":` + message + `}

event: response.completed
data: {"type":"response.completed","response":{"id":"resp_test","object":"response","status":"completed","output":[` + image + `,` + message + `],"usage":{"input_tokens":30,"output_tokens":10,"total_tokens":40}}}

`
	var upstream, requests atomic.Int32
	a.codexRequest = func(_ context.Context, profile, endpoint string, body []byte, headers http.Header) (*http.Response, error) {
		if upstream.Add(1) != 1 || requests.Load() != 1 || endpoint != "/responses" || profile != "fixture" || headers.Get("Authorization") != "" || bytes.Contains(body, []byte(key)) {
			t.Error("unexpected upstream call or leaked employee authentication")
			return nativeResponse(400, "application/json", "{}"), nil
		}
		return nativeResponse(200, "text/event-stream", events), nil
	}

	server := httptest.NewUnstartedServer(nil)
	a.cfg.Port = server.Listener.Addr().(*net.TCPAddr).Port
	router := a.router()
	server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/responses" && requests.Add(1) == 2 {
			// Observe the unmodified client request before the gateway removes
			// redundant Markdown previews. Never feed history back into the CLI.
			var req struct {
				Input []struct{ Type, Status, Result string }
			}
			body, err := io.ReadAll(r.Body)
			if err != nil || json.Unmarshal(body, &req) != nil {
				t.Error("invalid resumed request")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			found := false
			for _, item := range req.Input {
				if item.Type == "image_generation_call" && item.Status == "completed" && item.Result == mcpTestPNG {
					found = true
				}
			}
			if !found {
				t.Error("resumed CLI did not send the original image_generation_call.result")
			}
		}
		router.ServeHTTP(w, r)
	})
	server.Start()
	defer server.Close()

	home := t.TempDir()
	config := fmt.Sprintf(`model_provider = "custom"
model = "%s"
sandbox_mode = "read-only"
cli_auth_credentials_store = "file"
check_for_update_on_startup = false
analytics.enabled = false
[model_providers.custom]
name = "YW Gateway"
base_url = "%s/v1"
wire_api = "responses"
requires_openai_auth = false
supports_websockets = false
experimental_bearer_token = "%s"
`, model, server.URL, key)
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "TMP", "TEMP", "TMPDIR"} {
		t.Setenv(k, home)
	}
	for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY"} {
		t.Setenv(k, "http://127.0.0.1:1")
	}
	t.Setenv("NO_PROXY", "localhost,127.0.0.1,::1")

	run := func(args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, path, args...)
		cmd.Dir, cmd.Env = home, codexEnv(home)
		hideConsole(cmd)
		output, err := cmd.Output()
		if err != nil {
			t.Fatalf("offline client: %v, requests=%d, upstream=%d", err, requests.Load(), upstream.Load())
		}
		var reply strings.Builder
		for _, line := range bytes.Split(output, []byte("\n")) {
			var event struct {
				Type string
				Item struct{ Type, Text string }
			}
			if json.Unmarshal(line, &event) == nil && event.Type == "item.completed" && event.Item.Type == "agent_message" {
				reply.WriteString(event.Item.Text)
				reply.WriteByte('\n')
			}
		}
		return reply.String()
	}
	first := run("exec", "--skip-git-repo-check", "--json", "--", "Generate an image of a blue dot.")
	original := generatedURL.FindString(first)
	if requests.Load() != 1 || upstream.Load() != 1 || original == "" || !strings.Contains(first, "done") {
		t.Fatal("first CLI turn did not complete a single image generation")
	}
	second := run("exec", "resume", "--last", "--skip-git-repo-check", "--json", "--", "重新显示上一张图")
	if requests.Load() != 2 || upstream.Load() != 1 {
		t.Fatalf("expected local redisplay, requests=%d, upstream=%d", requests.Load(), upstream.Load())
	}
	link := generatedURL.FindString(second)
	if !strings.HasPrefix(link, server.URL+"/v1/generated/") || link == original || !strings.Contains(second, "]("+link+")") ||
		!strings.Contains(second, "![生成的图片](data:image/png;base64,"+mcpTestPNG+")") || strings.Contains(second, key) {
		t.Fatal("resumed agent message must show the original PNG and a fresh, credential-free download link")
	}
}
