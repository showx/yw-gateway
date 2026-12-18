package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOperationsStatusMySQL(t *testing.T) {
	a := integrationApp(t)
	t.Chdir(t.TempDir())
	if err := os.Mkdir(".private", 0700); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if guardStatus(".private", now).State != "unknown" || backupStatus(".private", now).Status != "unknown" {
		t.Fatal("empty dir must not report healthy")
	}
	write := func(file, body string) {
		if err := os.WriteFile(filepath.Join(".private", file), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	stamp := now.Format(time.RFC3339Nano)
	write("watchdog.json", fmt.Sprintf(`{"worker_pid":%d,"state":"running","session":"hidden-value","heartbeat_at":%q,"restart_count":2}`, os.Getpid(), stamp))
	write("auto-backup.json", fmt.Sprintf(`{"status":"ok","checked_at":%q,"last_success":%q,"size_bytes":500,"sha256":"hidden-value"}`, stamp, stamp))
	if guardStatus(".private", now).State != "running" || backupStatus(".private", now).Status != "ok" {
		t.Fatal("valid state missed")
	}
	if guardStatus(".private", now.Add(3*time.Minute)).State != "inactive" || backupStatus(".private", now.Add(time.Hour)).Status != "stale" {
		t.Fatal("stale state accepted")
	}
	ch := Channel{Enabled: true, Name: "test", BaseURL: "https://mock.invalid", Secret: "hidden-value", Protocol: "openai"}
	if err := a.db.Create(&ch).Error; err != nil {
		t.Fatal(err)
	}
	route := Route{ChannelID: ch.ID, Protocol: ch.Protocol, BaseURL: ch.BaseURL, ConfigTag: ch.Secret, UpstreamModel: "mock"}
	for range 3 {
		trial, _ := a.breakers.acquire(route)
		trial.finish(502, true)
	}
	r := a.router()
	loginRequest(t, r, "unknown", "GET", "operations", "", 401)
	ticket := token()
	a.sessions[digest(ticket)] = time.Now().Add(time.Minute)
	b := string(loginRequest(t, r, ticket, "GET", "operations", "", 200))
	if strings.Contains(b, "hidden-value") || !strings.Contains(b, `"restart_count":2`) || !strings.Contains(b, `"state":"open"`) {
		t.Fatal("incorrect redaction or status")
	}
	write("auto-backup.json", fmt.Sprintf(`{"status":"running","checked_at":%q,"last_success":""}`, stamp))
	if backupStatus(".private", now).Status != "running" {
		t.Fatal("first backup not recognized")
	}
}
