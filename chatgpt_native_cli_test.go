package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// Exercise the desktop CLI as an employee, including turn metadata on the
// independent MCP connection. Only the upstream model and image are simulated.
func TestNativeCodexClientCLI(t *testing.T) {
	if os.Getenv("YW_CHECK_CODEX_TOOLS") != "1" {
		t.Skip("requires local desktop Codex CLI")
	}
	t.Run("http", func(t *testing.T) { runNativeCodexClient(t, false) })
	if runtime.GOOS == "windows" {
		t.Run("local", func(t *testing.T) { runNativeCodexClient(t, true) })
	}
}

func runNativeCodexClient(t *testing.T, local bool) {
	a := integrationApp(t)
	a.network.running = true
	path, err := codexExecutable()
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	const model = "gpt-6.2-sol"
	ch := Channel{Name: "mock", Protocol: "openai", AuthType: "chatgpt", ChatProfile: "fixture", Enabled: true}
	if err := a.db.Create(&ch).Error; err != nil {
		t.Fatal(err)
	}
	if err := a.db.Create(&Model{ChannelID: ch.ID, Name: model, UpstreamModel: model, Enabled: true}).Error; err != nil {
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
	var images, searches, responses atomic.Int32
	var sawResult atomic.Bool
	a.codexRequest = func(_ context.Context, profile, endpoint string, body []byte, _ http.Header) (*http.Response, error) {
		if strings.Contains(string(body), key) || profile != "fixture" {
			t.Error("auth mismatch")
		}
		switch endpoint {
		case "/images/edits":
			if !strings.Contains(string(body), `"image_url":"data:image/`) {
				t.Error("missing reference")
			}
			images.Add(1)
			return nativeResponse(200, "application/json", `{"data":[{"b64_json":"`+mcpTestPNG+`"}]}`), nil
		case "/alpha/search":
			searches.Add(1)
			return nativeResponse(200, "application/json", `{"output":"offline_search_result"}`), nil
		case "/responses":
			var item gin.H
			if responses.Add(1) == 1 {
				item = gin.H{"type": "custom_tool_call", "namespace": "functions", "name": "exec", "id": "ctc_offline", "call_id": "call_offline", "status": "completed",
					"input": `const r=await tools.mcp__yw_gateway__imagegen({prompt:"Adjust brightness",num_last_images_to_include:1}); for(const v of r.content) if(v.type==="image") image(v); else text(v.text); text(await tools.web__run({search_query:[{q:"mock"}]}))`}
			} else {
				var data struct {
					Input []struct {
						Type   string
						Output json.RawMessage
					}
				}
				if json.Unmarshal(body, &data) == nil {
					for _, v := range data.Input {
						if v.Type == "custom_tool_call_output" && strings.Contains(string(v.Output), "input_image") && strings.Contains(string(v.Output), "offline_search_result") {
							sawResult.Store(true)
						}
					}
				}
				answer := "offline-done"
				if local {
					files, _ := filepath.Glob(filepath.Join(home, "Pictures", "YW-Gateway", "*.png"))
					if len(files) != 1 {
						t.Errorf("expected one local image, found %d", len(files))
					} else {
						want, _ := base64.StdEncoding.DecodeString(mcpTestPNG)
						got, err := os.ReadFile(files[0])
						if err != nil || !bytes.Equal(got, want) || strings.Contains(string(body), "/v1/generated/") {
							t.Error("image was not delivered losslessly with a local path")
						}
						// Only echo Markdown actually received from the local tool.
						for _, v := range data.Input {
							if v.Type != "custom_tool_call_output" {
								continue
							}
							for _, part := range transcriptList[struct{ Text string }](v.Output) {
								_, md, ok := strings.Cut(part.Text, "\n")
								if ok && md == "![生成的图片](<"+filepath.ToSlash(files[0])+">)" {
									answer += "\n\n" + md
								}
							}
						}
					}
				}
				item = gin.H{"type": "message", "role": "assistant", "status": "completed", "id": "msg_offline", "content": []gin.H{{"type": "output_text", "text": answer}}}
			}
			var stream strings.Builder
			emit := func(kind string, o gin.H) {
				o["type"] = kind
				b, _ := json.Marshal(o)
				fmt.Fprintf(&stream, "event: %s\ndata: %s\n\n", kind, b)
			}
			resp := gin.H{"id": "resp_offline", "object": "response", "status": "in_progress", "output": []gin.H{}}
			emit("response.created", gin.H{"response": resp})
			emit("response.output_item.done", gin.H{"output_index": 0, "item": item})
			resp["output"], resp["status"], resp["usage"] = []gin.H{item}, "completed", gin.H{"input_tokens": 30, "output_tokens": 10, "total_tokens": 40}
			emit("response.completed", gin.H{"response": resp})
			// ChatGPT can return a valid SSE stream without a Content-Type header.
			upstream := nativeResponse(200, "", stream.String())
			upstream.Header.Del("Content-Type")
			return upstream, nil
		}
		t.Error("unexpected endpoint", endpoint)
		return nativeResponse(400, "application/json", "{}"), nil
	}
	server := httptest.NewServer(a.router())
	defer server.Close()
	config := fmt.Sprintf(`model_provider = "custom"
model = "%[1]s"
check_for_update_on_startup = false
analytics.enabled = false
[model_providers.custom]
name = "YW Gateway"
base_url = "%[2]s/v1"
wire_api = "responses"
requires_openai_auth = false
supports_websockets = false
supports_standalone_web_search = true
experimental_bearer_token = "%[3]s"
[mcp_servers.yw_gateway]
url = "%[2]s/v1/mcp?model=%[1]s"
tools.imagegen.approval_mode = "approve"
http_headers = { Authorization = "Bearer %[3]s" }
`, model, server.URL, key)
	if local {
		// Use the actual template, including PowerShell quoting, under an
		// isolated Codex home. Never put employee credentials on a command line.
		render := exec.Command("node", "--experimental-strip-types", "--input-type=module", "-e", `
			import {codexConfig} from './frontend/src/usageAccess.ts'
			import {readFileSync} from 'node:fs'
			const [model,url,key]=JSON.parse(readFileSync(0,'utf8'))
			process.stdout.write(codexConfig({url,models:[model],toolModels:[model]},model,undefined,key,'local'))
		`)
		args, _ := json.Marshal([]string{model, server.URL + "/v1", key})
		render.Stdin = bytes.NewReader(args)
		template, err := render.Output()
		if err != nil {
			t.Fatal(err)
		}
		config = "check_for_update_on_startup = false\nanalytics.enabled = false\n" + string(template)
	}
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	png, _ := base64.StdEncoding.DecodeString(mcpTestPNG)
	if err := os.WriteFile(filepath.Join(home, "dot.png"), png, 0600); err != nil {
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
	cmd := exec.CommandContext(ctx, path, "exec", "--skip-git-repo-check", "--ephemeral", "--sandbox", "read-only", "--json", "-i", "dot.png", "--", "Edit the image and search.")
	cmd.Dir, cmd.Env = home, codexEnv(home)
	hideConsole(cmd)
	output, err := cmd.CombinedOutput()
	if local && (!bytes.Contains(output, []byte("![生成的图片](<")) || bytes.Contains(output, []byte("/v1/generated/"))) {
		t.Error("missing local image in the assistant reply")
	}
	if err != nil || images.Load() != 1 || searches.Load() != 1 || responses.Load() != 2 || !sawResult.Load() || !strings.Contains(string(output), "offline-done") {
		t.Fatalf("offline client: %v images=%d searches=%d requests=%d returned=%v: %.800s", err, images.Load(), searches.Load(), responses.Load(), sawResult.Load(), strings.ReplaceAll(string(output), key, "[redacted]"))
	}
}
