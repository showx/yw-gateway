package main

import (
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// Two disjoint ranges on idx_review keep the global queue off the full ledger.
const pendingReview = "reviewed_at IS NULL AND (uncertain = 1 OR (uncertain = 0 AND overage > 0)) AND status <> 0"

var reviewLabels = map[string]string{
	"matched":   "账单一致",
	"variance":  "存在差额",
	"no_charge": "上游未计费",
}

// Reconciliation is metadata only. Neither the local ledger nor the
// historical reason for flagging a call changes when a review is closed.
func (a *App) reviewLog(c *gin.Context) {
	id := idParam(c)
	var body struct{ Result string }
	if id == 0 || !bind(c, &body) {
		return
	}
	q := a.db.WithContext(c.Request.Context()).Model(&Call{}).Where("id = ? AND status <> 0 AND (uncertain OR overage > 0)", id)
	update := map[string]any{}
	if body.Result == "reopen" {
		q = q.Where("reviewed_at IS NOT NULL")
		update["reviewed_at"], update["review_result"] = nil, ""
	} else {
		if _, ok := reviewLabels[body.Result]; !ok {
			fail(c, 400, "请选择核对结果")
			return
		}
		q = q.Where("reviewed_at IS NULL")
		update["reviewed_at"], update["review_result"] = a.db.NowFunc(), body.Result
	}
	r := q.Updates(update)
	if !checked(c, r.Error) {
		return
	}
	if r.RowsAffected != 1 {
		fail(c, 409, "核对状态已变更或该记录无需核对，请刷新")
		return
	}
	c.Set("audit.change", body.Result)
	ok(c)
}

type reauthChannel struct {
	ID   uint64 `json:"id"`
	Name string `json:"name"`
}

// These are final request outcomes, not individual retries or breaker states.
// A slow request can start well before this window, even on the previous day.
type channelFailureAlert struct {
	ChannelID     uint64    `json:"channel_id"`
	Name          string    `json:"name"`
	Failures      int64     `json:"failures"`
	Timeouts      int64     `json:"timeouts"`
	FirstCallAt   time.Time `json:"first_call_at"`
	LastFailureAt time.Time `json:"last_failure_at"`
}

func recentChannelFailures(tx *gorm.DB, now time.Time, out *[]channelFailureAlert) error {
	return tx.Model(&Call{}).
		Select(`calls.channel_id, COALESCE(ch.name,'') AS name, COUNT(*) AS failures,
			SUM(calls.status=504) AS timeouts, MIN(calls.created_at) AS first_call_at,
			MAX(calls.settled_at) AS last_failure_at`).
		Joins("LEFT JOIN channels ch ON ch.id=calls.channel_id").
		Where("calls.settled_at > ? AND calls.settled_at <= ?", now.Add(-15*time.Minute), now).
		Where("calls.channel_id > 0 AND calls.status BETWEEN 500 AND 599").
		Group("calls.channel_id, ch.name").Having("COUNT(*) >= 3").
		Order("last_failure_at DESC, calls.channel_id").Scan(out).Error
}

type attentionCounts struct {
	SlowRequests    int                   `json:"slow_requests"`
	StalledRequests int                   `json:"stalled_requests"`
	WarnSeconds     int                   `json:"warn_seconds"`
	AlertSeconds    int                   `json:"alert_seconds"`
	ChannelFailures []channelFailureAlert `json:"channel_failures"`
	ReauthChannels  []reauthChannel       `json:"reauth_channels"`
	UsageAlerts     []usageAlert          `json:"usage_alerts"`
	Reauth          int64                 `json:"reauth"`
	Pending         int64                 `json:"pending"`
	Expiring        int64                 `json:"expiring"`
	Warning         int64                 `json:"warning"`
}

func (a *App) attention(c *gin.Context) {
	now := a.db.NowFunc().In(a.loc)
	counts := attentionCounts{ReauthChannels: []reauthChannel{}}
	err := a.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		if err := recentChannelFailures(tx, now, &counts.ChannelFailures); err != nil {
			return err
		}
		if err := tx.Model(&Call{}).Where(pendingReview).Count(&counts.Pending).Error; err != nil {
			return err
		}
		if err := tx.Model(&EmployeeKey{}).Where("enabled AND replaced_by IS NULL AND expires_at > ? AND expires_at <= ? AND employee_id IN (?)", now, now.Add(7*24*time.Hour), tx.Model(&Employee{}).Select("id").Where("enabled")).Count(&counts.Expiring).Error; err != nil {
			return err
		}
		const limited = "enabled AND (daily>0 OR weekly>0 OR monthly>0 OR lifetime>0)"
		var oauthChannels []Channel
		if err := tx.Select("id", "name", "chat_profile", "window_data").Where("auth_type = ? AND (owner_employee_id IS NULL OR chat_profile <> '')", "chatgpt").Order("id").Find(&oauthChannels).Error; err != nil {
			return err
		}
		for _, ch := range oauthChannels {
			if ch.ChatProfile == "" || ch.windowView().NeedsReauth {
				counts.Reauth++
				counts.ReauthChannels = append(counts.ReauthChannels, reauthChannel{ID: ch.ID, Name: ch.Name})
			}
		}
		if err := tx.Where("window_end > ?", now.Add(-alertTTL)).
			Order("window_end DESC, employee_id").Find(&counts.UsageAlerts).Error; err != nil {
			return err
		}
		var employees []Employee
		if err := tx.Select("id", "daily", "weekly", "monthly", "lifetime").Where(limited).Find(&employees).Error; err != nil {
			return err
		}
		if len(employees) == 0 {
			return nil
		}
		byID := make(map[uint64]Employee, len(employees))
		day, week, month := periods(now)
		start := day
		lifetime := false
		for _, e := range employees {
			byID[e.ID] = e
			if e.Lifetime > 0 {
				lifetime = true
			}
			if e.Weekly > 0 && week.Before(start) {
				start = week
			}
			if e.Monthly > 0 && month.Before(start) {
				start = month
			}
		}
		var spent []totals
		q := spending(tx, now, false).Where("employee_id IN (?)", tx.Model(&Employee{}).Select("id").Where(limited))
		if !lifetime {
			q = q.Where("created_at >= ?", start)
		}
		if err := q.Scan(&spent).Error; err != nil {
			return err
		}
		for _, t := range spent {
			for _, b := range budgetsFor(byID[t.EmployeeID], t) {
				if b.cap > 0 && b.used >= b.cap-b.cap/5 {
					counts.Warning++
					break
				}
			}
		}
		return nil
	}, readSnapshot)
	if checked(c, err) {
		p := a.cfg.TimeoutPolicy
		counts.WarnSeconds, counts.AlertSeconds = p.WarnSeconds, p.AlertSeconds
		for _, row := range a.active.snapshot(time.Now(), p) {
			switch row.Warning {
			case "slow":
				counts.SlowRequests++
			case "stalled":
				counts.StalledRequests++
			}
		}
		c.JSON(200, counts)
	}
}
