package main

import (
	"database/sql"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type logView struct {
	Call
	TeamID              uint64         `json:"team_id"`
	TeamName            string         `json:"team_name"`
	Timing              *requestTiming `gorm:"-" json:"timing,omitempty"`
	OutputTPS           *float64       `gorm:"column:output_tps" json:"output_tps"`
	CacheHitRate        *float64       `gorm:"column:cache_hit_rate" json:"cache_hit_rate"`
	CachedInputTokens   *int64         `gorm:"column:cached_input_tokens" json:"cached_input_tokens"`
	UncachedInputTokens *int64         `gorm:"column:uncached_input_tokens" json:"uncached_input_tokens"`
	Cost                float64        `gorm:"-" json:"cost"`
	HeldCost            float64        `gorm:"-" json:"held_cost"`
	OverageCost         float64        `gorm:"-" json:"overage_cost"`
	PricedCost          float64        `gorm:"-" json:"priced_cost"`
}

var readSnapshot = &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}

// Apply the order to rows only, never to the aggregate in the same snapshot.
func (a *App) filteredLogs(c *gin.Context) (*gorm.DB, string) {
	q := a.filteredCalls(c)
	if q == nil {
		return nil, ""
	}
	const newest = "calls.created_at DESC, calls.id DESC"
	sort := c.Query("sort")
	var metric string
	switch sort {
	case "":
		return q, newest
	case "input_tokens_desc", "input_tokens_asc":
		metric = "CASE WHEN calls.status <> 0 AND NOT calls.input_estimated THEN calls.input_tokens END"
	case "output_tokens_desc", "output_tokens_asc":
		metric = "CASE WHEN calls.status <> 0 AND NOT calls.output_estimated THEN calls.output_tokens END"
	case "cache_hit_rate_asc", "cache_hit_rate_desc":
		metric = "cache_hit_rate"
	case "cached_input_tokens_desc", "cached_input_tokens_asc":
		metric = "cached_input_tokens"
	case "uncached_input_tokens_desc", "uncached_input_tokens_asc":
		metric = "uncached_input_tokens"
	case "cache_write_tokens_desc", "cache_write_tokens_asc":
		// A zero in the raw counter is meaningful only with a valid breakdown.
		metric = "CASE WHEN " + logCacheCountsKnown + " THEN calls.cache_write_tokens END"
	case "duration_desc", "duration_asc":
		metric = "CASE WHEN calls.status <> 0 THEN calls.duration_ms END"
	case "first_output_desc", "first_output_asc":
		metric = logStageMS("first_output_ms")
	case "output_desc", "output_asc":
		metric = logStageMS("output_ms")
	case "output_tps_desc", "output_tps_asc":
		metric = "output_tps"
	case "cost_desc", "cost_asc":
		// Match the settled cost shown in the log, excluding holds and uncharged overages.
		metric = "CASE WHEN calls.status <> 0 THEN calls.amount END"
	default:
		fail(c, 400, "调用日志排序方式无效")
		return nil, ""
	}
	// Unknown values always follow real measurements, including zero.
	// MySQL already places NULL last for a descending sort.
	if strings.HasSuffix(sort, "_asc") {
		return q, "(" + metric + ") IS NULL, " + metric + " ASC, " + newest
	}
	return q, metric + " DESC, " + newest
}

// Only fixed JSON keys reach this expression. Missing or invalid snapshots
// remain NULL, distinct from a recorded zero.
func logStageMS(key string) string {
	value := "JSON_EXTRACT(calls.timing_data, '$." + key + "')"
	return "CASE WHEN calls.status <> 0 AND JSON_VALID(calls.timing_data) THEN " +
		"CASE WHEN JSON_TYPE(" + value + ") = 'INTEGER' THEN CAST(" + value + " AS SIGNED) END END"
}

// Share one unrounded rate across the page, sorting and CSV. An unknown input
// count does not invalidate confirmed output. 1e3 keeps division in floating point.
var logOutputTPS = `CASE WHEN calls.output_tokens > 0 AND NOT calls.output_estimated
	AND (NOT calls.estimated OR calls.input_estimated)
	THEN calls.output_tokens * 1e3 / NULLIF(GREATEST(0, ` + logStageMS("output_ms") + `), 0) END`

// Cache metrics require a confirmed input and a valid breakdown. Older
// rows predate cache accounting and have zero counters by default.
const logCacheCountsKnown = `calls.status <> 0 AND calls.input_tokens >= 0
	AND NOT calls.input_estimated AND (NOT calls.estimated OR calls.output_estimated)
	AND (calls.input_price IS NOT NULL OR calls.output_estimated OR calls.cache_read_tokens > 0 OR calls.cache_write_tokens > 0)
	AND calls.cache_read_tokens BETWEEN 0 AND calls.input_tokens
	AND calls.cache_write_tokens BETWEEN 0 AND calls.input_tokens - calls.cache_read_tokens`

// Only reads count as hits. An empty input has zero hits and misses but no rate.
const logCacheHitRate = "CASE WHEN " + logCacheCountsKnown + " AND calls.input_tokens > 0 THEN calls.cache_read_tokens * 1e2 / calls.input_tokens END"
const logCachedInput = "CASE WHEN " + logCacheCountsKnown + " THEN calls.cache_read_tokens END"
const logUncachedInput = "CASE WHEN " + logCacheCountsKnown + " THEN calls.input_tokens - calls.cache_read_tokens END"

// Project just the membership columns so date filters still refer to calls.created_at.
func logRows(q *gorm.DB) *gorm.DB {
	return q.Select("calls.*, COALESCE(t.id,0) AS team_id, COALESCE(t.name,'') AS team_name, " +
		logOutputTPS + " AS output_tps, " + logCacheHitRate + " AS cache_hit_rate, " +
		logCachedInput + " AS cached_input_tokens, " + logUncachedInput + " AS uncached_input_tokens").
		Joins("LEFT JOIN (SELECT id, team_id FROM employees) AS roster ON roster.id=calls.employee_id").
		Joins("LEFT JOIN teams t ON t.id=roster.team_id")
}

func (a *App) logs(c *gin.Context) {
	page, size := pageBounds(c, 30, 200)
	q, order := a.filteredLogs(c)
	if q == nil {
		return
	}
	var summary UsageTotals
	items := []logView{}
	// Count, amounts and page all see the same set of settled calls.
	err := q.Transaction(func(tx *gorm.DB) error {
		if err := tx.Session(&gorm.Session{}).Select(usageSQL).Scan(&summary).Error; err != nil {
			return err
		}
		return logRows(tx).Order(order).Offset((page - 1) * size).Limit(size).Find(&items).Error
	}, readSnapshot)
	if !checked(c, err) {
		return
	}
	for i := range items {
		r := &items[i]
		r.Timing = readTiming(r.TimingData)
		r.Cost, r.HeldCost = dollars(r.Amount), dollars(r.Held)
		r.OverageCost, r.PricedCost = dollars(r.Overage), dollars(r.Amount+r.Overage)
	}
	summary.convert()
	c.JSON(200, gin.H{"total": summary.Requests, "summary": summary, "items": items})
}

func pageBounds(c *gin.Context, defaultSize, maxSize int) (int, int) {
	page, _ := strconv.Atoi(c.Query("page"))
	size, _ := strconv.Atoi(c.Query("size"))
	if page < 1 || page > 10000000 {
		page = 1
	}
	if size < 1 || size > maxSize {
		size = defaultSize
	}
	return page, size
}

type metric struct {
	Name     string  `json:"name,omitempty"`
	Date     string  `json:"date,omitempty"`
	Requests int64   `json:"requests"`
	Tokens   int64   `json:"tokens"`
	Amount   int64   `json:"-"`
	Cost     float64 `json:"cost" gorm:"-"`
}

const aggregate = "COUNT(*) AS requests,SUM(input_tokens+output_tokens) AS tokens,SUM(amount) AS amount"

func (a *App) dashboard(c *gin.Context) {
	// Keep the original unfiltered response for older console sessions.
	if c.Request.URL.RawQuery != "" {
		a.usageReport(c)
		return
	}
	day, _, month := periods(a.db.NowFunc())
	trendStart := day.AddDate(0, 0, -13)
	var rows []metric
	if !checked(c, a.db.Model(&Call{}).Select("DATE_FORMAT(created_at,'%Y-%m-%d') AS date,"+aggregate).Where("created_at >= ?", trendStart).Group("DATE_FORMAT(created_at,'%Y-%m-%d')").Scan(&rows).Error) {
		return
	}
	byDate := map[string]metric{}
	for _, v := range rows {
		v.Cost = dollars(v.Amount)
		byDate[v.Date] = v
	}
	trend := []metric{}
	for t := trendStart; !t.After(day); t = t.AddDate(0, 0, 1) {
		d := t.Format(time.DateOnly)
		v := byDate[d]
		v.Date = d
		trend = append(trend, v)
	}
	today := trend[len(trend)-1]
	var amount int64
	if !checked(c, a.db.Model(&Call{}).Select("COALESCE(SUM(amount),0)").Where("created_at >= ?", month).Scan(&amount).Error) {
		return
	}
	result := gin.H{"today_cost": today.Cost, "month_cost": dollars(amount), "today_requests": today.Requests, "today_tokens": today.Tokens, "trend": trend}
	if !a.resourceCounts(c, result) {
		return
	}
	for k, dim := range map[string][2]string{
		"employees": {"MAX(employee)", "employee_id"},
		"teams":     {"COALESCE(MAX(t.name),'未分组')", "COALESCE(t.id,0)"},
		"keys":      {"CONCAT(MAX(employee),' · ',MAX(key_name),' #',key_id)", "key_id"},
		"models":    {"MAX(model)", "model COLLATE utf8mb4_bin"},
	} {
		list := []metric{}
		q := a.db.Model(&Call{}).Select(dim[0]+" AS name,"+aggregate).Where("calls.created_at >= ?", month).Group(dim[1]).Order("amount DESC,requests DESC,name").Limit(50)
		if k == "teams" {
			q = q.Joins("LEFT JOIN employees e ON e.id=calls.employee_id LEFT JOIN teams t ON t.id=e.team_id")
		}
		if !checked(c, q.Scan(&list).Error) {
			return
		}
		for i := range list {
			list[i].Cost = dollars(list[i].Amount)
		}
		result[k] = list
	}
	c.JSON(200, result)
}
func (a *App) resourceCounts(c *gin.Context, result gin.H) bool {
	for k, query := range map[string]*gorm.DB{
		"active_employees": a.db.Model(&Employee{}).Where("enabled = 1"),
		"active_channels":  a.db.Model(&Channel{}).Where("enabled = 1"),
		"active_models":    a.db.Model(&Model{}).Where("enabled = 1 AND channel_id IN (?)", a.db.Model(&Channel{}).Select("id").Where("enabled = 1")).Distinct("name"),
		"active_keys":      a.db.Model(&EmployeeKey{}).Where("enabled = 1 AND (expires_at IS NULL OR expires_at > ?) AND employee_id IN (?)", a.db.NowFunc(), a.db.Model(&Employee{}).Select("id").Where("enabled = 1")),
	} {
		var n int64
		if !checked(c, query.Count(&n).Error) {
			return false
		}
		result[k] = n
	}
	return true
}
