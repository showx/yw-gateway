package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestChatGPTLiveQuota(t *testing.T) {
	for _, stream := range []bool{true, false} {
		session := textFixture()
		const method = "account/rateLimits/updated"
		events := []rpcEvent{
			textRPC(method, `{"rateLimits":{"limitId":"codex","primary":{"usedPercent":50,"windowDurationMins":300}}}`),
			textRPC(method, `{"rateLimits":{"limitId":"codex","primary":{"usedPercent":88,"windowDurationMins":300},"secondary":{"usedPercent":27,"windowDurationMins":10080},"internal":"internal-marker"}}`),
			textRPC(method, `{"rateLimits":{"limitId":"model-private","primary":{"usedPercent":100,"windowDurationMins":300}}}`),
			textRPC(method, `{"rateLimits":"broken"}`),
		}
		session.events = append(events, session.events...)
		body := simpleChatGPT
		if stream {
			body = `{"model":"public","stream":true,"input":"test prompt"}`
		}
		rec, u := fakeChatGPT(t, session, "/responses", body)
		if rec.Code != 200 || u.Status != 200 || u.Input != 91 || u.Output != 6 || len(session.calls) != 3 ||
			strings.Contains(rec.Body.String(), "usedPercent") || u.quota == nil || u.quota.Five == nil || u.quota.Seven == nil ||
			u.quota.Five.Percent != 88 || u.quota.Seven.Percent != 27 || u.quota.UpdatedAt == nil {
			t.Fatal("live quota must be normalized without affecting generation or triggering another call")
		}
	}
}

func TestProfileQuotaOrderingMySQL(t *testing.T) {
	a := integrationApp(t)
	now := time.Now().UTC()
	earlier, later := now.Add(-time.Minute), now.Add(time.Minute)
	zero := 0
	start := WindowState{Limits: Limits{Five: &UsageWindow{Percent: 2}, Seven: &UsageWindow{Percent: 11}, Credits: "4", Resets: &zero, UpdatedAt: &earlier}, Error: "timeout"}
	raw, _ := json.Marshal(start)
	ch := Channel{AuthType: "chatgpt", ChatProfile: "current", Name: "quota", WindowData: string(raw)}
	if err := a.db.Create(&ch).Error; err != nil {
		t.Fatal(err)
	}
	read := func() WindowView {
		var current Channel
		if err := a.db.First(&current, ch.ID).Error; err != nil {
			t.Fatal(err)
		}
		return current.windowView()
	}
	route := Route{ChannelID: ch.ID, ChatProfile: ch.ChatProfile}
	good := Limits{Five: &UsageWindow{Percent: 10}, Seven: &UsageWindow{Percent: 17}, UpdatedAt: &now}
	a.observeProfileQuota(route, good)
	s := read()
	if s.Error != "" || s.Five == nil || s.Five.Percent != 10 || s.Seven == nil || s.Seven.Percent != 17 ||
		!s.PreviousCredits || !s.PreviousResets || s.Credits != "4" || s.Resets == nil || *s.Resets != 0 {
		t.Fatal("live windows missing or older point/reset balances were passed off as current")
	}
	old := Route{ChannelID: ch.ID, ChatProfile: "replaced"}
	other := Limits{Five: &UsageWindow{Percent: 93}, Seven: &UsageWindow{Percent: 98}, UpdatedAt: &later}
	a.observeProfileQuota(old, other)
	a.observeProfileQuota(route, Limits{Five: other.Five, UpdatedAt: &later})
	other.UpdatedAt = &earlier
	a.observeProfileQuota(route, other)
	if s = read(); s.Five == nil || s.Five.Percent != 10 || s.Seven == nil || s.Seven.Percent != 17 || s.UpdatedAt == nil || !s.UpdatedAt.Equal(now) {
		t.Fatal("unrelated, partial or late sample overwrote the latest complete account sample")
	}
	if err := a.db.Model(&ch).Update("window_data", `{"needs_reauth":true}`).Error; err != nil {
		t.Fatal(err)
	}
	a.observeProfileQuota(route, good)
	if !read().NeedsReauth {
		t.Fatal("passive updates must not clear confirmed sign-out")
	}
}
