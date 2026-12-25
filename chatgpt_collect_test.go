package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestRelayEventFramingLimits(t *testing.T) {
	const prefix = "data: 12345678\ndata: 1234567"
	for _, tc := range []struct {
		name, input string
		valid       bool
	}{
		{"limit including separator", prefix + "\n\n", true},
		{"oversize multiline event", prefix + "8\n\n", false},
		{"error cannot be overwritten", "event: error\nevent: ok\ndata: {}\n\n", false},
		{"key in event name", "event: abc-key\ndata: {}\n\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newRelayEventScanner(strings.NewReader(tc.input), 16, "abc-key")
			if s.next() != tc.valid || s.invalid == tc.valid || s.lines.Err() != nil {
				t.Fatalf("invalid=%t err=%v", s.invalid, s.lines.Err())
			}
			if tc.valid && s.data.String() != "12345678\n1234567" {
				t.Fatalf("bad frame contents: %q", s.data.String())
			}
		})
	}
}

func TestNativeCollectEventFrames(t *testing.T) {
	const end = "event: response.completed\r\n" +
		"data: {\"response\":{\"status\":\"completed\",\r\n" +
		"data: \"usage\":{\"input_tokens\":11,\"output_tokens\":3},\"output\":[]}}\r\n\r\n"
	const item = "event: response.output_item.done\r\n" +
		"data: {\"output_index\":0,\"item\":{\"id\":\"tool-1\"}}\r\n\r\n"
	const errorEvent = "event: error\n" +
		"data: {\"code\":\"invalid_token\",\"message\":\"private-detail\"}\n\n"
	const fallback = "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n"
	for _, tc := range []struct {
		name, events, reason string
		status               int
		reauth               bool
	}{
		{"event names and multiline data", "\xef\xbb\xbf" + item + ": heartbeat\r\n\r\n" + end, "completed", 200, false},
		{"incomplete at clean EOF", item + strings.TrimSpace(strings.ReplaceAll(end, "completed", "incomplete")), "incomplete", 200, false},
		{"error before terminal", errorEvent + fallback, "upstream_interrupted", 502, true},
		{"empty error before terminal", "event: error\n\n" + fallback, "upstream_interrupted", 502, false},
		{"truncated multiline data", item + strings.Split(end, "usage")[0], "upstream_interrupted", 502, false},
		{"missing terminal response", "data: {\"type\":\"response.completed\"}\n\n" + fallback, "upstream_interrupted", 502, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec, u := runNativeFixture(t, "/responses", `{"model":"public","input":[]}`, func(context.Context, string, string, []byte, http.Header) (*http.Response, error) {
				return nativeResponse(200, "text/event-stream", tc.events), nil
			}, "127.0.0.1:50000")
			if rec.Code != tc.status || u.Status != tc.status || u.timing.EndReason != tc.reason || (u.profile.failure != "") != tc.reauth || strings.Contains(rec.Body.String(), "private-detail") {
				t.Fatalf("HTTP=%d status=%d reason=%q profile=%q body=%s", rec.Code, u.Status, u.timing.EndReason, u.profile.failure, rec.Body)
			}
			if tc.status == 200 && (u.Input != 11 || u.Output != 3 || u.Estimated || !strings.Contains(rec.Body.String(), `"id":"tool-1"`)) {
				t.Fatalf("missing usage or item: %d/%d %s", u.Input, u.Output, rec.Body)
			}
		})
	}
}

func TestNativeCollectParallelItems(t *testing.T) {
	const first = `data: {"type":"response.output_item.done","output_index":0,"item":{"id":"a"}}` + "\n\n"
	const second = `data: {"type":"response.output_item.done","output_index":1,"item":{"id":"b"}}` + "\n\n"
	const end = `data: {"type":"response.completed","response":{"status":"completed","output":[]}}` + "\n\n"
	for _, tc := range []struct{ name, events, want string }{
		{"parallel tools", second + first + end, "ab"},
		{"repeated event", second + first + second + end, "ab"},
		{"multiline empty output", second + first + strings.Replace(end, "[]", "[\ndata: ]", 1), "ab"},
		{"no indexes", strings.Replace(second, `"output_index":1,`, "", 1) + strings.Replace(first, `"output_index":0,`, "", 1) + end, "ba"},
		{"terminal wins", second + first + strings.Replace(end, "[]", `[{"id":"x"}]`, 1), "x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec, u := runNativeFixture(t, "/responses", `{"model":"public","input":[]}`, func(context.Context, string, string, []byte, http.Header) (*http.Response, error) {
				return nativeResponse(200, "text/event-stream", tc.events), nil
			}, "127.0.0.1:50000")
			var result struct{ Output []struct{ ID string } }
			if u.Status != 200 || json.Unmarshal(rec.Body.Bytes(), &result) != nil {
				t.Fatalf("unexpected response: %d %s", u.Status, rec.Body)
			}
			var ids string
			for _, item := range result.Output {
				ids += item.ID
			}
			if ids != tc.want {
				t.Fatalf("output order %q, want %q", ids, tc.want)
			}
		})
	}
}
