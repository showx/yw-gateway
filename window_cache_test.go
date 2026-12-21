package main

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestWindowCacheRejectsDamagedWindow(t *testing.T) {
	for _, bad := range []string{
		`null`, `{}`, `"unknown"`, `{"percent":null}`, `{"percent":false}`,
		`{"percent":"0"}`, `{"percent":-0.01}`, `{"percent":100.01}`,
		`{"percent":1e999}`, `{"percent":0,"reset_at":"invalid"}`,
	} {
		raw := `{"five":` + bad + `,"seven":{"percent":0},"needs_reauth":true,"error":"signed out"}`
		ch := Channel{WindowData: raw}.windowView()
		local := WindowMonitor{Snapshot: raw, LastError: "retry"}.view()
		for _, v := range []WindowView{ch, local} {
			if v.Five != nil || v.Seven == nil || v.Seven.Percent != 0 {
				t.Fatalf("invalid window leaked or valid zero lost for %s: %+v", bad, v.Limits)
			}
		}
		if !ch.NeedsReauth || ch.Error != "signed out" || local.NeedsReauth || local.Error != "retry" {
			t.Fatalf("incorrect error source for %s", bad)
		}
	}
}

func TestWindowCacheInvalidJSONAndMetadata(t *testing.T) {
	for _, bad := range []string{"", "null", "[]", `{"five":{"percent":0}`, `{"seven":{}}extra`} {
		ch := Channel{WindowData: bad}.windowView()
		monitor := WindowMonitor{Snapshot: bad}.view()
		if ch.valid() || monitor.valid() {
			t.Fatalf("unexpected usage for %q", bad)
		}
	}
	v := Channel{WindowData: `{"updated_at":"invalid","five":{"percent":100},"seven":{},"needs_reauth":true}`}.windowView()
	if v.UpdatedAt != nil || v.Five == nil || v.Five.Percent != 100 || v.Seven != nil || !v.NeedsReauth {
		t.Fatal("malformed metadata must not erase other fields or provide an update time")
	}
}

func TestWindowCacheLegacyLimits(t *testing.T) {
	raw := `{"five":{"percent":0.125,"reset_at":"2030-01-01T10:00:00Z"},"seven":{"percent":100},"updated_at":"2029-12-31T19:00:00Z","plan":"pro","credits":"0","resets":0,"invites":2,"invites_at":"2029-12-31T18:00:00Z"}`
	var want Limits
	if err := json.Unmarshal([]byte(raw), &want); err != nil {
		t.Fatal(err)
	}
	ch := Channel{WindowData: raw}.windowView()
	monitor := WindowMonitor{AccountID: 1, Snapshot: raw}.view()
	for _, v := range []WindowView{ch, monitor} {
		if !reflect.DeepEqual(v.WindowState, WindowState{Limits: want}) {
			t.Fatalf("legacy limits changed for %s: %+v", v.Kind, v.WindowState)
		}
	}
}
