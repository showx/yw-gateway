package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// No CLI or user login is involved in these tests.
type profileFixture struct {
	t               *testing.T
	account, limits string
	calls           int
}

func (f *profileFixture) Call(method string, params any, result any) error {
	f.t.Helper()
	f.calls++
	response := f.account
	switch f.calls {
	case 1:
		opts, ok := params.(map[string]bool)
		refresh, present := opts["refreshToken"]
		if method != "account/read" || !ok || len(opts) != 1 || !present || refresh {
			f.t.Fatal("expected account/read before requesting usage")
		}
	case 2:
		if method != "account/rateLimits/read" || params != nil {
			f.t.Fatal("expected isolated usage request")
		}
		response = f.limits
	default:
		f.t.Fatal("unexpected additional call")
	}
	if response == "" {
		return errors.New("hidden-fixture-secret")
	}
	return json.Unmarshal([]byte(response), result)
}

const signedInFixture = `{"account":{"type":"chatgpt","email":"hidden-fixture@example.invalid"}}`
const priorUsage = `{"seven":{"percent":45},"updated_at":"2026-01-01T00:00:00Z","plan":"pro"}`

func TestProfileRefreshOutcomes(t *testing.T) {
	for _, tc := range []struct {
		label, account, limits, want string
		reauth                       bool
		calls                        int
	}{
		{"signed out", `{"account":null}`, "", "未登录", true, 1},
		{"wrong account", `{"account":{"type":"apiKey"}}`, "", "未登录", true, 1},
		{"unknown account", `{"account":{"type":"unknown"}}`, "", "无法确认", false, 1},
		{"missing account", `{}`, "", "无法确认", false, 1},
		{"read error", "", "", "无法确认", false, 1},
		{"query error", signedInFixture, "", "用量查询失败", false, 2},
		{"invalid limits", signedInFixture, `{"rateLimits":"hidden-fixture"}`, "用量查询失败", false, 2},
		{"no eligible window", signedInFixture, `{"rateLimits":{"primary":{"usedPercent":10,"windowDurationMins":60}}}`, "未提供", false, 2},
	} {
		t.Run(tc.label, func(t *testing.T) {
			p := &profileFixture{t: t, account: tc.account, limits: tc.limits}
			sample, err := readProfileSample(p)
			state := Channel{WindowData: priorUsage}.windowView().WindowState
			state.recordProfileResult(context.Background(), sample, err)
			cache, e := json.Marshal(state)
			if e != nil || strings.Contains(string(cache), "hidden-fixture") {
				t.Fatal("private response or failure details in cache")
			}
			v := Channel{WindowData: string(cache)}.windowView()
			if p.calls != tc.calls || !strings.Contains(v.Error, tc.want) || v.NeedsReauth != tc.reauth || v.Seven == nil || v.Seven.Percent != 45 || v.Plan != "pro" || v.UpdatedAt == nil || v.UpdatedAt.Format(time.RFC3339) != "2026-01-01T00:00:00Z" {
				t.Fatal("failure should be classified and preserve previous sample")
			}
		})
	}
}

func TestProfileRecovery(t *testing.T) {
	var state WindowState
	ctx := context.Background()
	state.recordProfileResult(ctx, Limits{}, errors.New("hidden-fixture-secret"))
	if state.NeedsReauth || !strings.Contains(state.Error, "CLI") || strings.Contains(state.Error, "hidden-fixture") {
		t.Fatal("unexpected initialization error")
	}
	timedOut, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer cancel()
	state.recordProfileResult(timedOut, Limits{}, errProfileAccount)
	if state.NeedsReauth || !strings.Contains(state.Error, "超时") {
		t.Fatal("timeout is not evidence of a lost login")
	}
	state.recordProfileResult(ctx, Limits{}, errMissingProfile)
	if !state.NeedsReauth || state.Error == "" {
		t.Fatal("missing profile requires reauthorization")
	}
	p := &profileFixture{t: t, account: signedInFixture, limits: `{"rateLimits":{"primary":{"usedPercent":0,"windowDurationMins":300}}}`}
	sample, err := readProfileSample(p)
	state.recordProfileResult(ctx, sample, err)
	b, e := json.Marshal(state)
	if e != nil || state.Five == nil || state.Five.Percent != 0 || state.UpdatedAt == nil || state.NeedsReauth || state.Error != "" || strings.Contains(string(b), "needs_reauth") || strings.Contains(string(b), "hidden-fixture") {
		t.Fatal("successful usage refresh did not clear prior failure")
	}
}

func TestProfileRepeatedFailuresMySQL(t *testing.T) {
	a := integrationApp(t)
	r := a.router()
	ticket := token()
	a.sessions[digest(ticket)] = time.Now().Add(time.Hour)
	// Empty profile fails locally without opening a CLI process.
	ch := Channel{Name: "fixture", AuthType: "chatgpt", WindowData: priorUsage}
	if err := a.db.Create(&ch).Error; err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("windows/ch-%d/refresh", ch.ID)
	for range 2 {
		raw := loginRequest(t, r, ticket, "POST", path, "{}", 200)
		view := readIntegration[WindowView](t, raw)
		if !strings.Contains(string(raw), `"needs_reauth":true`) || view.Seven == nil || view.Seven.Percent != 45 || view.Error == "" {
			t.Fatal("repeated failure should preserve error and last sample")
		}
	}
	views := readIntegration[[]WindowView](t, loginRequest(t, r, ticket, "GET", "windows", "", 200))
	for _, v := range views {
		if v.ChannelID == ch.ID && v.NeedsReauth && v.Error != "" && v.Seven != nil && v.Seven.Percent == 45 {
			return
		}
	}
	t.Fatal("lost profile error after reloading windows")
}

func TestProfileReplacedDuringRefreshMySQL(t *testing.T) {
	a := integrationApp(t)
	ch := Channel{Name: "fixture", AuthType: "chatgpt", WindowData: priorUsage}
	if err := a.db.Create(&ch).Error; err != nil {
		t.Fatal(err)
	}
	if err := a.db.Model(&Channel{}).Where("id = ?", ch.ID).Updates(map[string]any{"chat_profile": "replacement", "window_data": ""}).Error; err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/test", nil)
	c.Params = gin.Params{{Key: "id", Value: fmt.Sprintf("ch-%d", ch.ID)}}
	// Only the previous, empty profile is passed to the refresh.
	a.profileLimits(c, ch)
	var updated Channel
	if w.Code != 409 || a.db.First(&updated, ch.ID).Error != nil || updated.WindowData != "" {
		t.Fatal("stale failure must not modify replacement profile")
	}
}
