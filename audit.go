package main

import (
	"context"
	"log"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// AuditEvent deliberately has no free-form fields or foreign keys. History
// survives deletions without copying names, credentials or request data.
type AuditEvent struct {
	ID         uint64    `json:"id"`
	CreatedAt  time.Time `json:"created_at" gorm:"index"`
	Resource   string    `json:"resource" gorm:"size:24;index:idx_audit_target"`
	Action     string    `json:"action" gorm:"size:24"`
	Change     string    `json:"change,omitempty" gorm:"size:20"`
	TargetID   uint64    `json:"target_id" gorm:"index:idx_audit_target"`
	RelatedID  uint64    `json:"related_id" gorm:"index"`
	Status     int       `json:"status"`
	DurationMS int64     `json:"duration_ms"`
}

// Match only registered route templates, never the actual URL. OAuth session
// identifiers, polling, login and ordinary list requests are excluded.
var auditRoutes = map[string]struct{ resource, action string }{
	"POST /authorize/api/device/confirm":         {"channel", "device_login"},
	"POST /authorize/api/confirm":                {"employee", "self_bind"},
	"POST /authorize/api/unbind":                 {"employee", "self_unbind"},
	"POST /admin/api/teams":                      {"team", "create"},
	"PUT /admin/api/teams/:id":                   {"team", "update"},
	"DELETE /admin/api/teams/:id":                {"team", "delete"},
	"POST /admin/api/leaders":                    {"leader", "create"},
	"PUT /admin/api/leaders/:id":                 {"leader", "update"},
	"POST /admin/api/leaders/:id/reset-password": {"leader", "reset"},
	"POST /team/api/password":                    {"leader", "password"},
	"POST /admin/api/password":                   {"admin", "password"},
	"PUT /admin/api/settings/session":            {"settings", "session_lifetime"},
	"PUT /admin/api/settings/responses":          {"settings", "body_limit"},
	"PUT /admin/api/settings/chatgpt-output":     {"settings", "output_limit"},
	"PUT /admin/api/settings/traffic":            {"settings", "traffic_policy"},
	"PUT /admin/api/settings/channel-quota":      {"settings", "channel_quota"},
	"POST /admin/api/employees":                  {"employee", "create"},
	"POST /admin/api/employees/import":           {"team", "import_employees"},
	"POST /admin/api/employees/batch":            {"employee", "batch_update"},
	"PUT /admin/api/employees/:id":               {"employee", "update"},
	"PUT /admin/api/employees/:id/quotas":        {"employee", "update"},
	"POST /admin/api/employees/:id/keys":         {"key", "issue"},
	"PUT /admin/api/keys/:id":                    {"key", "update"},
	"DELETE /admin/api/keys/:id":                 {"key", "revoke"},
	"POST /admin/api/keys/:id/rotate":            {"key", "rotate"},
	"POST /admin/api/channels":                   {"channel", "create"},
	"PUT /admin/api/channels/:id":                {"channel", "update"},
	"DELETE /admin/api/channels/:id":             {"channel", "delete"},
	"PUT /admin/api/channels/:id/enabled":        {"channel", "toggle"},
	"POST /admin/api/channels/:id/models/import": {"channel", "import"},
	"POST /admin/api/channels/:id/use-reset":     {"channel", "use_reset"},
	"POST /admin/api/models":                     {"model", "create"},
	"PUT /admin/api/models/:id":                  {"model", "update"},
	"DELETE /admin/api/models/:id":               {"model", "delete"},
	"POST /admin/api/windows":                    {"monitor", "bind"},
	"DELETE /admin/api/windows/:id":              {"monitor", "unbind"},
	"POST /admin/api/logs/:id/review":            {"log", "review"},
	"GET /admin/api/logs/export":                 {"log", "export"},
	"PUT /admin/api/transcripts/settings":        {"transcript", "configure"},
	"GET /admin/api/logs/:id/transcript":         {"transcript", "view"},
}

func auditTarget(c *gin.Context, id uint64) {
	c.Set("audit.target", id)
}

func auditRelated(c *gin.Context, id uint64) {
	c.Set("audit.related", id)
}

// Match idParam without sending a response for malformed requests.
func auditID(value string) uint64 {
	id, err := strconv.ParseUint(value, 10, 64)
	if err != nil {
		return 0
	}
	return id
}

func recordAudit(c *gin.Context, write func(AuditEvent)) {
	rule, ok := auditRoutes[c.Request.Method+" "+c.FullPath()]
	if !ok {
		c.Next()
		return
	}
	e := AuditEvent{Resource: rule.resource, Action: rule.action, Status: 500}
	switch rule.action {
	case "issue", "rotate":
		// The path refers to the employee or old Key, respectively.
		e.RelatedID = auditID(c.Param("id"))
	case "unbind":
		e.TargetID = windowID(c.Param("id"), "sub-")
	default:
		e.TargetID = auditID(c.Param("id"))
	}

	start := time.Now()
	// Preserve 500 on panic and let the outer recovery middleware handle it.
	defer func() {
		// A missing or guessed device attempt must not generate database writes.
		if e.Action == "device_login" && e.TargetID == 0 {
			return
		}
		e.DurationMS = time.Since(start).Milliseconds()
		write(e)
	}()
	c.Next()
	e.Status = c.Writer.Status()
	// A failed request can also mean the upstream result is still unknown.
	if e.Action == "use_reset" {
		switch v := c.GetString("audit.change"); v {
		case "reset_used", "reset_duplicate", "reset_unknown", "reset_empty", "reset_ineligible":
			e.Change = v
		}
	}
	if e.Status >= 200 && e.Status < 300 {
		// Only enumerated outcomes may survive in the audit log.
		switch v := c.GetString("audit.change"); v {
		case "matched", "variance", "no_charge", "reopen", "enable", "disable", "quotas", "rpm", "types", "expiry", "enable_expiry", "disable_expiry", "immediate", "handover24", "handover72", "role_leader", "role_admin":
			e.Change = v
		}
		if e.TargetID == 0 {
			e.TargetID = c.GetUint64("audit.target")
		}
		if e.RelatedID == 0 {
			e.RelatedID = c.GetUint64("audit.related")
		}
	}
}

var missedAudits atomic.Uint64

type importAuditIDs struct{ employee, key uint64 }

func auditEvents(c *gin.Context, e AuditEvent) []AuditEvent {
	if e.Status != 200 {
		return []AuditEvent{e}
	}
	switch e.Action {
	case "batch_update":
		// Only committed changes get employee IDs. A no-op gets one request
		// record, just like a rejected batch.
		value, _ := c.Get("audit.batch")
		ids, _ := value.([]uint64)
		if len(ids) > 0 {
			events := make([]AuditEvent, len(ids))
			for i, id := range ids {
				events[i] = e
				events[i].TargetID = id
			}
			return events
		}
	case "import_employees":
		// Keep every employee and initial key discoverable in the same history
		// as single creates. Only numeric IDs leave the import handler.
		events := []AuditEvent{e}
		value, _ := c.Get("audit.imported")
		ids, _ := value.([]importAuditIDs)
		for _, id := range ids {
			events = append(events, AuditEvent{Resource: "employee", Action: "create",
				TargetID: id.employee, RelatedID: id.key, Status: e.Status, DurationMS: e.DurationMS})
		}
		return events
	}
	return []AuditEvent{e}
}

func (a *App) auditTrail(c *gin.Context) {
	recordAudit(c, func(e AuditEvent) {
		// The underlying action may have committed even after disconnection.
		// Do not change the action's result if the separate audit write fails.
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		events := auditEvents(c, e)
		if err := a.db.WithContext(ctx).Create(&events).Error; err != nil {
			missedAudits.Add(uint64(len(events)))
			log.Print("管理操作审计写入失败")
		}
	})
}

func (a *App) auditLog(c *gin.Context) {
	page, size := pageBounds(c, 30, 100)
	q := a.db.WithContext(c.Request.Context()).Model(&AuditEvent{})
	var from time.Time
	for _, k := range []string{"from", "to"} {
		s := c.Query(k)
		if s == "" {
			continue
		}
		day, err := time.ParseInLocation(time.DateOnly, s, a.loc)
		if err != nil || day.Year() < 1000 || day.Year() > 9998 || day.Before(from) {
			fail(c, 400, "请检查日期格式和起止顺序")
			return
		}
		if k == "from" {
			from = day
			q = q.Where("created_at >= ?", day)
		} else {
			q = q.Where("created_at < ?", day.AddDate(0, 0, 1))
		}
	}
	resource, action := c.Query("resource"), c.Query("action")
	// An employee creation includes its initial Key. Subsequent Key issues
	// also belong to that employee's history.
	valid := (resource == "key" && action == "create") || (resource == "employee" && action == "issue")
	for _, r := range auditRoutes {
		if (resource == "" || r.resource == resource) && (action == "" || r.action == action) {
			valid = true
			break
		}
	}
	if !valid {
		fail(c, 400, "操作对象与动作不匹配")
		return
	}
	if action != "" {
		q = q.Where("action = ?", action)
	}
	if s := c.Query("target_id"); s != "" {
		id := auditID(s)
		if id == 0 {
			fail(c, 400, "对象编号无效")
			return
		}
		// A key can also appear as the initial key of a newly created
		// employee, or the old key in a rotation. Keep namespaces separate.
		switch resource {
		case "key":
			q = q.Where("(resource = 'key' AND target_id = ?) OR (related_id = ? AND (action = 'rotate' OR (resource = 'employee' AND action = 'create')))", id, id)
		case "employee":
			q = q.Where("(resource = 'employee' AND target_id = ?) OR (action = 'issue' AND related_id = ?)", id, id)
		case "":
			q = q.Where("target_id = ? OR related_id = ?", id, id)
		default:
			q = q.Where("resource = ? AND target_id = ?", resource, id)
		}
	} else {
		switch resource {
		case "key":
			q = q.Where("resource = 'key' OR (resource = 'employee' AND action = 'create' AND related_id > 0)")
		case "employee":
			q = q.Where("resource = 'employee' OR (action = 'issue' AND related_id > 0)")
		case "":
		default:
			q = q.Where("resource = ?", resource)
		}
	}
	result := c.Query("result")
	if result != "" && result != "success" && result != "failed" {
		fail(c, 400, "操作结果无效")
		return
	}

	var counts struct{ Total, Success int64 }
	var total int64
	items := []AuditEvent{}
	err := q.Transaction(func(tx *gorm.DB) error {
		const totals = "COUNT(*) AS total, COUNT(CASE WHEN status BETWEEN 200 AND 299 THEN 1 END) AS success"
		if err := tx.Session(&gorm.Session{}).Select(totals).Scan(&counts).Error; err != nil {
			return err
		}
		// Result tabs show the full breakdown for the same filters.
		total = counts.Total
		switch result {
		case "success":
			tx = tx.Where("status BETWEEN 200 AND 299")
			total = counts.Success
		case "failed":
			tx = tx.Where("status NOT BETWEEN 200 AND 299")
			total = counts.Total - counts.Success
		}
		return tx.Order("created_at DESC, id DESC").Offset((page - 1) * size).Limit(size).Find(&items).Error
	}, readSnapshot)
	if checked(c, err) {
		c.JSON(200, gin.H{"total": total, "success": counts.Success, "failed": counts.Total - counts.Success, "items": items, "missed": missedAudits.Load()})
	}
}
