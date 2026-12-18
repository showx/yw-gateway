package main

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestCLIWindowRead(t *testing.T) {
	if os.Getenv("YW_TEST_CODEX") != "1" {
		t.Skip("optional, queries official CLI")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
	defer cancel()
	s, err := queryCodex(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Log("Codex read succeeded. 5h provided:", s.Five != nil, "7d provided:", s.Seven != nil, "reset count provided:", s.Resets != nil)
}
func TestCodexSnapshot(t *testing.T) {
	now := time.Now()
	s, err := parseCodex([]byte(`{"rateLimits":{"primary":{"usedPercent":90,"windowDurationMins":15}},"rateLimitsByLimitId":{"codex":{"primary":{"usedPercent":17,"windowDurationMins":10080,"resetsAt":1812345678},"secondary":{"usedPercent":0,"windowDurationMins":300},"credits":{"balance":"9.15"},"planType":"pro"}},"rateLimitResetCredits":{"availableCount":0}}`), now)
	if err != nil || s.Five == nil || s.Five.Percent != 0 || s.Seven == nil || s.Seven.Percent != 17 || s.Seven.ResetAt.Unix() != 1812345678 || s.Credits != "9.15" || s.Resets == nil || *s.Resets != 0 {
		t.Fatal("unexpected usage reading", s, err)
	}
	if _, err := parseCodex([]byte(`{"rateLimits":{"primary":{"usedPercent":3,"windowDurationMins":600},"secondary":{"windowDurationMins":300}}}`), now); err == nil {
		t.Fatal("reported unsupported limits")
	}
}
