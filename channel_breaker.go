package main

import (
	"crypto/sha256"
	"fmt"
	"sync"
	"time"
)

// Failure streaks are in memory and are scoped to the exact channel configuration.
// Transport failures apply to the channel. Once connected, only the failing
// upstream model is affected. No generated health requests or background probes.
const (
	breakerThreshold   = 3
	breakerCooldown    = 30 * time.Second
	breakerMaxCooldown = 5 * time.Minute
	breakerIdle        = 30 * time.Minute
)

type ChannelBreakerView struct {
	State    string     `json:"state"`
	Failures int        `json:"failures"`
	Reason   string     `json:"reason"`
	Model    string     `json:"model,omitempty"`
	RetryAt  *time.Time `json:"retry_at,omitempty"`
	Probing  bool       `json:"probing"`
}

type breakerKey struct {
	channel uint64
	config  [32]byte
	model   string
}

func breakerConfig(id uint64, protocol, url, tag string) breakerKey {
	return breakerKey{channel: id, config: sha256.Sum256([]byte(protocol + "\x00" + url + "\x00" + tag))}
}

type channelBreakers struct {
	mu      sync.Mutex
	entries map[breakerKey]*breakerEntry
	sweep   time.Time
	now     func() time.Time
}

func (b *channelBreakers) clock() time.Time {
	if b.now != nil {
		return b.now()
	}
	return time.Now()
}

type breakerEntry struct {
	last     time.Time
	failures int
	reason   string
	retry    time.Time
	probing  bool
}

type breakerTrial struct {
	b       *channelBreakers
	keys    [2]breakerKey
	entries [2]*breakerEntry
}

// Check both scopes before claiming either probe. Wait is in whole seconds.
func (b *channelBreakers) acquire(r Route) (*breakerTrial, int) {
	if b == nil || r.ChannelID == 0 || r.ChatProfile != "" {
		return nil, 0
	}
	channel := breakerConfig(r.ChannelID, r.Protocol, r.BaseURL, r.ConfigTag)
	model := channel
	model.model = r.UpstreamModel
	if model.model == "" {
		model.model = r.Name
	}
	t := &breakerTrial{b: b, keys: [2]breakerKey{channel, model}}
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.clock()
	if b.entries == nil {
		b.entries = make(map[breakerKey]*breakerEntry)
	}
	if !now.Before(b.sweep) {
		for k, e := range b.entries {
			if !e.probing && now.Sub(e.last) >= breakerIdle {
				delete(b.entries, k)
			}
		}
		b.sweep = now.Add(time.Minute)
	}
	wait := 0
	for i, k := range t.keys {
		if i == 1 && k.model == "" {
			continue
		}
		e := b.entries[k]
		if e == nil {
			e = &breakerEntry{last: now}
			b.entries[k] = e
		}
		t.entries[i] = e
		if e.probing {
			wait = max(wait, 1)
		}
		if now.Before(e.retry) {
			wait = max(wait, int((e.retry.Sub(now)+time.Second-1)/time.Second))
		}
	}
	if wait > 0 {
		return nil, wait
	}
	for _, e := range t.entries {
		if e != nil {
			e.last = now
			e.probing = !e.retry.IsZero()
		}
	}
	return t, 0
}

// finish is called once per attempt. A deferred finish(499) also releases
// probe slots on cancellation or panic, without counting client failures.
func (t *breakerTrial) finish(status int, connected bool) {
	if t == nil || t.b == nil {
		return
	}
	b := t.b
	t.b = nil
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.clock()
	for i, e := range t.entries {
		if e == nil || b.entries[t.keys[i]] != e {
			continue
		}
		e.probing = false
		if status == 499 || (i == 1 && !connected) {
			continue
		}
		reason := ""
		switch {
		case i == 0 && !connected:
			reason = "上游连接失败"
		case i == 1 && status >= 500:
			reason = fmt.Sprintf("模型请求异常（%d）", status)
		default:
			// A response (including 4xx) breaks the server failure streak.
			*e = breakerEntry{last: now}
			continue
		}
		e.last = now
		e.reason = reason
		e.failures++
		if e.failures >= breakerThreshold {
			delay := min(breakerMaxCooldown, breakerCooldown<<min(e.failures-breakerThreshold, 4))
			// Replace the entry so older in-flight requests cannot close or
			// extend a circuit opened by a more recent failure.
			next := *e
			next.retry = now.Add(delay)
			b.entries[t.keys[i]] = &next
		}
	}
}

// Show the highest-priority active incident. Do not serialize credentials,
// upstream messages, configuration fingerprints, or internal connection errors.
func (b *channelBreakers) view(c Channel) *ChannelBreakerView {
	if c.AuthType == "chatgpt" || c.ChatProfile != "" || !c.Enabled {
		return nil
	}
	key := breakerConfig(c.ID, c.Protocol, c.BaseURL, c.Secret)
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.clock()
	var best *ChannelBreakerView
	bestScore := 0
	for k, e := range b.entries {
		if k.channel != key.channel || k.config != key.config || e.failures == 0 || (!e.probing && now.Sub(e.last) >= breakerIdle) {
			continue
		}
		v := ChannelBreakerView{State: "degraded", Failures: e.failures, Model: k.model, Reason: e.reason, Probing: e.probing}
		score := 1
		if !e.retry.IsZero() {
			retry := e.retry
			v.RetryAt = &retry
			v.State = "half_open"
			score = 2
			if now.Before(retry) {
				v.State = "open"
				score = 3
			}
		}
		if score > bestScore || (score == bestScore && k.model < best.Model) {
			best = &v
			bestScore = score
		}
	}
	return best
}
