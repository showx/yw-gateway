package main

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestResetRequiresCurrentSample(t *testing.T) {
	now := time.Now().UTC()
	count, zero := 2, 0
	req := resetConfirmation{UpdatedAt: now, Resets: count}
	current := WindowState{Limits: Limits{UpdatedAt: &now, Resets: &count}}
	if !req.matches(current, now.Add(14*time.Minute)) {
		t.Fatal("current balance rejected")
	}
	if req.matches(current, now.Add(16*time.Minute)) || req.matches(current, now.Add(-time.Minute)) {
		t.Fatal("stale or future sample accepted")
	}
	later := now.Add(time.Second)
	for _, change := range []func(*WindowState){
		func(s *WindowState) { s.UpdatedAt = nil },
		func(s *WindowState) { s.UpdatedAt = &later },
		func(s *WindowState) { s.Resets = nil },
		func(s *WindowState) { s.Resets = &zero },
		func(s *WindowState) { s.PreviousResets = true },
		func(s *WindowState) { s.Error = "stale" },
		func(s *WindowState) { s.NeedsReauth = true },
	} {
		s := current
		change(&s)
		if req.matches(s, later) {
			t.Fatal("accepted a different or unavailable balance")
		}
	}
}

func TestResetChecksProfileIdentity(t *testing.T) {
	for _, raw := range []string{signedInFixture, `{"account":{"type":"chatgpt","email":null}}`} {
		p := &profileFixture{t: t, account: raw}
		if err := checkProfileAccount(p, "other@example.invalid"); !errors.Is(err, errProfileMismatch) || p.calls != 1 {
			t.Fatal("unverified account accepted")
		}
	}
}

type resetRPCFunc func(string, any, any) error

func (f resetRPCFunc) Call(method string, args, response any) error {
	return f(method, args, response)
}

func TestResetConsumeProtocol(t *testing.T) {
	keys := map[string]bool{}
	uuid := regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$`)
	for _, tc := range []struct {
		reply, audit string
		success      bool
	}{
		{"reset", "reset_used", true},
		{"alreadyRedeemed", "reset_duplicate", true},
		{"nothingToReset", "reset_ineligible", false},
		{"noCredit", "reset_empty", false},
		{"unexpected-private-field", "reset_unknown", false},
		{"", "reset_unknown", false},
	} {
		calls := 0
		p := resetRPCFunc(func(method string, args, response any) error {
			calls++
			params, ok := args.(map[string]string)
			key := params["idempotencyKey"]
			if method != "account/rateLimitResetCredit/consume" || !ok || len(params) != 1 || !uuid.MatchString(key) || keys[key] {
				t.Fatal("invalid method, parameters or idempotency key")
			}
			keys[key] = true
			if tc.reply == "" {
				return errors.New("private upstream error")
			}
			return json.Unmarshal([]byte(`{"outcome":"`+tc.reply+`"}`), response)
		})
		outcome, audit, msg := consumeReset(p)
		if calls != 1 || audit != tc.audit || (msg == "") != tc.success || strings.Contains(outcome+msg, "private") ||
			(tc.success && outcome != tc.reply) {
			t.Fatalf("unexpected result for %q: %q, %q, %q", tc.reply, outcome, audit, msg)
		}
	}
}
