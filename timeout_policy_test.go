package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gin-gonic/gin"
)

func TestTimeoutPolicyConfig(t *testing.T) {
	t.Chdir(t.TempDir())
	const base = "port: 27831\ntimezone: Asia/Shanghai\nconcurrency: 5\ntimeout: 310\n"
	for _, tc := range []struct {
		section string
		ok      bool
	}{
		{"", true}, {"  codex: 1500\n  alert_seconds: 180", true},
		{"  chat: 0", false}, {"  codex: 3601", false}, {"  reasoning: -1", false},
		{"  warn_seconds: 0", false}, {"  alert_seconds: 60", false},
		{"  warn_seconds: 121", false}, {"  invalid: 900", false},
	} {
		raw := base
		if tc.section != "" {
			raw += "timeout_policy:\n" + tc.section + "\n"
		}
		if err := os.WriteFile("config.yaml", []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := readConfig()
		if (err == nil) != tc.ok {
			t.Fatalf("%q: %v", tc.section, err)
		}
		if err != nil {
			continue
		}
		want := defaultTimeoutPolicy()
		if tc.section != "" {
			want.Codex, want.AlertSeconds = 1500, 180
		}
		if cfg.TimeoutPolicy != want || cfg.timeoutSeconds("default") != 310 || cfg.shutdownGrace() != time.Duration(max(want.Codex, 1200)+10)*time.Second {
			t.Fatalf("settings not preserved: %+v", cfg)
		}
	}
}

func TestActiveRequestWarningsAndRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newApp(nil, Config{Timeout: 300}, time.UTC, nil)
		tr := newRequestTiming()
		finish := a.trackRequest(tr, "req", "fixture", "model", "codex")
		check := func(phase, warning string, quiet int64) {
			t.Helper()
			rows := a.active.snapshot(time.Now(), a.cfg.TimeoutPolicy)
			if len(rows) != 1 || rows[0].Phase != phase || rows[0].Warning != warning || rows[0].QuietMS != quiet || rows[0].TimeoutSeconds != 900 {
				t.Fatalf("expected %s %s quiet %d, got %+v", phase, warning, quiet, rows)
			}
		}
		time.Sleep(59999 * time.Millisecond)
		check("waiting", "none", 59999)
		time.Sleep(time.Millisecond)
		check("waiting", "slow", 60000)
		time.Sleep(time.Minute)
		check("waiting", "stalled", 120000)
		tr.activity("reasoning")
		check("reasoning", "none", 0)
		if tr.FirstOutputMS != nil {
			t.Fatal("activity fabricated output")
		}
		tr.outputPhase(time.Now(), "tool")
		time.Sleep(61 * time.Second)
		check("tool", "slow", 61000)
		tr.output(time.Now())
		check("output", "none", 0)
		finish()
		if len(a.active.snapshot(time.Now(), a.cfg.TimeoutPolicy)) != 0 {
			t.Fatal("activity leaked after return")
		}
		tr.complete(time.Now())
		raw := tr.encode()
		got := readTiming(raw)
		if got.TimeoutClass != "codex" || got.TimeoutSeconds != 900 || strings.Contains(raw, "fixture") {
			t.Fatalf("unexpected settlement %s", raw)
		}
	})
}

func TestActivityPhases(t *testing.T) {
	m := relayMeter{path: "/responses"}
	for _, tc := range []struct{ data, phase string }{
		{`{"type":"response.created"}`, ""},
		{`{"type":"response.reasoning_summary_text.delta","delta":"thinking"}`, "reasoning"},
		{`{"type":"ping"}`, ""},
		{`{"type":"response.function_call_arguments.delta","delta":"{}"}`, "tool"},
		{`{"type":"response.output_item.done","item":{"type":"function_call","name":"read"}}`, "tool"},
		{`{"type":"response.output_text.delta","delta":"hello"}`, "output"},
		{`{"type":"response.output_text.delta","delta":""}`, ""},
		{`{"choices":[{"delta":{"role":"assistant"}}]}`, ""},
		{`{"choices":[{"delta":{"reasoning_content":"thinking"}}]}`, "reasoning"},
		{`{"choices":[{"delta":{"tool_calls":[{"function":{"name":"tool"}}]}}]}`, "tool"},
		{`{"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"ideas"}}`, "reasoning"},
		{`{"type":"content_block_delta","delta":{"type":"input_json_delta","partial_json":"{}"}}`, "tool"},
		{`{"type":"content_block_delta","delta":{"type":"text_delta","text":"hi"}}`, "output"},
		{`{"usage":{"output_tokens":4}}`, ""},
	} {
		if !m.observe([]byte(tc.data), Route{}, true) || m.phase != tc.phase {
			t.Errorf("frame %s got %q expected %q", tc.data, m.phase, tc.phase)
		}
	}
}

// The first attempt uses part of the budget. The fallback cannot restart the clock.
func TestRelaySharedTimeoutAcrossAttempts(t *testing.T) {
	for _, tc := range []struct {
		class string
		limit int
	}{
		{"chat", 180}, {"codex", 900}, {"reasoning", 1200}, {"default", 300},
	} {
		t.Run(tc.class, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a := newApp(nil, Config{Timeout: 300}, time.UTC, nil)
				if a.client.Transport.(*http.Transport).ResponseHeaderTimeout != 0 {
					t.Fatal("shared response header limit")
				}
				original := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Request = original
				timing := newRequestTiming()
				defer a.trackRequest(timing, "id", "test", "m", tc.class)()
				start := time.Now()
				deadline := start.Add(time.Duration(tc.limit) * time.Second)
				attempts := 0
				a.client.Transport = breakerTransport(func(req *http.Request) (*http.Response, error) {
					attempts++
					d, ok := req.Context().Deadline()
					if !ok || !d.Equal(deadline) {
						t.Fatalf("attempt %d deadline %v expected %v", attempts, d, deadline)
					}
					switch attempts {
					case 1:
						time.Sleep(45 * time.Second)
						return &http.Response{StatusCode: 429, Body: http.NoBody}, nil
					case 2:
						<-req.Context().Done()
						return nil, req.Context().Err()
					}
					t.Fatal("retry after deadline")
					return nil, nil
				})
				r := relayRequest{path: "/responses", model: "m"}
				u := Usage{timing: timing}
				r.forward(c, a.client, []Route{{BaseURL: "http://a.invalid"}, {BaseURL: "http://b.invalid"}, {BaseURL: "http://c.invalid"}}, "id", &u)
				if u.Status != 504 || w.Code != 504 || timing.EndReason != "upstream_timeout" || !time.Now().Equal(deadline) || attempts != 2 || c.Request != original || a.client.Timeout != 300*time.Second {
					t.Fatalf("result=%d/%d elapsed=%s reason=%s attempts=%d", u.Status, w.Code, time.Since(start), timing.EndReason, attempts)
				}
			})
		})
	}
}

func TestAPIKeyWriteFailureCancelsBeforeClose(t *testing.T) {
	w := &streamOutcomeWriter{ResponseRecorder: httptest.NewRecorder(), stop: "write"}
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	r := relayRequest{path: "/responses", model: "m", stream: true}
	closed := make(chan error, 1)
	client := &http.Client{Transport: breakerTransport(func(req *http.Request) (*http.Response, error) {
		resp := nativeResponse(200, "text/event-stream", "")
		resp.Body = &closeCheckBody{Reader: strings.NewReader(nativeEvents), ctx: req.Context(), closed: closed}
		return resp, nil
	})}
	u := Usage{timing: newRequestTiming()}
	u.timing.TimeoutSeconds = 900
	r.forward(c, client, []Route{{BaseURL: "http://a.invalid"}}, "id", &u)
	select {
	case err := <-closed:
		if err != context.Canceled || u.Status != 499 || u.timing.EndReason != "client_write_failed" {
			t.Fatalf("upstream at close=%v status=%d reason=%s", err, u.Status, u.timing.EndReason)
		}
	default:
		t.Fatal("upstream still open")
	}
}

func TestRelayDeadlineAndCancellationDuringStream(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			a := newApp(nil, Config{Timeout: 300}, time.UTC, nil)
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequestWithContext(ctx, "POST", "/v1/responses", nil)
			tr := newRequestTiming()
			defer a.trackRequest(tr, "id", "test", "m", "codex")()
			a.client.Transport = breakerTransport(func(req *http.Request) (*http.Response, error) {
				time.Sleep(305 * time.Second)
				if cancelled {
					time.AfterFunc(time.Second, cancel)
				}
				body := io.MultiReader(strings.NewReader("data: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\n"), pendingResponseBody{req.Context()})
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(body)}, nil
			})
			r := relayRequest{path: "/responses", model: "m", stream: true}
			u := Usage{timing: tr}
			r.forward(c, a.client, []Route{{BaseURL: "http://a.invalid"}}, "id", &u)
			status, reason, elapsed := 504, "upstream_timeout", 900*time.Second
			if cancelled {
				status, reason, elapsed = 499, "client_after_output", 306*time.Second
			}
			if tr.FirstOutputMS == nil || *tr.FirstOutputMS != 305000 || u.Status != status || w.Code != 200 || tr.EndReason != reason || time.Since(tr.started) != elapsed {
				t.Fatalf("cancel=%v result=%d/%d reason=%s elapsed=%v", cancelled, w.Code, u.Status, tr.EndReason, time.Since(tr.started))
			}
		})
	}
}
