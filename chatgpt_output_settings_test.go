package main

import (
	"os"
	"testing"
	"time"
)

func TestChatGPTOutputConfig(t *testing.T) {
	t.Chdir(t.TempDir())
	const base = "port: 27831\nconcurrency: 5\ntimeout: 300\ntimezone: Asia/Shanghai\n"
	for _, tc := range []struct {
		value string
		want  int // negative for invalid configurations
	}{
		{"", 256}, {"0", 0}, {"1", 1}, {"16384", 16384},
		{"-1", -1}, {"16385", -1}, {"invalid", -1},
	} {
		raw := base
		if tc.value != "" {
			raw += "chatgpt_default_output_kib: " + tc.value + "\n"
		}
		if err := os.WriteFile("config.yaml", []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := readConfig()
		if tc.want < 0 {
			if err == nil {
				t.Fatalf("accepted chatgpt_default_output_kib %q", tc.value)
			}
			continue
		}
		if err != nil || cfg.ChatGPTOutputKiB != tc.want {
			t.Fatalf("chatgpt_default_output_kib %q: got %d, %v, want %d", tc.value, cfg.ChatGPTOutputKiB, err, tc.want)
		}
	}
}

func TestAdminChatGPTOutputLimit(t *testing.T) {
	a := integrationApp(t)
	a.cfg.ChatGPTOutputKiB = 128
	a.cfg.ResponsesMaxMiB = 32
	ticket := token()
	a.sessions[digest(ticket)] = time.Now().Add(time.Minute)
	r := a.router()
	const endpoint = "settings/chatgpt-output"
	loginRequest(t, r, "invalid", "GET", "settings", "", 401)
	loginRequest(t, r, "invalid", "PUT", endpoint, `{"max_kib":0}`, 401)

	type settings struct {
		Output chatGPTOutputLimitView `json:"chatgpt_output"`
		Body   responsesLimitView     `json:"responses_body"`
	}
	body := responsesLimitView{MaxMiB: 32, ConfigMiB: 32}
	check := func(want chatGPTOutputLimitView) {
		t.Helper()
		got := readIntegration[settings](t, loginRequest(t, r, ticket, "GET", "settings", "", 200))
		if got.Output != want || got.Body != body {
			t.Fatalf("got %+v, want output %+v and body %+v", got, want, body)
		}
	}
	save := func(payload string, want chatGPTOutputLimitView) {
		t.Helper()
		data := loginRequest(t, r, ticket, "PUT", endpoint, payload, 200)
		if got := readIntegration[chatGPTOutputLimitView](t, data); got != want {
			t.Fatalf("save returned %+v, want %+v", got, want)
		}
		check(want)
	}
	// Change the startup default to distinguish an override from following config.
	restart := func(want chatGPTOutputLimitView) {
		t.Helper()
		next := &App{db: a.db, cfg: Config{ChatGPTOutputKiB: 64, ResponsesMaxMiB: 32}}
		if err := next.loadRelaySetting(); err != nil {
			t.Fatal(err)
		}
		if got := next.chatGPTOutputLimit(); got != want || next.responsesBodyLimit() != body {
			t.Fatalf("reload returned %+v / %+v, want %+v / %+v", got, next.responsesBodyLimit(), want, body)
		}
	}

	config := chatGPTOutputLimitView{MaxKiB: 128, ConfigKiB: 128}
	check(config)
	save(`{"max_kib":16384}`, chatGPTOutputLimitView{MaxKiB: 16384, ConfigKiB: 128, Overridden: true})
	disabled := chatGPTOutputLimitView{MaxKiB: 0, ConfigKiB: 128, Overridden: true}
	save(`{"max_kib":0}`, disabled)
	loginRequest(t, r, ticket, "PUT", "settings/responses", `{"max_mib":48}`, 200)
	body = responsesLimitView{MaxMiB: 48, ConfigMiB: 32, Overridden: true}
	check(disabled)
	invalid := []string{
		`{}`, `{"max_kib":null}`, `{"max_kib":-1}`, `{"max_kib":16385}`,
		`{"max_kib":1.5}`, `{"max_kib":"32"}`, `{"max_mib":32}`,
		`{"use_config":false}`, `{"max_kib":0,"use_config":true}`, `{"max_kib":32,"use_config":true}`,
	}
	for _, payload := range invalid {
		loginRequest(t, r, ticket, "PUT", endpoint, payload, 400)
	}
	check(disabled)
	restart(chatGPTOutputLimitView{MaxKiB: 0, ConfigKiB: 64, Overridden: true})
	save(`{"use_config":true}`, config)
	restart(chatGPTOutputLimitView{MaxKiB: 64, ConfigKiB: 64})
	save(`{"max_kib":1}`, chatGPTOutputLimitView{MaxKiB: 1, ConfigKiB: 128, Overridden: true})
	restart(chatGPTOutputLimitView{MaxKiB: 1, ConfigKiB: 64, Overridden: true})

	// A failed update or reset must leave the last committed limits in effect.
	if err := a.db.Migrator().DropTable(&chatGPTOutputSetting{}); err != nil {
		t.Fatal(err)
	}
	for _, payload := range []string{`{"max_kib":0}`, `{"use_config":true}`} {
		loginRequest(t, r, ticket, "PUT", endpoint, payload, 500)
		check(chatGPTOutputLimitView{MaxKiB: 1, ConfigKiB: 128, Overridden: true})
	}
	type audit struct{ Total, Success, Failed int }
	result := readIntegration[audit](t, loginRequest(t, r, ticket, "GET", "audit?resource=settings&action=output_limit", "", 200))
	if result.Success != 4 || result.Failed != len(invalid)+2 || result.Total != 4+len(invalid)+2 {
		t.Fatalf("unexpected output limit audit: %+v", result)
	}
}
