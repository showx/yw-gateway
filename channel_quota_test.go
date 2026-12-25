package main

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestChannelQuotaSchedule(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		s := channelQuotaSchedule{enabled: true}
		var started, finished atomic.Int32
		go s.run(ctx, func(round context.Context) {
			if started.Add(1) >= 3 {
				<-round.Done() // Simulate a slow query that must be cancelled.
			}
			finished.Add(1)
		})
		check := func(wantStarted, wantFinished int32) {
			t.Helper()
			synctest.Wait()
			if started.Load() != wantStarted || finished.Load() != wantFinished {
				t.Fatalf("started %d, finished %d, want %d/%d", started.Load(), finished.Load(), wantStarted, wantFinished)
			}
		}
		check(1, 1)
		time.Sleep(179 * time.Second)
		s.setEnabled(true)
		check(1, 1)
		time.Sleep(time.Second)
		check(2, 2)
		time.Sleep(3 * time.Minute)
		check(3, 2)
		time.Sleep(6 * time.Minute)
		check(3, 2)
		s.setEnabled(false)
		check(3, 3)
		time.Sleep(10 * time.Minute)
		check(3, 3)
		s.setEnabled(true)
		check(4, 3)
		stop()
		check(4, 4)
	})
}

func TestChannelQuotaSettingsMySQL(t *testing.T) {
	a := integrationApp(t)
	if err := a.loadChannelQuotaSetting(); err != nil {
		t.Fatal(err)
	}
	r := a.router()
	ticket := token()
	a.sessions[digest(ticket)] = time.Now().Add(time.Hour)
	const path = "settings/channel-quota"
	const disable = `{"enabled":false}`
	loginRequest(t, r, "invalid", "GET", path, "", 401)
	loginRequest(t, r, "invalid", "PUT", path, disable, 401)
	for _, body := range []string{`{}`, `{"enabled":null}`, `{"enabled":1}`} {
		loginRequest(t, r, ticket, "PUT", path, body, 400)
	}
	read := func() bool {
		return readIntegration[channelQuotaSetting](t, loginRequest(t, r, ticket, "GET", path, "", 200)).Enabled
	}
	if !read() {
		t.Fatal("automatic refresh should default to enabled")
	}
	for _, enabled := range []bool{false, true} {
		body := fmt.Sprintf(`{"enabled":%t}`, enabled)
		got := readIntegration[channelQuotaSetting](t, loginRequest(t, r, ticket, "PUT", path, body, 200))
		if got.Enabled != enabled || read() != enabled {
			t.Fatal("saved setting not applied")
		}
		reloaded := &App{db: a.db}
		if err := reloaded.loadChannelQuotaSetting(); err != nil || reloaded.quotaRefresh.enabled != enabled {
			t.Fatal("setting did not survive restart", err)
		}
		var event AuditEvent
		change := map[bool]string{true: "enable", false: "disable"}[enabled]
		if err := a.db.Last(&event).Error; err != nil || event.Resource != "settings" || event.Action != "channel_quota" || event.Change != change {
			t.Fatal("missing settings audit", err, event)
		}
	}
	if err := a.db.Migrator().DropTable(&channelQuotaSetting{}); err != nil {
		t.Fatal(err)
	}
	loginRequest(t, r, ticket, "PUT", path, disable, 500)
	if !read() {
		t.Fatal("failed write changed the schedule")
	}
}

func TestChannelQuotaRefreshMySQL(t *testing.T) {
	a := integrationApp(t)
	channels := []Channel{
		{Name: "good", AuthType: "chatgpt", Enabled: true, ChatProfile: "good"},
		{Name: "retry", AuthType: "chatgpt", Enabled: true, ChatProfile: "retry", WindowData: priorUsage},
		{Name: "queued", AuthType: "chatgpt", Enabled: true, ChatProfile: "queued"},
		{Name: "busy", AuthType: "chatgpt", Enabled: true, ChatProfile: "busy"},
		{Name: "expired", AuthType: "chatgpt", Enabled: true, ChatProfile: "expired", WindowData: `{"needs_reauth":true}`},
		{Name: "unbound", AuthType: "chatgpt", Enabled: true},
		{Name: "disabled", AuthType: "chatgpt", ChatProfile: "disabled"},
		{Name: "api", AuthType: "api_key", Enabled: true, Secret: "fixture"},
		{Name: "signed out", AuthType: "chatgpt", Enabled: true, ChatProfile: "signed-out"},
	}
	if err := a.db.Create(&channels).Error; err != nil {
		t.Fatal(err)
	}
	release, _ := a.tryChannelWindow(channels[3].ID)
	defer release()
	var calls atomic.Int32
	ready := make(chan string, len(channels))
	resume := make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	done := make(chan struct{})
	defer func() { cancel(); <-done }()
	go func() {
		defer close(done)
		a.refreshChannelQuotas(ctx, func(ctx context.Context, profile string) (Limits, error) {
			calls.Add(1)
			ready <- profile
			select {
			case <-resume:
			case <-ctx.Done():
				return Limits{}, ctx.Err()
			}
			switch profile {
			case "good":
				now := time.Now().UTC()
				return Limits{Seven: &UsageWindow{Percent: 18}, UpdatedAt: &now}, nil
			case "retry":
				return Limits{}, errProfileQuery
			case "signed-out":
				return Limits{}, errProfileSignedOut
			default:
				t.Errorf("unexpected scheduled query for %q", profile)
				return Limits{}, errProfileQuery
			}
		})
	}()
	for range 2 {
		select {
		case profile := <-ready:
			if profile != "good" && profile != "retry" {
				t.Fatal("unexpected query before releasing workers", profile)
			}
		case <-ctx.Done():
			t.Fatal("two workers should run in parallel")
		}
	}
	// Both workers are busy. A queued channel must be checked again before use.
	if err := a.db.Model(&channels[2]).Update("enabled", false).Error; err != nil {
		t.Fatal(err)
	}
	ticket := token()
	a.sessions[digest(ticket)] = time.Now().Add(time.Hour)
	r := a.router()
	loginRequest(t, r, ticket, "POST", fmt.Sprintf("windows/ch-%d/refresh", channels[0].ID), "{}", 429)
	const confirm = `{"confirm":true,"resets":1,"updated_at":"2026-01-01T00:00:00Z","email":"test@example.invalid","name":"good"}`
	loginRequest(t, r, ticket, "POST", fmt.Sprintf("channels/%d/use-reset", channels[0].ID), confirm, 429)
	if calls.Load() != 2 {
		t.Fatal("too many simultaneous queries")
	}
	close(resume)
	<-done
	if ctx.Err() != nil || calls.Load() != 3 {
		t.Fatal("missed or unexpected queries", ctx.Err(), calls.Load())
	}
	views := readIntegration[[]WindowView](t, loginRequest(t, r, ticket, "GET", "windows", "", 200))
	byID := map[uint64]WindowView{}
	for _, view := range views {
		byID[view.ChannelID] = view
	}
	if v := byID[channels[0].ID]; v.Seven == nil || v.Seven.Percent != 18 || v.UpdatedAt == nil || v.Error != "" {
		t.Fatal("automatic sample missing from the console cache", v)
	}
	if v := byID[channels[1].ID]; v.Seven == nil || v.Seven.Percent != 45 || v.Error == "" || v.NeedsReauth {
		t.Fatal("temporary error lost the previous sample or invalidated the login", v)
	}
	if !byID[channels[8].ID].NeedsReauth {
		t.Fatal("confirmed sign-out did not mark the channel for reauthorization")
	}
}
