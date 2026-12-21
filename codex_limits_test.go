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

func TestCodexPartialQuota(t *testing.T) {
	now := time.Unix(1800000000, 0).UTC()
	for _, tc := range []struct {
		name, raw, credits string
		resets             int // -1 means absent
	}{
		{"zero balance", `{"rateLimits":{"credits":{"balance":0}}}`, "0", -1},
		{"unlimited", `{"rateLimitsByLimitId":{"codex":{"credits":{"balance":null,"unlimited":true}}}}`, "不限", -1},
		{"no resets left", `{"rateLimitResetCredits":{"availableCount":0}}`, "", 0},
		{"resets only", `{"rateLimits":{"primary":{"usedPercent":110,"windowDurationMins":300}},"rateLimitResetCredits":{"availableCount":2}}`, "", 2},
		{"negative resets ignored", `{"rateLimits":{"credits":{"balance":"8.20"}},"rateLimitResetCredits":{"availableCount":-1}}`, "8.20", -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := parseCodex([]byte(tc.raw), now)
			if err != nil || s.Five != nil || s.Seven != nil || s.Credits != tc.credits || s.UpdatedAt == nil || !s.UpdatedAt.Equal(now) {
				t.Fatal("unexpected partial sample", s, err)
			}
			if tc.resets < 0 && s.Resets != nil || tc.resets >= 0 && (s.Resets == nil || *s.Resets != tc.resets) {
				t.Fatal("incorrect reset count", s.Resets)
			}
		})
	}
}

func TestCodexBuckets(t *testing.T) {
	now := time.Unix(1800000000, 0).UTC()
	s, err := parseCodex([]byte(`{
		"rateLimitsByLimitId":{
			"codex":{"primary":{"usedPercent":12.5,"windowDurationMins":300,"resetsAt":"unknown"},
				"secondary":{"usedPercent":99,"windowDurationMins":300,"resetsAt":1812345678}},
			"spark":"unrelated"
		},
		"rateLimits":{"limitId":"codex","planType":"pro","credits":{"balance":1.5},
			"primary":{"usedPercent":91,"windowDurationMins":300,"resetsAt":1812345678},
			"secondary":{"usedPercent":100,"windowDurationMins":10080,"resetsAt":1812345678000}}
	}`), now)
	if err != nil || s.Five == nil || s.Five.Percent != 12.5 || s.Five.ResetAt != nil ||
		s.Seven == nil || s.Seven.Percent != 100 || s.Seven.ResetAt != nil || s.Plan != "pro" || s.Credits != "1.5" {
		t.Fatal("failed to prioritize named primary or fill missing fields", s, err)
	}
	s, err = parseCodex([]byte(`{
		"rateLimitsByLimitId":{"codex":{}},
		"rateLimits":{"primary":{"usedPercent":"invalid","windowDurationMins":300},
			"secondary":{"usedPercent":25,"windowDurationMins":300,"resetsAt":-1}}
	}`), now)
	if err != nil || s.Five == nil || s.Five.Percent != 25 || s.Five.ResetAt != nil || s.Seven != nil {
		t.Fatal("unambiguous legacy fallback missing", s, err)
	}
}

func TestCodexNoAccountQuota(t *testing.T) {
	for _, raw := range []string{
		`{}`,
		`{"rateLimits":{"planType":"pro","credits":{}},"rateLimitResetCredits":{}}`,
		`{"rateLimits":{"primary":{"windowDurationMins":300},"credits":{"balance":"NaN"}},"rateLimitResetCredits":{"availableCount":-2}}`,
		`{"rateLimits":{"limitId":"spark","primary":{"usedPercent":6,"windowDurationMins":300}}}`,
		`{"rateLimitsByLimitId":{"codex":{"limitId":"spark","credits":{"balance":1}}}}`,
		`{"rateLimitsByLimitId":{"spark":{"credits":{"balance":1}}},"rateLimits":{"primary":{"usedPercent":6,"windowDurationMins":300}}}`,
	} {
		if s, err := parseCodex([]byte(raw), time.Now()); err != errMissingWindows || s != (Limits{}) {
			t.Fatalf("expected no account sample for %s, got %+v, %v", raw, s, err)
		}
	}
}

func TestCodexMalformedQuota(t *testing.T) {
	for _, raw := range []string{
		`{"rateLimits":{"primary":{"usedPercent":"private-fixture","windowDurationMins":300}}}`,
		`{"rateLimitsByLimitId":{"codex":{"credits":"private-fixture"}},"rateLimits":{}}`,
		`{"rateLimitResetCredits":{"availableCount":"private-fixture"}}`,
	} {
		if s, err := parseCodex([]byte(raw), time.Now()); err != errInvalidLimits || s != (Limits{}) {
			t.Fatal("malformed response should return a generic parse failure without a sample")
		}
	}
}
