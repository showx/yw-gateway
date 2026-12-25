package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestProfileRelayAuthRefresh(t *testing.T) {
	for _, codes := range [][]int{{200}, {401, 200}, {401, 401}, {401, 429}, {403}, {404}, {429}, {503}} {
		p := new(transportProfile)
		send := func(ctx context.Context, _ string, path string, body []byte, h http.Header) (*http.Response, error) {
			return sendChatGPT(ctx, path, body, h, callbackRoundTrip(func(req *http.Request) (*http.Response, error) {
				req.Body.Close()
				code := codes[len(p.refresh)-1]
				if code == 200 {
					return nativeResponse(code, "text/event-stream", nativeEvents), nil
				}
				return nativeResponse(code, "application/json", `{"error":{"code":"token_expired","message":"private-detail"}}`), nil
			}), p.open)
		}
		rec, u := runNativeFixture(t, "/responses", nativeToolBody, send, "127.0.0.1:50000")
		final := codes[len(codes)-1]
		if len(p.refresh) != len(codes) || (u.profile.failure != "") != (final == 401) ||
			u.hasProfileResult() != (final == 401 || final == 200) || strings.Contains(rec.Body.String()+u.Error, "private-detail") {
			t.Fatalf("unexpected auth outcome for %v: %+v", codes, u.profile)
		}
	}
}

func TestProfileRelayAuthErrors(t *testing.T) {
	for _, tc := range []struct {
		name, status string
		openErr      error
		reauth       bool
	}{
		{"missing profile", "", errMissingProfile, true},
		{"unavailable CLI", "", errors.New("private-detail unauthorized 401"), false},
		{"cancelled", "", context.Canceled, false},
		{"signed out", `{"authMethod":null,"authToken":null}`, nil, true},
		{"API login", `{"authMethod":"apikey","authToken":"private-detail"}`, nil, true},
		{"unknown login", `{"authMethod":"other"}`, nil, false},
		{"missing fields", `{}`, nil, false},
		{"failed refresh", `{"authMethod":"chatgpt","authToken":null}`, nil, false},
		{"malformed result", `{"authMethod":"chatgpt","authToken":"private-detail\n"}`, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			send := func(ctx context.Context, _ string, path string, body []byte, h http.Header) (*http.Response, error) {
				return sendChatGPT(ctx, path, body, h, nil, func() (chatGPTSession, error) {
					return &transportProfile{status: tc.status}, tc.openErr
				})
			}
			rec, u := runNativeFixture(t, "/images/generations", `{"model":"public"}`, send, "127.0.0.1:50000")
			if u.Status != 502 || u.hasProfileResult() != tc.reauth || strings.Contains(rec.Body.String()+u.Error+u.profile.failure, "private-detail") {
				t.Fatalf("unexpected auth result %+v", u.profile)
			}
		})
	}
}

func TestProfileRelayAuthInBand(t *testing.T) {
	for _, tc := range []struct {
		body   string
		reauth bool
	}{
		{`{"type":"response.failed","response":{"error":{"code":"token_invalidated"}}}`, true},
		{`{"type":"response.failed","response":{"error":{"type":"authentication_error","code":null}}}`, true},
		{`{"type":"error","code":"invalid_token","message":"private-detail"}`, true},
		{`{"type":"error","code":"usage_limit_reached","message":"unauthorized 401"}`, false},
		{`{"type":"response.failed","response":{"error":{"code":"server_error"}}}`, false},
	} {
		for _, stream := range []string{"true", "false"} {
			body := strings.Replace(nativeToolBody, `"stream":true`, `"stream":`+stream, 1)
			rec, u := runNativeFixture(t, "/responses", body, func(context.Context, string, string, []byte, http.Header) (*http.Response, error) {
				return nativeResponse(200, "text/event-stream", "data: "+tc.body+"\n\n"), nil
			}, "127.0.0.1:50000")
			if u.Status != 502 || u.hasProfileResult() != tc.reauth || strings.Contains(rec.Body.String(), "private-detail") {
				t.Fatalf("stream=%s, unexpected auth outcome for %s", stream, tc.body)
			}
		}
		var meter relayMeter
		if meter.observe([]byte(tc.body), Route{APIKey: "fixture-key"}, true) || meter.profileRejected {
			t.Fatal("API Key errors must not affect ChatGPT login status")
		}
	}
}

func TestProfileRelayAuthTurn(t *testing.T) {
	for _, tc := range []struct {
		name, account, method, params string
		reauth, success               bool
	}{
		{"signed out", `{"account":null}`, "", "", true, false},
		{"incomplete", `{}`, "", "", false, false},
		{"rejected", "", "error", `{"threadId":"a","turnId":"b","willRetry":false,"error":{"codexErrorInfo":"unauthorized"}}`, true, false},
		{"retry", "", "error", `{"threadId":"a","turnId":"b","willRetry":true,"error":{"codexErrorInfo":"unauthorized"}}`, false, true},
		{"foreign turn", "", "error", `{"threadId":"a","turnId":"other","error":{"codexErrorInfo":"unauthorized"}}`, false, false},
		{"failed turn", "", "turn/completed", `{"threadId":"a","turn":{"id":"b","status":"failed","error":{"codexErrorInfo":{"httpConnectionFailed":{"httpStatusCode":401}}}}}`, true, false},
		{"quota", "", "error", `{"threadId":"a","turnId":"b","error":{"codexErrorInfo":"usageLimitExceeded","message":"401 unauthorized"}}`, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := textFixture()
			if tc.account != "" {
				s.reply["account/read"] = tc.account
			} else {
				s.events = append([]rpcEvent{textRPC(tc.method, tc.params)}, s.events...)
			}
			_, u := fakeChatGPT(t, s, "/chat/completions", `{"model":"public","messages":[{"role":"user","content":"test"}]}`)
			if (u.Status == 200) != tc.success || (u.profile.failure != "") != tc.reauth || u.hasProfileResult() != (tc.reauth || tc.success) {
				t.Fatalf("unexpected auth result %+v", u.profile)
			}
		})
	}
}

func TestProfileRelayAuthRecovery(t *testing.T) {
	now := time.Now().UTC()
	earlier, later := now.Add(-time.Second), now.Add(time.Second)
	s := cachedWindowState(priorUsage)
	failure := Usage{Status: 502, profile: profileObservation{started: now, failure: errProfileRejected.Error()}}
	if !s.mergeProfileUsage(failure) {
		t.Fatal("missed rejection without quota headers")
	}
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	s = Channel{WindowData: string(raw)}.windowView().WindowState
	if !s.NeedsReauth || s.Error != errProfileRejected.Error() || s.Seven == nil || s.Seven.Percent != 45 || s.AuthCheckedAt == nil || !s.AuthCheckedAt.Equal(now) {
		t.Fatal("rejection did not survive reloading with the prior sample")
	}
	if s.recordProfileResult(t.Context(), Limits{}, errProfileQuery) {
		t.Fatal("an inconclusive check must keep the sign-out")
	}
	for _, u := range []Usage{
		{Status: 200}, // Local image redisplay, no actual request.
		{Status: 200, profile: profileObservation{started: earlier}},
		{Status: 429, profile: profileObservation{started: later}, quota: &Limits{Seven: &UsageWindow{Percent: 100}, UpdatedAt: &later}},
		{Status: 502, profile: profileObservation{started: later}},
	} {
		if s.mergeProfileUsage(u) || !s.NeedsReauth || s.Error == "" {
			t.Fatal("an unrelated or late result dismissed a confirmed rejection")
		}
	}
	if !s.mergeProfileUsage(Usage{Status: 200, profile: profileObservation{started: later}}) ||
		s.NeedsReauth || s.Error != "" || s.Seven.Percent != 45 || s.mergeProfileUsage(failure) {
		t.Fatal("new successful request must recover even without usage headers and reject stale failures")
	}
}
