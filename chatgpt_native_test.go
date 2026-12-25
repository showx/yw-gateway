package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

const nativeToolBody = `{"model":"public","stream":true,"instructions":"client skills",
 "tools":[{"type":"image_generation"},{"type":"web_search"},{"type":"tool_search","execution":"client"},
          {"type":"namespace","name":"functions","tools":[{"type":"custom","name":"exec","format":{"type":"grammar","definition":"text"}}]},
          {"type":"namespace","name":"mcp__yw_gateway","tools":[{"type":"function","name":"imagegen","parameters":{"type":"object"}}]},
          {"type":"new_provider_tool","options":{"arbitrary":true}}],
 "input":[{"type":"additional_tools","role":"developer","tools":[{"type":"file_search"}]},
          {"type":"message","role":"developer","content":"skill context"},
          {"type":"message","role":"user","content":"please search and draw"},
          {"type":"image_generation_call","id":"ig","result":"AAAA"},
          {"type":"function_call","namespace":"test","name":"read","call_id":"c","arguments":"{}"},
          {"type":"function_call_output","call_id":"c","output":[{"type":"input_image","image_url":"data:image/png;base64,AQ=="}]}],
 "parallel_tool_calls":true,"store":false,"tool_choice":{"type":"image_generation"},
 "reasoning":{"effort":"high"},"include":["web_search_call.action.sources"],"text":{"format":{"type":"json_object"}}}`

const nativeEvents = `event: response.created
data: {"type":"response.created","response":{"id":"resp","status":"in_progress"}}

event: response.output_item.done
data: {"type":"response.output_item.done","output_index":0,"item":{"id":"ig","type":"image_generation_call","status":"completed","result":"AAAA"}}

event: response.output_item.done
data: {"type":"response.output_item.done","output_index":1,"item":{"id":"ws","type":"web_search_call","action":{"sources":[{"url":"https://example.org"}]}}}

event: response.output_item.done
data: {"type":"response.output_item.done","output_index":2,"item":{"type":"function_call","namespace":"mcp__yw_gateway","name":"imagegen","arguments":"{}","call_id":"call_abc"}}

event: response.completed
data: {"type":"response.completed","response":{"id":"resp","status":"completed","output":[],"usage":{"input_tokens":14,"output_tokens":9}}}

`

func nativeResponse(code int, mime, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": {mime}}, Body: io.NopCloser(strings.NewReader(body))}
}

func runNativeFixture(t *testing.T, path, body string, send codexSender, peer string) (*httptest.ResponseRecorder, Usage) {
	t.Helper()
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest("POST", "http://127.0.0.1/v1"+path, strings.NewReader(body))
	c.Request.RemoteAddr = peer
	c.Request.Header.Set("Authorization", "Bearer employee-key")
	c.Request.Header.Set("Cookie", "private-value")
	var r relayRequest
	if err := r.parse("/v1"+path, []byte(body)); err != nil || !r.nativeCodexRequest() {
		t.Fatalf("expected native path %s, %v", path, err)
	}
	r.codexTimeout = time.Second
	u := Usage{timing: newRequestTiming()}
	r.forwardCodex(c, Route{ChatProfile: "managed", UpstreamModel: "upstream", Name: "public"}, &u, send)
	return rec, u
}

func TestNativeToolRoundTrip(t *testing.T) {
	for _, stream := range []bool{true, false} {
		raw := strings.Replace(nativeToolBody, `"stream":true`, fmt.Sprintf(`"stream":%t`, stream), 1)
		rec, u := runNativeFixture(t, "/responses", raw, func(ctx context.Context, profile, path string, body []byte, h http.Header) (*http.Response, error) {
			if _, ok := ctx.Deadline(); !ok || profile != "managed" || path != "/responses" || h.Get("Accept") != "text/event-stream" || h.Get("Authorization") != "" || h.Get("Cookie") != "" {
				t.Fatal("incorrect scope or transport")
			}
			want := readIntegration[gin.H](t, []byte(nativeToolBody))
			want["model"] = "upstream"
			if got := readIntegration[gin.H](t, body); !reflect.DeepEqual(got, want) {
				t.Fatalf("modified tool catalog, history or options: %s", body)
			}
			resp := nativeResponse(200, "text/event-stream", nativeEvents)
			resp.Header.Set("x-codex-primary-window-minutes", "300")
			resp.Header.Set("x-codex-primary-used-percent", "23")
			return resp, nil
		}, "127.0.0.1:50000")
		if rec.Code != 200 || u.Status != 200 || u.Input != 14 || u.Output != 9 || u.Estimated || u.quota == nil || u.quota.Five.Percent != 23 {
			t.Fatalf("wrong result %d %+v", rec.Code, u)
		}
		if stream {
			if rec.Body.String() != nativeEvents {
				t.Fatal("lost SSE events", rec.Body)
			}
		} else {
			var response struct {
				Model  string
				Output []struct{ Type, Namespace, Result string }
			}
			if json.Unmarshal(rec.Body.Bytes(), &response) != nil || len(response.Output) != 3 || response.Model != "public" || response.Output[0].Result != "AAAA" || response.Output[1].Type != "web_search_call" || response.Output[2].Namespace != "mcp__yw_gateway" {
				t.Fatal("incomplete sync output", rec.Body)
			}
		}
	}
}

func TestNativeResponsesWithoutEventStreamHeader(t *testing.T) {
	const terminal = `data: {"type":"response.completed","response":{"status":"completed","output":[],"usage":{"input_tokens":14,"output_tokens":9}}}` + "\n\n"
	for _, tc := range []struct {
		name, typ, result string
		stream            bool
	}{
		{"missing header", "", nativeEvents, true},
		{"utf8 bom", "", "\xef\xbb\xbf" + nativeEvents, true},
		{"sync client", "", nativeEvents, false},
		{"data first", "application/octet-stream", terminal, true},
		{"keepalive", "text/plain", "\r\n: ping\r\n\r\n" + terminal, true},
		{"mislabelled", "application/json", nativeEvents, true},
		{"json fallback", "", "  " + `{"status":"completed","usage":{"input_tokens":14,"output_tokens":9}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := strings.Replace(nativeToolBody, `"stream":true`, fmt.Sprintf(`"stream":%t`, tc.stream), 1)
			rec, u := runNativeFixture(t, "/responses", body, func(context.Context, string, string, []byte, http.Header) (*http.Response, error) {
				resp := nativeResponse(200, tc.typ, tc.result)
				if tc.typ == "" {
					resp.Header.Del("Content-Type")
				}
				return resp, nil
			}, "127.0.0.1:50000")
			if u.Status != 200 || rec.Code != 200 || u.Input != 14 || u.Output != 9 || u.Estimated {
				t.Fatalf("unexpected result %d usage=%d/%d %s", u.Status, u.Input, u.Output, u.Error)
			}
			if tc.stream {
				if !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/event-stream") || !strings.Contains(rec.Body.String(), "response.completed") {
					t.Fatal("lost event stream")
				}
				if tc.result == nativeEvents && rec.Body.String() != nativeEvents {
					t.Fatal("stream prefix lost or duplicated")
				}
			} else if !json.Valid(rec.Body.Bytes()) {
				t.Fatal("missing JSON")
			}
		})
	}
}

func TestNativeRejectsWrongScopeAndDoesNotLeakErrors(t *testing.T) {
	for _, tc := range []struct {
		body, peer string
		want       int
	}{
		{nativeToolBody, "192.0.2.8:2300", 403},
		{`{"model":"public","input":[],"previous_response_id":"another"}`, "127.0.0.1:2300", 400},
		{`{"model":"public","tools":[],"input":"hello","store":true}`, "127.0.0.1:2300", 400},
		{nativeToolBody, "127.0.0.1:2300", 429},
	} {
		count := 0
		rec, u := runNativeFixture(t, "/responses", tc.body, func(context.Context, string, string, []byte, http.Header) (*http.Response, error) {
			count++
			return nativeResponse(429, "application/json", `{"error":"sensitive-marker"}`), nil
		}, tc.peer)
		if rec.Code != tc.want || u.Status != tc.want || (tc.want == 429) != (count == 1) || strings.Contains(rec.Body.String()+u.Error, "sensitive-marker") {
			t.Fatal("unexpected upstream access or error", rec.Code, count, rec.Body)
		}
	}
}

func TestNativeToolEndpoints(t *testing.T) {
	for _, path := range []string{"/alpha/search", "/responses/compact", "/images/generations", "/images/edits"} {
		rec, u := runNativeFixture(t, path, `{"model":"public","input":[],"commands":{"search_query":[{"q":"hello"}]}}`, func(ctx context.Context, profile, p string, body []byte, h http.Header) (*http.Response, error) {
			if path != p || h.Get("Accept") != "application/json" || strings.Contains(string(body), "max_output_tokens") || !strings.Contains(string(body), `"commands"`) {
				t.Fatalf("wrong request %s: %s", p, body)
			}
			return nativeResponse(200, "application/json", `{"output":"result","usage":{"input_tokens":7,"output_tokens":3}}`), nil
		}, "127.0.0.1:50000")
		if u.Status != 200 || u.Output != 3 || !strings.Contains(rec.Body.String(), "result") {
			t.Fatal(path, rec.Body)
		}
	}
}

func TestNativeLargeImageEvent(t *testing.T) {
	if testing.Short() {
		t.Skip("large image response")
	}
	data := strings.Replace(nativeEvents, "AAAA", strings.Repeat("a", 8<<20), 1)
	rec, u := runNativeFixture(t, "/responses", nativeToolBody, func(context.Context, string, string, []byte, http.Header) (*http.Response, error) {
		return nativeResponse(200, "text/event-stream", data), nil
	}, "127.0.0.1:50000")
	if u.Status != 200 || rec.Body.Len() != len(data) || u.Output != 9 {
		t.Fatal("large image event lost", u.Status, rec.Body.Len())
	}
}
