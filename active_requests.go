package main

import (
	"cmp"
	"slices"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

// Keep only the latest observable phase, never raw upstream events, messages,
// headers or reasoning text. The mutable settlement timeline stays private to
// the forwarding goroutine.
type activeRequests struct {
	mu   sync.Mutex
	byID map[string]*activeRequest
}

type activeRequest struct {
	mu            sync.Mutex
	started, last time.Time
	view          activeRequestView
}

type activeRequestView struct {
	RequestID      string `json:"request_id"`
	Employee       string `json:"employee"`
	Model          string `json:"model"`
	TimeoutClass   string `json:"timeout_class"`
	TimeoutSeconds int    `json:"timeout_seconds"`
	ElapsedMS      int64  `json:"elapsed_ms"`
	QuietMS        int64  `json:"quiet_ms"`
	Phase          string `json:"phase"`
	Warning        string `json:"warning"`
}

func (a *App) trackRequest(t *requestTiming, id, employee, model, class string) func() {
	t.TimeoutClass, t.TimeoutSeconds = class, a.cfg.timeoutSeconds(class)
	t.active = &activeRequest{started: t.started, last: time.Now(), view: activeRequestView{
		RequestID: id, Employee: employee, Model: model, Phase: "waiting",
		TimeoutClass: class, TimeoutSeconds: t.TimeoutSeconds,
	}}
	r := &a.active
	r.mu.Lock()
	if r.byID == nil {
		r.byID = make(map[string]*activeRequest)
	}
	r.byID[id] = t.active
	r.mu.Unlock()
	return func() {
		r.mu.Lock()
		delete(r.byID, id)
		r.mu.Unlock()
	}
}

func (t *requestTiming) activity(phase string) {
	if t != nil && t.active != nil {
		t.active.note(phase, time.Now())
	}
}

func (entry *activeRequest) note(phase string, now time.Time) {
	entry.mu.Lock()
	entry.view.Phase, entry.last = phase, now
	entry.mu.Unlock()
}

func (r *activeRequests) snapshot(now time.Time, policy timeoutPolicy) []activeRequestView {
	r.mu.Lock()
	defer r.mu.Unlock()
	rows := make([]activeRequestView, 0, len(r.byID))
	for _, entry := range r.byID {
		entry.mu.Lock()
		row := entry.view
		row.ElapsedMS = max(0, now.Sub(entry.started).Milliseconds())
		row.QuietMS = max(0, now.Sub(entry.last).Milliseconds())
		entry.mu.Unlock()
		switch {
		case row.QuietMS >= int64(policy.AlertSeconds)*1000:
			row.Warning = "stalled"
		case row.QuietMS >= int64(policy.WarnSeconds)*1000:
			row.Warning = "slow"
		default:
			row.Warning = "none"
		}
		rows = append(rows, row)
	}
	return rows
}

func (a *App) activeRequestsView(c *gin.Context) {
	p := a.cfg.TimeoutPolicy
	rows := a.active.snapshot(time.Now(), p)
	slices.SortFunc(rows, func(x, y activeRequestView) int {
		return cmp.Or(cmp.Compare(y.QuietMS, x.QuietMS), cmp.Compare(x.RequestID, y.RequestID))
	})
	c.Header("Cache-Control", "no-store")
	c.JSON(200, gin.H{"requests": rows, "warn_seconds": p.WarnSeconds, "alert_seconds": p.AlertSeconds})
}
