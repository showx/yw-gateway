package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

const mcpTestPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="

func mockImageMCP(t *testing.T, body string, change func(*http.Request), run mcpImageRunner) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest("POST", "http://127.0.0.1/v1/mcp?model=public", strings.NewReader(body))
	c.Request.RemoteAddr = "127.0.0.1:1234"
	c.Request.Header.Set("Content-Type", "application/json; charset=utf-8")
	c.Request.Header.Set("Authorization", "Bearer fake-employee-key")
	if change != nil {
		change(c.Request)
	}
	if run == nil {
		run = func(*gin.Context, string, []byte, bool) ([]byte, string) {
			t.Fatal("unexpected billable operation")
			return nil, ""
		}
	}
	(&App{}).serveImageMCP(c, func(key string) (*Principal, error) {
		if key != "fake-employee-key" {
			return nil, errors.New("sensitive internal error")
		}
		return &Principal{}, nil
	}, run)
	c.Writer.WriteHeaderNow()
	if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("X-Request-Id") == "" ||
		strings.Contains(rec.Body.String(), "sensitive") || strings.Contains(rec.Body.String(), "fake-employee-key") {
		t.Fatal("missing request headers or leaked credentials")
	}
	return rec
}

func TestImageMCPDiscovery(t *testing.T) {
	init := `{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"codex-mcp-client","version":"test"}}}`
	list := `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{"_meta":{"progressToken":0}}}`
	for _, tc := range []struct{ request, fragment string }{
		{init, `"protocolVersion":"2025-06-18"`},
		{init, "use the imagegen tool in the mcp__yw_gateway namespace"},
		{init, "num_last_images_to_include"},
		{strings.Replace(init, "2025-06-18", "2099-01-01", 1), `"protocolVersion":"2025-11-25"`},
		{`{"jsonrpc":"2.0","id":"a","method":"ping"}`, `"result":{}`},
		{list, `"name":"imagegen"`},
		{list, `"num_last_images_to_include"`},
	} {
		rec := mockImageMCP(t, tc.request, nil, nil)
		var in, out struct{ ID json.RawMessage }
		if rec.Code != 200 || json.Unmarshal([]byte(tc.request), &in) != nil || json.Unmarshal(rec.Body.Bytes(), &out) != nil ||
			string(in.ID) != string(out.ID) || !strings.Contains(rec.Body.String(), tc.fragment) {
			t.Fatalf("unexpected MCP response %d: %s", rec.Code, rec.Body)
		}
	}
	for _, body := range []string{
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","method":"tools/call","params":{"name":"imagegen","arguments":{"prompt":"never call"}}}`,
	} {
		rec := mockImageMCP(t, body, nil, nil)
		if rec.Code != 202 || rec.Body.Len() > 0 {
			t.Fatalf("unexpected notification response %d: %s", rec.Code, rec.Body)
		}
	}
}

func TestImageMCPAccess(t *testing.T) {
	for _, tc := range []struct {
		code   int
		change func(*http.Request)
	}{
		{401, func(r *http.Request) { r.Header.Del("Authorization") }},
		{401, func(r *http.Request) { r.Header.Set("Authorization", "Bearer invalid") }},
		{401, func(r *http.Request) { r.Header.Add("Authorization", "Bearer second") }},
		{403, func(r *http.Request) { r.Header.Set("Origin", "https://example.org") }},
		{403, func(r *http.Request) { r.Header.Set("X-Forwarded-For", "127.0.0.1") }},
		{403, func(r *http.Request) { r.RemoteAddr = "192.0.2.1:2345" }},
		{400, func(r *http.Request) { r.URL.RawQuery = "model=a&model=b" }},
		{400, func(r *http.Request) { r.URL.RawQuery = "" }},
		{400, func(r *http.Request) { r.Header.Set("MCP-Protocol-Version", "unknown") }},
		{415, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }},
		{413, func(r *http.Request) { r.ContentLength = (defaultBodyMiB << 20) + 1 }},
	} {
		rec := mockImageMCP(t, `{"jsonrpc":"2.0","id":0,"method":"tools/list"}`, tc.change, nil)
		if rec.Code != tc.code {
			t.Errorf("want %d, got %d %s", tc.code, rec.Code, rec.Body)
		}
	}
}

func TestImageMCPCall(t *testing.T) {
	for _, edit := range []bool{false, true} {
		args := gin.H{"prompt": "a red flower"}
		if edit {
			args["images"] = []string{"data:image/png;base64," + mcpTestPNG}
			args["transparent_background"] = true
		}
		raw, _ := json.Marshal(args)
		body := `{"jsonrpc":"2.0","id":"a","method":"tools/call","params":{"name":"imagegen","_meta":{"progressToken":1},"arguments":` + string(raw) + `}}`
		calls := 0
		rec := mockImageMCP(t, body, func(r *http.Request) {
			r.RemoteAddr, r.Host = testPrivateIP(2)+":1234", testPrivateIP(1)+":27831"
			r.Header.Set("MCP-Protocol-Version", "2025-06-18")
		}, func(c *gin.Context, model string, data []byte, editing bool) ([]byte, string) {
			calls++
			if _, present := c.Get("yw.imageRefs"); present {
				t.Fatal("unexpected image references on a plain generation or inline edit")
			}
			var req struct {
				Model, Prompt, Size, Quality, Background string
				Images                                   []struct {
					URL string `json:"image_url"`
				}
			}
			if json.Unmarshal(data, &req) != nil || model != "public" || editing != edit || req.Model != "gpt-image-2" ||
				req.Prompt != args["prompt"] || req.Size != "auto" || req.Quality != "auto" {
				t.Fatalf("invalid image request: %s", data)
			}
			if edit && (req.Background != "transparent" || len(req.Images) != 1 || req.Images[0].URL != "data:image/png;base64,"+mcpTestPNG) ||
				!edit && (req.Background != "opaque" || req.Images != nil) {
				t.Fatalf("unexpected edit options %s", data)
			}
			return []byte(`{"data":[{"b64_json":"` + mcpTestPNG + `","revised_prompt":"sensitive"}]}`), ""
		})
		var res struct {
			Result struct {
				Content []struct{ Type, Data, MimeType, Text string }
			}
		}
		if rec.Code != 200 || calls != 1 || json.Unmarshal(rec.Body.Bytes(), &res) != nil || len(res.Result.Content) != 2 {
			t.Fatalf("invalid response %d %s", rec.Code, rec.Body)
		}
		image, text := res.Result.Content[0], res.Result.Content[1]
		if image.Type != "image" || image.MimeType != "image/png" || image.Data != mcpTestPNG || text.Type != "text" || text.Text == "" {
			t.Fatalf("invalid content %s", rec.Body)
		}
	}
}

func TestImageMCPRecentImages(t *testing.T) {
	const meta = `{"threadId":"thread-A","sessionId":"thread-A","x-codex-turn-metadata":{"thread_id":"thread-A","session_id":"thread-A","turn_id":"turn-1"}}`
	request := func(args, metadata string) string {
		return `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"imagegen","arguments":{"prompt":"edit","num_last_images_to_include":` + args + `},"_meta":` + metadata + `}}`
	}
	for _, count := range []int{1, 16} {
		raw, _ := json.Marshal(count)
		calls := 0
		rec := mockImageMCP(t, request(string(raw), meta), nil, func(c *gin.Context, model string, data []byte, edit bool) ([]byte, string) {
			calls++
			ref, present := c.Get("yw.imageRefs")
			if !edit || !present || ref != (imageRefRequest{Thread: "thread-A", Turn: "turn-1", Count: count}) {
				t.Fatalf("missing edit reference: %+v", ref)
			}
			var req map[string]string
			if json.Unmarshal(data, &req) != nil || len(req) != 5 || req["model"] != "gpt-image-2" || req["prompt"] != "edit" ||
				req["background"] != "opaque" || req["quality"] != "auto" || req["size"] != "auto" {
				t.Fatalf("unexpected upstream request: %s", data)
			}
			return []byte(`{"data":[{"b64_json":"` + mcpTestPNG + `"}]}`), ""
		})
		if calls != 1 || rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), mcpTestPNG) {
			t.Fatalf("reference edit failed: %d %s", rec.Code, rec.Body)
		}
	}
	for _, tc := range []struct{ args, metadata string }{
		{"0", meta}, {"17", meta}, {"1.5", meta}, {"null", meta}, {`"1"`, meta},
		{`1,"images":[]`, meta}, {`1,"images":["data:image/png;base64,` + mcpTestPNG + `"]`, meta},
		{"1", "{}"}, {"1", "null"},
		{"1", strings.Replace(meta, "turn-1", "", 1)},
		{"1", strings.Replace(meta, "thread_id", "unknown", 1)},
		{"1", strings.Replace(meta, "thread-A", "thread-B", 1)},
		{"1", strings.Replace(meta, `"sessionId":"thread-A"`, `"sessionId":"other"`, 1)},
	} {
		rec := mockImageMCP(t, request(tc.args, tc.metadata), nil, nil)
		if !strings.Contains(rec.Body.String(), `"code":-32602`) {
			t.Errorf("accepted invalid reference: %+v", tc)
		}
	}
}

func TestImageMCPRejectsInvalidCalls(t *testing.T) {
	for _, body := range []string{
		`{`, `[]`, `{"jsonrpc":"2.0","id":{},"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":0,"method":"other"}`,
		`{"jsonrpc":"2.0","id":0,"method":"tools/call","params":{"name":"other"}}`,
	} {
		rec := mockImageMCP(t, body, nil, nil)
		if !strings.Contains(rec.Body.String(), `"error":`) {
			t.Fatalf("accepted invalid RPC: %s", body)
		}
	}
	for _, args := range []string{
		`{}`, `{"prompt":" "}`, `{"prompt":"x","model":"other"}`,
		`{"prompt":"x","images":["file:///private"]}`,
		`{"prompt":"x","images":["https://example.org/image.png"]}`,
		`{"prompt":"x","images":["data:image/png;base64,?"]}`,
		`{"prompt":"x","referenced_image_paths":["C:/sensitive"]}`,
	} {
		body := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"imagegen","arguments":` + args + `}}`
		rec := mockImageMCP(t, body, nil, nil)
		if !strings.Contains(rec.Body.String(), `"code":-32602`) {
			t.Fatalf("accepted invalid arguments: %s", args)
		}
	}
}

func TestImageMCPToolErrors(t *testing.T) {
	const body = `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"imagegen","arguments":{"prompt":"a"}}}`
	for _, tc := range []struct{ output, message string }{
		{`{"data":[{"url":"https://sensitive.example.org"}]}`, ""},
		{`{"data":[{"b64_json":"bm90IGFuIGltYWdl"}]}`, ""},
		{`{"data":[{"b64_json":"iVBORw0KGgo?!"}]}`, ""},
		{`{"error":"sensitive"}`, "上游暂不可用"},
	} {
		rec := mockImageMCP(t, body, nil, func(*gin.Context, string, []byte, bool) ([]byte, string) {
			return []byte(tc.output), tc.message
		})
		if !strings.Contains(rec.Body.String(), `"isError":true`) || !strings.Contains(rec.Body.String(), tc.message) {
			t.Errorf("invalid tool error %s", rec.Body)
		}
	}
}
