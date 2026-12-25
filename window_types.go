package main

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

type UsageWindow struct {
	Percent float64    `json:"percent"`
	ResetAt *time.Time `json:"reset_at,omitempty"`
}
type Limits struct {
	Five      *UsageWindow `json:"five,omitempty"`
	Seven     *UsageWindow `json:"seven,omitempty"`
	UpdatedAt *time.Time   `json:"updated_at,omitempty"`
	Plan      string       `json:"plan,omitempty"`
	Credits   string       `json:"credits,omitempty"`
	Resets    *int         `json:"resets,omitempty"`
	Invites   *int         `json:"invites,omitempty"`
	InvitesAt *time.Time   `json:"invites_at,omitempty"`
}

// The last good sample and the outcome of the latest refresh are independent.
// Keeping the sample fields flat also supports older window_data snapshots.
type WindowState struct {
	Limits
	// Login checks and quota samples can arrive separately and out of order.
	AuthCheckedAt   *time.Time `json:"auth_checked_at,omitempty"`
	Error           string     `json:"error,omitempty"`
	NeedsReauth     bool       `json:"needs_reauth,omitempty"`
	PreviousCredits bool       `json:"previous_credits,omitempty"`
	PreviousResets  bool       `json:"previous_resets,omitempty"`
}
type WindowView struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	ChannelID uint64 `json:"channel_id,omitempty"`
	AccountID uint64 `json:"account_id,omitempty"`
	BaseURL   string `json:"base_url,omitempty"`
	WindowState
}

// Only the normalized snapshot is retained. Never persist accounts, profile details,
// session credentials, or the body of a provider response in the usage cache.
type WindowMonitor struct {
	ID        uint64
	Name      string `gorm:"size:96"`
	BaseURL   string `gorm:"size:512;uniqueIndex:idx_monitor"`
	AccountID uint64 `gorm:"uniqueIndex:idx_monitor"`
	Secret    string `gorm:"type:text" json:"-"`
	Snapshot  string `gorm:"type:text"`
	LastError string `gorm:"size:256"`
}

func (m WindowMonitor) view() WindowView {
	v := WindowView{ID: fmt.Sprintf("sub-%d", m.ID), Name: m.Name, Kind: "sub2api", AccountID: m.AccountID, BaseURL: m.BaseURL}
	v.Error = m.LastError
	if m.AccountID == 0 {
		v.ID = "local"
		v.Kind = "codex"
		v.Name = "本机 Codex"
	}
	v.Limits = cachedWindowState(m.Snapshot).Limits
	return v
}
func (ch Channel) windowView() WindowView {
	v := WindowView{ID: fmt.Sprintf("ch-%d", ch.ID), Kind: "header", Name: ch.Name, ChannelID: ch.ID}
	v.WindowState = cachedWindowState(ch.WindowData)
	return v
}

// Read each field independently: a damaged window must not erase the other
// window or a sign-in warning. Older snapshots contain only the Limits fields.
func cachedWindowState(snapshot string) WindowState {
	var fields map[string]json.RawMessage
	if snapshot == "" || json.Unmarshal([]byte(snapshot), &fields) != nil {
		return WindowState{}
	}
	return WindowState{
		Limits: Limits{
			Five:      cachedWindow(fields["five"]),
			Seven:     cachedWindow(fields["seven"]),
			UpdatedAt: cachedField[*time.Time](fields["updated_at"]),
			Plan:      cachedField[string](fields["plan"]),
			Credits:   cachedField[string](fields["credits"]),
			Resets:    cachedField[*int](fields["resets"]),
			Invites:   cachedField[*int](fields["invites"]),
			InvitesAt: cachedField[*time.Time](fields["invites_at"]),
		},
		AuthCheckedAt:   cachedField[*time.Time](fields["auth_checked_at"]),
		Error:           cachedField[string](fields["error"]),
		NeedsReauth:     cachedField[bool](fields["needs_reauth"]),
		PreviousCredits: cachedField[bool](fields["previous_credits"]),
		PreviousResets:  cachedField[bool](fields["previous_resets"]),
	}
}

func cachedField[T any](raw json.RawMessage) T {
	var value T
	if len(raw) != 0 && json.Unmarshal(raw, &value) != nil {
		var zero T
		return zero
	}
	return value
}

func cachedWindow(raw json.RawMessage) *UsageWindow {
	// Zero is a real measurement. Missing or null is not a full allowance.
	var w struct {
		Percent *float64   `json:"percent"`
		ResetAt *time.Time `json:"reset_at"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &w) != nil || !validWindowPercent(w.Percent) {
		return nil
	}
	return &UsageWindow{Percent: *w.Percent, ResetAt: w.ResetAt}
}

func validWindowPercent(percent *float64) bool {
	return percent != nil && *percent >= 0 && *percent <= 100
}

func (s *Limits) add(duration int64, percent *float64, reset int64) {
	if !validWindowPercent(percent) {
		return
	}
	w := &UsageWindow{Percent: *percent}
	if reset > 0 && reset < 253402300800 {
		t := time.Unix(reset, 0).UTC()
		w.ResetAt = &t
	}
	switch duration {
	case 18000:
		s.Five = w
	case 604800:
		s.Seven = w
	}
}
func (s *Limits) valid() bool { return s.Five != nil || s.Seven != nil }
func creditText(unlimited bool, balance json.RawMessage) string {
	if unlimited {
		return "不限"
	}
	x := strings.Trim(strings.TrimSpace(string(balance)), "\"")
	if n, e := strconv.ParseFloat(x, 64); e == nil && !math.IsNaN(n) && !math.IsInf(n, 0) && len(x) < 32 {
		return x
	}
	return ""
}
