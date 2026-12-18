package main

import (
	"net/http"
	"testing"
	"time"
)

func TestHeaderWindowsMapping(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	h := http.Header{}
	h.Set("x-codex-primary-window-minutes", "10080")
	h.Set("x-codex-primary-used-percent", "14.5")
	h.Set("x-codex-primary-reset-at", "1800000300")
	h.Set("x-codex-primary-reset-after-seconds", "900")
	h.Set("x-codex-secondary-window-minutes", "300")
	h.Set("x-codex-secondary-used-percent", "0")
	h.Set("x-codex-secondary-reset-after-seconds", "0")
	five, seven := headerWindows(h, now)
	if five == nil || five.Percent != 0 || five.ResetAt == nil || !five.ResetAt.Equal(now) {
		t.Fatalf("expected explicit 0%% and immediate reset, got %+v", five)
	}
	if seven == nil || seven.Percent != 14.5 || seven.ResetAt == nil || !seven.ResetAt.Equal(now.Add(5*time.Minute)) {
		t.Fatalf("weekly window should use the upstream timestamp, got %+v", seven)
	}
}

func TestHeaderWindowsMissingData(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	h := http.Header{
		"x-codex-primary-window-minutes": {"300"},
		"x-codex-primary-used-percent":   {"100"},
	}
	five, seven := headerWindows(h, now)
	if five == nil || five.Percent != 100 || five.ResetAt != nil || seven != nil {
		t.Fatalf("missing reset or weekly limit must stay unknown: %+v %+v", five, seven)
	}
	h.Set("x-codex-primary-reset-at", "1800000000000") // Not Unix seconds.
	h.Set("x-codex-primary-reset-after-seconds", "60")
	five, _ = headerWindows(h, now)
	if five == nil || five.ResetAt == nil || !five.ResetAt.Equal(now.Add(time.Minute)) {
		t.Fatalf("expected relative reset, got %+v", five)
	}
	h.Set("x-codex-primary-reset-at", "1799999999")
	five, _ = headerWindows(h, now)
	if five == nil || five.ResetAt == nil || !five.ResetAt.Before(now) {
		t.Fatalf("must not roll an expired reset into the future: %+v", five)
	}
}

func TestHeaderWindowsInvalidData(t *testing.T) {
	for _, tt := range []struct{ minutes, percent string }{
		{"", "98"}, {"60", "99"}, {"300", ""}, {"10080", "NaN"},
		{"300", "+Inf"}, {"10080", "-1"}, {"300", "100.1"}, {"300", "abc"},
	} {
		h := http.Header{}
		h.Set("x-codex-secondary-window-minutes", tt.minutes)
		h.Set("x-codex-secondary-used-percent", tt.percent)
		h.Set("x-codex-secondary-reset-after-seconds", "60")
		if five, seven := headerWindows(h, time.Now()); five != nil || seven != nil {
			t.Errorf("unexpected window for %+v", tt)
		}
	}
}
