package main

import (
	"database/sql"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type logView struct {
	Call
	Cost        float64 `json:"cost"`
	HeldCost    float64 `json:"held_cost"`
	OverageCost float64 `json:"overage_cost"`
	PricedCost  float64 `json:"priced_cost"`
}

var readSnapshot = &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}

func (a *App) logs(c *gin.Context) {
	page, size := pageBounds(c, 30, 200)
	q := a.filteredCalls(c)
	if q == nil {
		return
	}
	var summary UsageTotals
	var calls []Call
	// Count, amounts and page all see the same set of settled calls.
	err := q.Transaction(func(tx *gorm.DB) error {
		if err := tx.Session(&gorm.Session{}).Select(usageSQL).Scan(&summary).Error; err != nil {
			return err
		}
		return tx.Order("created_at DESC, id DESC").Offset((page - 1) * size).Limit(size).Find(&calls).Error
	}, readSnapshot)
	if !checked(c, err) {
		return
	}
	items := make([]logView, 0, len(calls))
	for _, r := range calls {
		items = append(items, logView{r, dollars(r.Amount), dollars(r.Held), dollars(r.Overage), dollars(r.Amount + r.Overage)})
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
		"employees":   {"MAX(employee)", "employee_id"},
		"departments": {"COALESCE(NULLIF(department,''),'未分部门')", "department"},
		"keys":        {"CONCAT(MAX(employee),' · ',MAX(key_name),' #',key_id)", "key_id"},
		"models":      {"MAX(model)", "model COLLATE utf8mb4_bin"},
	} {
		list := []metric{}
		q := a.db.Model(&Call{}).Select(dim[0]+" AS name,"+aggregate).Where("created_at >= ?", month).Group(dim[1]).Order("amount DESC,requests DESC,name").Limit(50)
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
