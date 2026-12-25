package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestActiveRequestsMySQL(t *testing.T) {
	a := integrationApp(t)
	a.network.running = true
	create := func(v any) {
		t.Helper()
		if err := a.db.Create(v).Error; err != nil {
			t.Fatal(err)
		}
	}
	ch := Channel{Name: "fixture", Protocol: "openai", ChatProfile: "fixture", AuthType: "chatgpt", Enabled: true}
	create(&ch)
	create(&Model{Name: "public", UpstreamModel: "upstream", ChannelID: ch.ID, Enabled: true, InputPrice: 1, OutputPrice: 2})
	e := Employee{Name: "fixture-employee", Enabled: true, ChannelIDs: []uint64{ch.ID}}
	create(&e)
	key, err := createKey(a.db, e.ID, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	router := a.router()
	ticket := token()
	a.sessions[digest(ticket)] = time.Now().Add(time.Hour)
	get := func(url string) []byte {
		t.Helper()
		return loginRequest(t, router, ticket, "GET", url, "", 200)
	}
	loginRequest(t, router, "invalid", "GET", "active-requests", "", 401)
	settings := readIntegration[struct {
		Policy timeoutPolicy `json:"timeout_policy"`
	}](t, get("settings"))
	if settings.Policy != defaultTimeoutPolicy() {
		t.Fatalf("settings %+v", settings)
	}
	active := func() []activeRequestView {
		t.Helper()
		data := get("active-requests")
		if strings.Contains(string(data), key) || strings.Contains(string(data), "private prompt") {
			t.Fatal("leaked private data")
		}
		snap := readIntegration[struct {
			Requests []activeRequestView
			Warn     int `json:"warn_seconds"`
			Alert    int `json:"alert_seconds"`
		}](t, data)
		if snap.Requests == nil || snap.Warn != 60 || snap.Alert != 120 {
			t.Fatal("invalid snapshot")
		}
		return snap.Requests
	}
	for _, tc := range []struct {
		agent, extra, class string
		limit               int
	}{
		{"chat-sdk", "", "chat", 180},
		{"codex_cli_rs/1", "", "codex", 900},
		{"codex_cli_rs/1", `,"reasoning":{"effort":"high"}`, "reasoning", 1200},
	} {
		var id string
		a.codexRequest = func(ctx context.Context, _, _ string, _ []byte, _ http.Header) (*http.Response, error) {
			d, ok := ctx.Deadline()
			if limit := time.Duration(tc.limit) * time.Second; !ok || time.Until(d) > limit || time.Until(d) < limit-time.Second {
				t.Fatalf("%s actual deadline %v", tc.class, d)
			}
			rows := active()
			if len(rows) != 1 || rows[0].Phase != "waiting" || rows[0].Employee != e.Name || rows[0].Model != "public" || rows[0].TimeoutClass != tc.class || rows[0].TimeoutSeconds != tc.limit {
				t.Fatalf("in-flight %+v", rows)
			}
			id = rows[0].RequestID
			a.active.mu.Lock()
			entry := a.active.byID[id]
			a.active.mu.Unlock()
			entry.note("tool", time.Now().Add(-61*time.Second))
			counts := readIntegration[attentionCounts](t, get("attention"))
			if counts.SlowRequests != 1 || counts.StalledRequests != 0 || counts.AlertSeconds != 120 {
				t.Fatal("missing early warning")
			}
			entry.note("reasoning", time.Now().Add(-121*time.Second))
			counts = readIntegration[attentionCounts](t, get("attention"))
			if counts.SlowRequests != 0 || counts.StalledRequests != 1 || active()[0].Warning != "stalled" {
				t.Fatal("missing escalation")
			}
			entry.note("output", time.Now())
			if active()[0].Warning != "none" {
				t.Fatal("warning survived progress")
			}
			return nativeResponse(200, "text/event-stream", "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"usage\":{\"input_tokens\":10,\"output_tokens\":2}}}\n\n"), nil
		}
		req := httptest.NewRequest("POST", "http://127.0.0.1:27831/v1/responses", strings.NewReader(`{"model":"public","input":[],"instructions":"private prompt","stream":true`+tc.extra+"}"))
		req.RemoteAddr = "127.0.0.1:3344"
		req.Header.Set("User-Agent", tc.agent)
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != 200 || id == "" || len(active()) != 0 {
			t.Fatalf("unexpected completion: %d", rec.Code)
		}
		var call Call
		if err := a.db.Where("request_id=?", id).Take(&call).Error; err != nil {
			t.Fatal(err)
		}
		timing := readTiming(call.TimingData)
		if call.Status != 200 || call.Held != 0 || call.InputTokens != 10 || call.OutputTokens != 2 || timing == nil || timing.TimeoutClass != tc.class || timing.TimeoutSeconds != tc.limit {
			t.Fatalf("incorrect settlement for %s", tc.class)
		}
	}
}
