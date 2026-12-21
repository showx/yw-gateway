package main

import (
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type employeeTrafficRow struct {
	TeamID     uint64      `json:"team_id"`
	TeamName   string      `json:"team_name"`
	ID         uint64      `json:"id"`
	Name       string      `json:"name"`
	Department string      `json:"department"`
	Enabled    bool        `json:"enabled"`
	Usage      UsageTotals `json:"usage"`
	budgetView
}

func (a *App) employeeTraffic(c *gin.Context) {
	period := c.DefaultQuery("period", "month")
	now := a.db.NowFunc().In(a.loc)
	day, week, month := periods(now)
	start, valid := map[string]time.Time{"day": day, "week": week, "month": month, "total": {}}[period]
	if !valid {
		fail(c, 400, "统计周期无效")
		return
	}
	from := ""
	if !start.IsZero() {
		from = start.Format(time.DateOnly)
	}
	// Use one snapshot for the full employee list and both aggregates. A
	// settlement must not appear in just one of the usage and quota columns.
	var employees []Employee
	var spent []totals
	var usage []struct {
		EmployeeID uint64
		UsageTotals
	}
	err := a.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		if err := tx.Omit("Models").Order("id DESC").Find(&employees).Error; err != nil {
			return err
		}
		if err := addTeamNames(tx, employees); err != nil {
			return err
		}
		end := day.AddDate(0, 0, 1)
		if err := spending(tx, now, false).Where("created_at < ?", end).Scan(&spent).Error; err != nil {
			return err
		}
		q := tx.Model(&Call{}).Where("created_at < ?", end)
		if !start.IsZero() {
			q = q.Where("created_at >= ?", start)
		}
		return q.Select("employee_id," + usageSQL).Group("employee_id").Scan(&usage).Error
	}, readSnapshot)
	if !checked(c, err) {
		return
	}
	costs := make(map[uint64]totals, len(spent))
	for _, s := range spent {
		costs[s.EmployeeID] = s
	}
	stats := make(map[uint64]UsageTotals, len(usage))
	for _, u := range usage {
		u.convert()
		stats[u.EmployeeID] = u.UsageTotals
	}
	items := make([]employeeTrafficRow, 0, len(employees))
	for _, e := range employees {
		items = append(items, employeeTrafficRow{
			TeamID: e.TeamID, TeamName: e.TeamName,
			ID: e.ID, Name: e.Name, Department: e.Department, Enabled: e.Enabled,
			Usage: stats[e.ID], budgetView: budgetSummary(e, costs[e.ID]),
		})
	}
	c.JSON(200, gin.H{"period": period, "from": from, "to": day.Format(time.DateOnly), "items": items})
}

func (a *App) saveEmployeeQuotas(c *gin.Context) {
	// Explicit zero removes a limit. Missing or null fields must never do so.
	var body struct {
		Monthly *float64 `json:"quota" binding:"required"`
		Weekly  *float64 `json:"weekly_quota" binding:"required"`
		Daily   *float64 `json:"daily_quota" binding:"required"`
		Total   *float64 `json:"total_quota" binding:"required"`
	}
	if !bind(c, &body) {
		return
	}
	b := budgets{*body.Monthly, *body.Weekly, *body.Daily, *body.Total}
	var e Employee
	if b.apply(c, &e) {
		a.updateEmployee(c, e, "Daily", "Weekly", "Monthly", "Lifetime")
	}
}
