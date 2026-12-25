package main

import (
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// Amounts stay in integer billing units throughout aggregation. Pending
// reservations never count as settled cost or contribute to success rate.
type UsageTotals struct {
	Requests         int64   `json:"requests"`
	Success          int64   `json:"success"`
	Failed           int64   `json:"failed"`
	Pending          int64   `json:"pending"`
	Estimated        int64   `json:"estimated"`
	Review           int64   `json:"review"`
	Unreviewed       int64   `json:"unreviewed"`
	Overage          int64   `json:"-"`
	OverageCost      float64 `gorm:"-" json:"overage_cost"`
	PricedCost       float64 `gorm:"-" json:"priced_cost"`
	Limited          int64   `json:"limited"`
	ServerError      int64   `json:"server_error"`
	InputTokens      int64   `json:"input_tokens"`
	OutputTokens     int64   `json:"output_tokens"`
	CacheReadTokens  int64   `json:"cache_read_tokens"`
	CacheWriteTokens int64   `json:"cache_write_tokens"`
	Tokens           int64   `json:"tokens"`
	AvgMs            float64 `json:"avg_ms"`
	Amount           int64   `json:"-"`
	Held             int64   `json:"-"`
	EstimatedAmount  int64   `json:"-"`
	Cost             float64 `gorm:"-" json:"cost"`
	HeldCost         float64 `gorm:"-" json:"held_cost"`
	EstimatedCost    float64 `gorm:"-" json:"estimated_cost"`
}

func (t *UsageTotals) convert() {
	t.Cost = dollars(t.Amount)
	t.OverageCost = dollars(t.Overage)
	t.PricedCost = dollars(t.Amount + t.Overage)
	t.HeldCost = dollars(t.Held)
	t.EstimatedCost = dollars(t.EstimatedAmount)
}

// Cache reads and writes are subsets of input, never extra tokens. Estimated
// counts include partial reports, but only legacy estimates incurred estimated
// charges. New partial reports bill just the confirmed side.
const usageSQL = `COUNT(*) AS requests,
 COUNT(IF(status BETWEEN 200 AND 299,1,NULL)) AS success,
 COUNT(IF(status<>0 AND status NOT BETWEEN 200 AND 299,1,NULL)) AS failed,
 COUNT(IF(status=0,1,NULL)) AS pending,
 COUNT(IF(estimated AND status<>0,1,NULL)) AS estimated,
 COUNT(IF(uncertain OR overage>0,1,NULL)) AS review,
 COUNT(IF(` + pendingReview + `,1,NULL)) AS unreviewed,
 COALESCE(SUM(overage),0) AS overage,
 COUNT(IF(status=429,1,NULL)) AS limited,
 COUNT(IF(status BETWEEN 500 AND 599,1,NULL)) AS server_error,
 COALESCE(SUM(input_tokens),0) AS input_tokens,
 COALESCE(SUM(output_tokens),0) AS output_tokens,
 COALESCE(SUM(cache_read_tokens),0) AS cache_read_tokens,
 COALESCE(SUM(cache_write_tokens),0) AS cache_write_tokens,
 COALESCE(SUM(input_tokens+output_tokens),0) AS tokens,
 COALESCE(ROUND(AVG(IF(status<>0,duration_ms,NULL)),1),0) AS avg_ms,
 COALESCE(SUM(amount),0) AS amount,
 COALESCE(SUM(held),0) AS held,
 COALESCE(SUM(IF(estimated AND NOT input_estimated AND NOT output_estimated,amount,0)),0) AS estimated_amount`

type usagePoint struct {
	UsageTotals
	Stamp string `json:"date"`
}
type usageRank struct {
	UsageTotals
	TeamID      uint64            `json:"-"`
	TeamName    string            `json:"-"`
	Name        string            `json:"name" gorm:"-"`
	Filter      map[string]string `json:"filter" gorm:"-"`
	EmployeeID  uint64            `json:"-"`
	Employee    string            `json:"-"`
	KeyID       uint64            `json:"-"`
	KeyName     string            `json:"-"`
	ChannelID   uint64            `json:"-"`
	Channel     string            `json:"-"`
	Model       string            `json:"-"`
	GroupsCount int64             `json:"-"`
}

func (r *usageRank) label(dim string) {
	r.convert()
	f := map[string]string{}
	switch dim {
	case "teams":
		f["team_id"] = strconv.FormatUint(r.TeamID, 10)
		r.Name = r.TeamName
		if r.TeamID == 0 {
			r.Name = "未分组"
		}
	case "employees":
		f["employee_id"] = strconv.FormatUint(r.EmployeeID, 10)
		r.Name = r.Employee + " #" + f["employee_id"]
	case "keys":
		f["key_id"] = strconv.FormatUint(r.KeyID, 10)
		r.Name = r.Employee + " · " + r.KeyName + " #" + f["key_id"]
	case "models":
		f["model"] = r.Model
		r.Name = r.Model
	case "channels":
		f["channel_id"] = strconv.FormatUint(r.ChannelID, 10)
		switch {
		case r.ChannelID != 0:
			r.Name = r.Channel + " #" + f["channel_id"]
		case r.Channel != "":
			r.Name = r.Channel + "（历史）"
			f["channel"] = r.Channel
		default:
			r.Name = "未记录渠道"
			f["channel_empty"] = "1"
		}
	}
	r.Filter = f
}

// SQL expressions are constants selected by a whitelist. Old calls have no
// channel ID, so never guess which current channel a saved label refers to.
var rankGroups = map[string]string{
	"teams":     "COALESCE(roster.member_team,0)",
	"employees": "employee_id", "keys": "key_id",
	"models": "model COLLATE utf8mb4_bin", "channels": "channel_id, IF(channel_id=0,channel,'') COLLATE utf8mb4_bin",
}
var rankOrder = map[string]string{
	"cost": "g.amount", "requests": "g.requests", "tokens": "g.tokens", "failed": "g.failed",
	"input_tokens": "g.input_tokens", "output_tokens": "g.output_tokens", "avg_ms": "g.avg_ms",
	// Integer division with / would round very low failure rates to zero.
	"failure_rate": "CAST(g.failed AS DECIMAL(38,16)) / NULLIF(g.success+g.failed,0)",
	"avg_cost":     "CAST(g.amount AS DECIMAL(38,16)) / NULLIF(g.success+g.failed,0)",
}

// WITH ROLLUP computes the weighted total (including average latency) and
// all buckets in one pass. The grand total has a NULL stamp.
func reportSeries(base *gorm.DB, start time.Time, days int) (UsageTotals, []usagePoint, error) {
	step, layout, sqlDate := 24*time.Hour, time.DateOnly, "DATE_FORMAT(created_at,'%Y-%m-%d')"
	if days == 1 {
		step, layout, sqlDate = time.Hour, "2006-01-02 15:00", "DATE_FORMAT(created_at,'%Y-%m-%d %H:00')"
	}
	var samples []usagePoint
	if err := base.Select(sqlDate + " AS stamp," + usageSQL).Group("stamp WITH ROLLUP").Scan(&samples).Error; err != nil {
		return UsageTotals{}, nil, err
	}
	byDate := make(map[string]UsageTotals, len(samples))
	for _, p := range samples {
		p.convert()
		byDate[p.Stamp] = p.UsageTotals
	}
	trend := make([]usagePoint, 0, len(samples))
	for t, end := start, start.AddDate(0, 0, days); t.Before(end); t = t.Add(step) {
		stamp := t.Format(layout)
		trend = append(trend, usagePoint{UsageTotals: byDate[stamp], Stamp: stamp})
	}
	return byDate[""], trend, nil
}

func (a *App) usageReport(c *gin.Context) {
	q := a.filteredCalls(c)
	if q == nil {
		return
	}
	from, err1 := time.ParseInLocation(time.DateOnly, c.Query("from"), a.loc)
	to, err2 := time.ParseInLocation(time.DateOnly, c.Query("to"), a.loc)
	if err1 != nil || err2 != nil || to.After(from.AddDate(0, 0, 365)) {
		fail(c, 400, "请选择完整日期，单次看板统计最多 366 天")
		return
	}
	dim, order := c.DefaultQuery("dimension", "employees"), c.DefaultQuery("sort", "tokens")
	group, sort := rankGroups[dim], rankOrder[order]
	if group == "" || sort == "" {
		fail(c, 400, "统计维度或排序方式无效")
		return
	}
	page, size := pageBounds(c, 10, 100)
	// Calendar days are compared in the configured billing time zone. For
	// the current partial day include only the same elapsed time last period.
	now := a.db.NowFunc().In(a.loc)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, a.loc)
	days := int(to.Sub(from).Round(24*time.Hour)/(24*time.Hour)) + 1
	previousFrom, previousEnd := from.AddDate(0, 0, -days), from
	aligned := to.Equal(today)
	if aligned {
		previousEnd = now.AddDate(0, 0, -days)
	}
	compare := previousFrom.Year() >= 1000 && !to.After(today)
	var totals, previous UsageTotals
	var trend, previousTrend []usagePoint
	var quality usageQuality
	ranking := []usageRank{}
	err := q.Transaction(func(tx *gorm.DB) error {
		base := tx.Session(&gorm.Session{})
		var err error
		totals, trend, err = reportSeries(base, from, days)
		if err != nil {
			return err
		}
		if compare {
			old := tx.Session(&gorm.Session{NewDB: true}).Model(&Call{}).Where("created_at >= ? AND created_at < ?", previousFrom, previousEnd)
			previous, previousTrend, err = reportSeries(applyCallFilters(c, old), previousFrom, days)
			if err != nil {
				return err
			}
		}
		quality, err = loadUsageQuality(base)
		if err != nil {
			return err
		}
		if totals.Requests == 0 {
			return nil
		}
		// Pick a single coherent snapshot for each name rather than MAX(name).
		grouped := base.Group(group)
		fields := "MAX(id) AS latest," + usageSQL
		labels := "g.*,COUNT(*) OVER() AS groups_count,h.employee_id,h.employee,h.key_id,h.key_name,h.channel_id,h.channel,h.model"
		if dim == "teams" {
			grouped = grouped.Joins("LEFT JOIN (SELECT id AS member_id, team_id AS member_team FROM employees) AS roster ON roster.member_id=calls.employee_id")
			fields += ",COALESCE(roster.member_team,0) AS team_id"
		}
		ranks := tx.Session(&gorm.Session{NewDB: true}).Table("(?) AS g", grouped.Select(fields)).Joins("JOIN calls AS h ON h.id=g.latest")
		if dim == "teams" {
			ranks = ranks.Joins("LEFT JOIN teams ON teams.id=g.team_id")
			labels += ",teams.name AS team_name"
		}
		return ranks.Select(labels).Order(sort + " DESC, g.requests DESC, g.latest DESC").Offset((page - 1) * size).Limit(size).Scan(&ranking).Error
	}, readSnapshot)
	if !checked(c, err) {
		return
	}
	var count int64
	for i := range ranking {
		ranking[i].label(dim)
		count = ranking[i].GroupsCount
	}
	result := gin.H{"summary": totals, "trend": trend, "ranking": ranking, "group_total": count, "hourly": days == 1, "quality": quality}
	result["as_of"] = now.Format("2006-01-02 15:04")
	if compare {
		result["previous"] = previous
		result["previous_trend"] = previousTrend
		result["previous_from"] = previousFrom.Format(time.DateOnly)
		result["previous_to"] = from.AddDate(0, 0, -1).Format(time.DateOnly)
		result["previous_aligned"] = aligned
	}
	if a.resourceCounts(c, result) {
		c.JSON(200, result)
	}
}
