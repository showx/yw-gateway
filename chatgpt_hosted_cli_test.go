package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// An older custom-provider configuration has neither an image MCP server nor
// a hosted image tool. Exercise the actual employee CLI and its visible reply.
func TestHostedCodexClientCLI(t *testing.T) {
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
	var calls atomic.Int32
	a.codexRequest = func(_ context.Context, profile, endpoint string, body []byte, headers http.Header) (*http.Response, error) {
		if calls.Add(1) != 1 || endpoint != "/responses" || profile != "fixture" || headers.Get("Authorization") != "" || bytes.Contains(body, []byte(key)) {
			t.Error("unexpected hosted image request or leaked employee authentication")
			return nativeResponse(400, "application/json", "{}"), nil
		}
		var req struct {
			Tools []struct{ Type string }
			Input []struct {
				Type  string
				Tools []json.RawMessage
			}
		}
		if json.Unmarshal(body, &req) != nil {
			t.Error("invalid Responses body")
		}
		images, retained := 0, false
		for _, tool := range req.Tools {
			if tool.Type == "image_generation" {
				images++
			}
		}
		for _, item := range req.Input {
			if item.Type == "additional_tools" && len(item.Tools) > 0 {
				retained = true
			}
		}
		if images != 1 || !retained {
			t.Errorf("hosted image tools=%d, preserved client tools=%v", images, retained)
		}
		return nativeResponse(200, "text/event-stream", events), nil
	}

	server := httptest.NewUnstartedServer(nil)
	a.cfg.Port = server.Listener.Addr().(*net.TCPAddr).Port
	server.Config.Handler = a.router()
	server.Start()
	defer server.Close()
	home := t.TempDir()
	config := fmt.Sprintf(`model_provider = "custom"
model = "%s"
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
	for _, k := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "TMP", "TEMP"} {
		t.Setenv(k, home)
	}
	for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY"} {
		t.Setenv(k, "http://127.0.0.1:1")
	}
	t.Setenv("NO_PROXY", "localhost,127.0.0.1,::1")
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "exec", "--skip-git-repo-check", "--ephemeral", "--sandbox", "read-only", "--json", "--", "Generate an image of a blue dot.")
	cmd.Dir, cmd.Env = home, codexEnv(home)
	hideConsole(cmd)
	output, err := cmd.Output()
	if err != nil || calls.Load() != 1 {
		t.Fatalf("offline client: %v, upstream requests=%d", err, calls.Load())
	}

	// Match only rendered assistant messages, never a private tool event or log.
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
	link := regexp.MustCompile(`\[[^\]\n]*\]\((` + regexp.QuoteMeta(server.URL) + `/v1/generated/[^\s)]+)\)`).FindStringSubmatch(reply.String())
	if len(link) != 2 || !strings.Contains(reply.String(), "done") || strings.Contains(reply.String(), key) || !strings.Contains(reply.String(), "![生成的图片](data:image/png;base64,"+mcpTestPNG+")") || strings.Contains(reply.String(), "![生成的图片](http") {
		t.Fatal("CLI reply missing the generated image link or original message, or exposing the employee key")
	}
	client := server.Client()
	client.Timeout = 5 * time.Second
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Get(link[1])
	if err != nil {
		t.Fatal("could not fetch generated image")
	}
	defer resp.Body.Close()
	want, err := base64.StdEncoding.DecodeString(mcpTestPNG)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(io.LimitReader(resp.Body, int64(len(want)+1)))
	if err != nil || resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "image/png") || !bytes.Equal(got, want) {
		t.Fatalf("generated image mismatch: status=%d, bytes=%d", resp.StatusCode, len(got))
	}
}
