package main

import (
	"encoding/json"
	"time"
)

// Only the relay goroutine updates the timeline. Transport callbacks collect
// their own snapshots. Neither request content nor addresses are retained.
type requestTiming struct {
	started, lastStage, lastOutput time.Time
	active                         *activeRequest

	TimeoutClass   string `json:"timeout_class,omitempty"`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty"`

	TotalMS           int64  `json:"total_ms"`
	AuthMS            int64  `json:"auth_ms"`
	BodyMS            int64  `json:"body_ms"`
	RouteMS           int64  `json:"route_ms"`
	ReserveMS         int64  `json:"reserve_ms"`
	ForwardMS         int64  `json:"forward_ms"`
	FirstOutputMS     *int64 `json:"first_output_ms,omitempty"`
	OutputMS          *int64 `json:"output_ms,omitempty"`
	MaxGapMS          *int64 `json:"max_gap_ms,omitempty"`
	AfterLastOutputMS *int64 `json:"after_last_output_ms,omitempty"`
	EndReason         string `json:"end_reason,omitempty"`
	ResponseStatus    int    `json:"response_status,omitempty"`
	CodexOpenMS       *int64 `json:"codex_open_ms,omitempty"`
	CodexStartMS      *int64 `json:"codex_start_ms,omitempty"`

	AttemptCount int                 `json:"attempt_count,omitempty"`
	Attempts     []httpAttemptTiming `json:"attempts,omitempty"`
	Probe        *networkSample      `json:"probe,omitempty"`
}

func newRequestTiming() *requestTiming {
	now := time.Now()
	return &requestTiming{started: now, lastStage: now}
}

// Use the same monotonic boundaries for the total and the stage durations.
func (t *requestTiming) checkpoint(now time.Time) int64 {
	previous := t.lastStage
	t.lastStage = now
	return now.Sub(t.started).Milliseconds() - previous.Sub(t.started).Milliseconds()
}

func (t *requestTiming) output(now time.Time) {
	t.outputPhase(now, "output")
}

func (t *requestTiming) outputPhase(now time.Time, phase string) {
	if t == nil {
		return
	}
	if t.active != nil {
		t.active.note(phase, now)
	}
	if t.lastOutput.IsZero() {
		ms := now.Sub(t.started).Milliseconds()
		t.FirstOutputMS = &ms
	} else {
		gap := now.Sub(t.lastOutput).Milliseconds()
		if t.MaxGapMS == nil || gap > *t.MaxGapMS {
			t.MaxGapMS = &gap
		}
	}
	t.lastOutput = now
}

func (t *requestTiming) complete(now time.Time) {
	t.ForwardMS = t.checkpoint(now)
	t.TotalMS = now.Sub(t.started).Milliseconds()
	if t.FirstOutputMS != nil {
		ms := t.TotalMS - *t.FirstOutputMS
		t.OutputMS = &ms
		gap := now.Sub(t.lastOutput).Milliseconds()
		t.AfterLastOutputMS = &gap
	}
}

func (t *requestTiming) attempt(v httpAttemptTiming) {
	if t == nil {
		return
	}
	// Bound the per-call storage even with a long chain of fallback channels.
	const maxAttempts = 8
	t.AttemptCount++
	if len(t.Attempts) == maxAttempts {
		copy(t.Attempts, t.Attempts[1:])
		t.Attempts = t.Attempts[:maxAttempts-1]
	}
	t.Attempts = append(t.Attempts, v)
}

func (t *requestTiming) encode() string {
	b, err := json.Marshal(t)
	if err != nil {
		return ""
	}
	return string(b)
}

func readTiming(raw string) *requestTiming {
	var t *requestTiming
	if raw == "" || json.Unmarshal([]byte(raw), &t) != nil {
		return nil
	}
	return t
}
