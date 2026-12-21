package main

import (
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestChatGPTToolOutput(t *testing.T) {
	for _, tc := range []struct {
		call                        clientToolCall
		preface, kind, field, event string
	}{
		{clientToolCall{"function", "exec_command", "functions", `{"cmd":"echo 你好"}`}, "", "function_call", "arguments", "response.function_call_arguments"},
		{clientToolCall{"custom", "apply_patch", "", "*** Begin Patch\n*** End Patch"}, "准备修改文件。", "custom_tool_call", "input", "response.custom_tool_call_input"},
		{clientToolCall{"tool_search", "", "", `{"query":"files"}`}, "", "tool_search_call", "", ""},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			run := func(stream bool) string {
				t.Helper()
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				o := newChatGPTOutput(c, &relayRequest{path: "/responses", model: "public", stream: stream}, "test")
				o.created, o.tool = 123, &tc.call
				if err := o.delta(tc.preface); err != nil {
					t.Fatal(err)
				}
				if err := o.finish(&Usage{Input: 6, Output: 5}); err != nil || rec.Code != 200 {
					t.Fatalf("finish failed: status %d, error %v", rec.Code, err)
				}
				if stream != strings.HasPrefix(rec.Header().Get("Content-Type"), "text/event-stream") {
					t.Fatal("wrong response type")
				}
				return rec.Body.String()
			}
			var result map[string]any
			if err := json.Unmarshal([]byte(run(false)), &result); err != nil {
				t.Fatal(err)
			}
			if result["status"] != "completed" || result["model"] != "public" || result["tool_choice"] != "auto" ||
				result["parallel_tool_calls"] != false || result["usage"].(map[string]any)["total_tokens"] != float64(11) {
				t.Fatalf("unexpected response %#v", result)
			}
			items := result["output"].([]any)
			index := 0
			want := []string{"response.created", "response.in_progress"}
			if tc.preface != "" {
				index = 1
				want = append(want, "response.output_item.added", "response.content_part.added", "response.output_text.delta",
					"response.output_text.done", "response.content_part.done", "response.output_item.done")
				if items[0].(map[string]any)["content"].([]any)[0].(map[string]any)["text"] != tc.preface {
					t.Fatal("missing assistant text")
				}
			}
			if len(items) != index+1 {
				t.Fatalf("unexpected output items %#v", items)
			}
			call := items[index].(map[string]any)
			if call["type"] != tc.kind || call["call_id"] != "call_test" || call["status"] != "completed" || call["id"] == nil {
				t.Fatalf("invalid tool item %#v", call)
			}
			want = append(want, "response.output_item.added")
			if tc.field != "" {
				if call["name"] != tc.call.Name || call[tc.field] != tc.call.Arguments ||
					(tc.call.Namespace != "" && call["namespace"] != tc.call.Namespace) {
					t.Fatalf("changed client tool %#v", call)
				}
				want = append(want, tc.event+".delta", tc.event+".done")
			} else if call["execution"] != "client" || call["arguments"].(map[string]any)["query"] != "files" {
				t.Fatalf("invalid client search %#v", call)
			}
			want = append(want, "response.output_item.done", "response.completed")
			events := strings.Split(strings.TrimSpace(run(true)), "\n\n")
			if len(events) != len(want) {
				t.Fatalf("unexpected event stream %v", events)
			}
			for i, raw := range events {
				header, data, _ := strings.Cut(raw, "\ndata: ")
				var event map[string]any
				if header != "event: "+want[i] || json.Unmarshal([]byte(data), &event) != nil ||
					event["sequence_number"] != float64(i) || event["type"] != want[i] {
					t.Fatalf("unexpected event %d: %s", i, raw)
				}
				switch want[i] {
				case "response.output_item.added":
					if event["output_index"] == float64(index) {
						added := event["item"].(map[string]any)
						if added["id"] != call["id"] || added["status"] != "in_progress" || (tc.field != "" && added[tc.field] != "") {
							t.Fatalf("incorrect tool start %s", raw)
						}
					}
				case tc.event + ".delta", tc.event + ".done":
					if event["output_index"] != float64(index) || event["item_id"] != call["id"] ||
						(event["delta"] != tc.call.Arguments && event[tc.field] != tc.call.Arguments) {
						t.Fatalf("invalid tool data %s", raw)
					}
				case "response.output_item.done":
					if !reflect.DeepEqual(event["item"], items[int(event["output_index"].(float64))]) {
						t.Fatalf("completed item changed %s", raw)
					}
				case "response.completed":
					if !reflect.DeepEqual(event["response"], result) {
						t.Fatal("SSE and JSON responses differ")
					}
				}
			}
		})
	}
}
