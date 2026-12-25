package main

import (
	"net/url"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// Older rows may have a NULL, empty or pre-diagnostics timing snapshot.
const callEndReasonSQL = "COALESCE(CASE WHEN JSON_VALID(timing_data) THEN JSON_UNQUOTE(JSON_EXTRACT(timing_data,'$.end_reason')) END,'')"
const incompleteCallSQL = "status BETWEEN 200 AND 299 AND " + callEndReasonSQL + " = 'incomplete'"

// Use the same half-open interval and predicates for summaries, logs and CSV.
func (a *App) filteredCalls(c *gin.Context) *gorm.DB {
	// Gin's Query silently drops malformed pairs and takes only the first
	// value. A lost employee or date filter could export the entire log.
	params, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil {
		fail(c, 400, "筛选参数格式无效，请重新查询")
		return nil
	}
	for name, values := range params {
		if len(values) != 1 || !utf8.ValidString(name) || !utf8.ValidString(values[0]) {
			fail(c, 400, "筛选参数重复或编码无效，请重新查询")
			return nil
		}
	}
	q := a.db.WithContext(c.Request.Context()).Model(&Call{})
	var from time.Time
	for _, field := range []string{"from", "to"} {
		if s := c.Query(field); s != "" {
			t, err := time.ParseInLocation(time.DateOnly, s, a.loc)
			if err != nil || t.Year() < 1000 || t.Year() > 9998 {
				fail(c, 400, "日期格式无效")
				return nil
			}
			if field == "from" {
				from = t
				q = q.Where("created_at >= ?", t)
			} else {
				if t.Before(from) {
					fail(c, 400, "开始日期不能晚于结束日期")
					return nil
				}
				q = q.Where("created_at < ?", t.AddDate(0, 0, 1))
			}
		}
	}
	return applyCallFilters(c, q)
}

func applyCallFilters(c *gin.Context, q *gorm.DB) *gorm.DB {
	// Do not silently broaden a filtered export from an outdated client.
	if c.Query("department") != "" || c.Query("department_empty") == "1" {
		fail(c, 400, "筛选条件已更新，请按当前分组重新查询")
		return nil
	}
	// Admin team reports follow today's roster, including a member's past calls.
	if s := c.Query("team_id"); s != "" {
		id, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			fail(c, 400, "分组编号无效")
			return nil
		}
		if id == 0 {
			q = q.Where("NOT EXISTS (SELECT 1 FROM employees e WHERE e.id=calls.employee_id AND e.team_id<>0)")
		} else {
			q = q.Where("employee_id IN (SELECT id FROM employees WHERE team_id=?)", id)
		}
	}
	for _, f := range []struct {
		name, predicate string
		min, max        int64
	}{
		{"weekday", "WEEKDAY(created_at) = ?", 0, 6},
		{"hour", "HOUR(created_at) = ?", 0, 23},
		{"code", "status = ?", 100, 599},
		{"min_ms", "status <> 0 AND duration_ms >= ?", 0, 9007199254740991},
	} {
		if s := c.Query(f.name); s != "" {
			n, err := strconv.ParseInt(s, 10, 64)
			if err != nil || n < f.min || n > f.max {
				fail(c, 400, "时段、状态码或耗时筛选无效")
				return nil
			}
			q = q.Where(f.predicate, n)
		}
	}
	for _, col := range []string{"employee_id", "key_id", "channel_id"} {
		if s := c.Query(col); s != "" {
			id, err := strconv.ParseUint(s, 10, 64)
			if err != nil || id == 0 && col != "channel_id" {
				fail(c, 400, "筛选编号无效")
				return nil
			}
			q = q.Where(col+" = ?", id)
		}
	}
	for _, col := range []string{"channel", "model", "request_id"} {
		s := c.Query(col)
		if col == "channel" && c.Query("channel_empty") == "1" {
			q = q.Where(col + " = ''")
		} else if s != "" {
			if len(s) > 600 {
				fail(c, 400, "筛选内容过长")
				return nil
			}
			q = q.Where(col+" COLLATE utf8mb4_bin = ?", s)
		}
	}
	switch c.Query("review") {
	case "":
	case "all":
		q = q.Where("(uncertain OR overage > 0)")
	case "pending":
		q = q.Where(pendingReview)
	case "done":
		q = q.Where("reviewed_at IS NOT NULL")
	case "overage":
		q = q.Where("overage > 0")
	case "uncertain":
		q = q.Where("uncertain")
	default:
		fail(c, 400, "核对类型无效")
		return nil
	}
	switch status := c.Query("status"); status {
	case "":
	case "success":
		q = q.Where("status BETWEEN 200 AND 299")
	case "error":
		q = q.Where("status <> 0 AND status NOT BETWEEN 200 AND 299")
	case "pending":
		q = q.Where("status = 0")
	case "limited":
		q = q.Where("status = 429")
	case "server_error":
		q = q.Where("status BETWEEN 500 AND 599")
	case "incomplete":
		q = q.Where(incompleteCallSQL)
	case "recorded_499", "legacy_499", "client_before_output", "client_after_output", "client_write_failed":
		// Never infer completion or cancellation from duration or token counters.
		q = q.Where("status = 499")
		switch status {
		case "legacy_499":
			q = q.Where(callEndReasonSQL + " = ''")
		case "recorded_499":
			q = q.Where(callEndReasonSQL + " <> ''")
		default:
			q = q.Where(callEndReasonSQL+" = ?", status)
		}
	default:
		fail(c, 400, "调用状态无效")
		return nil
	}
	switch v := c.Query("estimated"); v {
	case "":
	case "true", "false":
		q = q.Where("estimated = ? AND status <> 0", v == "true")
	default:
		fail(c, 400, "计量类型无效")
		return nil
	}
	switch v := c.Query("auth_type"); v {
	case "":
	case "unknown":
		q = q.Where("auth_type = ''")
	case "chatgpt", "api_key":
		q = q.Where("auth_type = ?", v)
	default:
		fail(c, 400, "认证方式无效")
		return nil
	}
	return q.Session(&gorm.Session{})
}

type reportOption struct {
	ID         uint64 `json:"id"`
	Name       string `json:"name"`
	EmployeeID uint64 `json:"employee_id,omitempty"`
}

// Do not require a key or channel to still exist to filter its past usage.
// Send labels and IDs only, never the credential or even its prefix.
func (a *App) reportOptions(c *gin.Context) {
	db := a.db.WithContext(c.Request.Context())
	employees, keys, channels := []reportOption{}, []reportOption{}, []reportOption{}
	teams := []reportOption{}
	models, oldChannels := []string{}, []string{}
	queries := []struct {
		dst any
		sql string
	}{
		{&employees, "SELECT id,name FROM employees ORDER BY name,id"},
		{&teams, "SELECT id,name FROM teams ORDER BY name,id"},
		{&keys, `SELECT id,name,employee_id FROM employee_keys UNION ALL
   SELECT h.key_id,CONCAT(h.key_name,'（已吊销）'),h.employee_id FROM calls h
   JOIN (SELECT MAX(id) latest FROM calls GROUP BY key_id) b ON h.id=b.latest
   LEFT JOIN employee_keys k ON k.id=h.key_id WHERE k.id IS NULL AND h.key_id>0 ORDER BY employee_id,id`},
		{&channels, `SELECT id,name FROM channels UNION ALL
   SELECT h.channel_id,CONCAT(h.channel,'（已删除）') FROM calls h
   JOIN (SELECT MAX(id) latest FROM calls WHERE channel_id>0 GROUP BY channel_id) b ON h.id=b.latest
   LEFT JOIN channels ch ON ch.id=h.channel_id WHERE ch.id IS NULL ORDER BY name,id`},
		{&models, `SELECT DISTINCT model COLLATE utf8mb4_bin AS m FROM calls WHERE model<>'' UNION SELECT name COLLATE utf8mb4_bin AS m FROM models ORDER BY m`},
		{&oldChannels, `SELECT DISTINCT channel COLLATE utf8mb4_bin AS n FROM calls WHERE channel_id=0 AND channel<>'' ORDER BY n`},
	}
	for _, item := range queries {
		if !checked(c, db.Raw(item.sql).Scan(item.dst).Error) {
			return
		}
	}
	c.JSON(200, gin.H{"employees": employees, "teams": teams, "keys": keys, "channels": channels, "models": models, "legacy_channels": oldChannels})
}
