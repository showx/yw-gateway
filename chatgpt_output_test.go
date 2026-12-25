package main

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestChatGPTLongReply(t *testing.T) {
	long := strings.Repeat("测", 6000)
	full := strings.Repeat("文", (256<<10)/3) + "!"
	for _, tc := range []struct {
		name                       string
		kib                        int
		option, text, want, reason string
	}{
		{"old boundary", 16, "", long, long[:5461*3], "网关 ChatGPT 默认回复上限 16 KiB"},
		{"long Chinese", defaultChatGPTOutputKiB, "", long, long, ""},
		{"exact boundary", 256, `,"max_output_tokens":null`, full, full, ""},
		{"over boundary", 256, "", full + "多", full, "网关 ChatGPT 默认回复上限 256 KiB"},
		{"off", 0, "", full + "多", full + "多", ""},
		{"explicit with default off", 0, `,"max_output_tokens":5`, long, "测", "max_output_tokens=5"},
		{"explicit above default", 1, `,"max_output_tokens":18000`, long, long, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := textFixture()
			s.events = []rpcEvent{
				textRPC("item/started", `{"threadId":"a","turnId":"b","item":{"id":"answer","type":"agentMessage","phase":"final_answer"}}`),
				textRPC("item/agentMessage/delta", `{"threadId":"a","turnId":"b","itemId":"answer","delta":"`+tc.text[:3]+`"}`),
				textRPC("item/agentMessage/delta", `{"threadId":"a","turnId":"b","itemId":"answer","delta":"`+tc.text[3:]+`"}`),
				textRPC("turn/completed", `{"threadId":"a","turn":{"id":"b","status":"completed","items":[]}}`),
			}
			rec, u := fakeChatGPTLimit(t, s, true, tc.kib, "/responses", `{"model":"public","input":"test prompt","stream":true`+tc.option+"}")
			out := rec.Body.String()
			if rec.Code != 200 || u.Status != 200 || !u.Estimated || !u.Uncertain || u.Input != 0 || u.Output != 0 ||
				!utf8.ValidString(out) || !strings.Contains(out, `"text":"`+tc.want+`"`) {
				t.Fatalf("wrong result: status %d, usage %d, expected %d bytes", u.Status, u.Output, len(tc.want))
			}
			clipped := tc.reason != ""
			if strings.Contains(out, "event: response.incomplete") != clipped || strings.Contains(out, "event: response.completed") == clipped ||
				strings.Contains(out, `"reason":"max_output_tokens"`) != clipped || (u.Error != "") != clipped || !strings.Contains(u.Error, tc.reason) {
				t.Fatalf("wrong terminal event or diagnostic: %q", u.Error)
			}
		})
	}
}

func TestChatGPTOutputLimitCompletions(t *testing.T) {
	for _, param := range []string{"max_tokens", "max_completion_tokens"} {
		rec, u := fakeChatGPTLimit(t, textFixture(), false, 0, "/chat/completions", `{"model":"public","messages":[{"role":"user","content":"test"}],"`+param+`":5}`)
		if u.Status != 200 || !strings.Contains(rec.Body.String(), `"finish_reason":"length"`) || !strings.Contains(u.Error, param+"=5") {
			t.Errorf("explicit %s not honored: %d %q", param, u.Status, u.Error)
		}
	}
}

func TestChatGPTDefaultLimitToolArguments(t *testing.T) {
	args := `{"cmd":"` + strings.Repeat("x", 1300) + `"}`
	for _, kib := range []int{0, 1, 2} {
		s := isolatedFixture()
		s.events = callEvents("yw_client_0_exec_command", args)
		rec, u := fakeChatGPTLimit(t, s, true, kib, "/responses", clientFunction+"}")
		if kib == 1 {
			if u.Status != 502 || !strings.Contains(u.Error, "工具参数超出") || strings.Contains(rec.Body.String(), "xxx") {
				t.Fatal("partial tool call or incorrect diagnostic")
			}
		} else if u.Status != 200 || !strings.Contains(rec.Body.String(), strings.Repeat("x", 1300)) {
			t.Fatal("valid tool arguments were not delivered")
		}
	}
}
