package main

import (
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// Select integer billing units only when authorized. A zero balance must be
// distinguishable from a report that does not disclose costs.
type teamReportAmount int64

func (v teamReportAmount) MarshalJSON() ([]byte, error) {
	return json.Marshal(dollars(int64(v)))
}

type teamTrafficRow struct {
	ID           uint64            `json:"id"`
	Name         string            `json:"name"`
	Enabled      bool              `json:"enabled"`
	TeamID       uint64            `json:"team_id"`
	TeamName     string            `json:"team_name"`
	JoinedAt     time.Time         `json:"joined_at"`
	Requests     int64             `json:"requests"`
	Success      int64             `json:"success"`
	Failed       int64             `json:"failed"`
	Pending      int64             `json:"pending"`
	InputTokens  int64             `json:"input_tokens"`
	OutputTokens int64             `json:"output_tokens"`
	AvgMs        float64           `json:"avg_ms"`
	LastUsedAt   *time.Time        `json:"last_used_at"`
	Cost         *teamReportAmount `json:"cost,omitempty"`
}

type teamLogRow struct {
	ID           uint64            `json:"id"`
	CreatedAt    time.Time         `json:"created_at"`
	Model        string            `json:"model"`
	InputTokens  int64             `json:"input_tokens"`
	OutputTokens int64             `json:"output_tokens"`
	Status       int               `json:"status"`
	DurationMs   int64             `json:"duration_ms"`
	Cost         *teamReportAmount `json:"cost,omitempty"`
}

type teamReportQuery struct {
	period             string
	teamID, employeeID uint64
	page               int
}

func parseTeamReport(raw string, logs bool) (teamReportQuery, bool) {
	q := teamReportQuery{period: "month", page: 1}
	params, err := url.ParseQuery(raw)
	if err != nil {
		return q, false
	}
	for key, values := range params {
		if len(values) != 1 || values[0] == "" {
			return q, false
		}
		if key == "period" {
			q.period = values[0]
			continue
		}
		v, err := strconv.ParseUint(values[0], 10, 64)
		if err != nil || v == 0 {
			return q, false
		}
		switch {
		case !logs && key == "team_id":
			q.teamID = v
		case logs && key == "employee_id":
			q.employeeID = v
		case logs && key == "page" && v <= 10000000:
			q.page = int(v)
		default:
			return q, false
		}
	}
	return q, (!logs || q.employeeID != 0) && slices.Contains([]string{"day", "week", "month", "total"}, q.period)
}

func (a *App) teamTraffic(c *gin.Context) { a.teamReport(c, false) }
func (a *App) teamLogs(c *gin.Context)    { a.teamReport(c, true) }

func (a *App) teamReport(c *gin.Context, logs bool) {
	q, ok := parseTeamReport(c.Request.URL.RawQuery, logs)
	if !ok {
		fail(c, 400, "请检查统计周期、分组、员工编号和页码")
		return
	}
	day, week, month := periods(a.db.NowFunc().In(a.loc))
	start := map[string]time.Time{"day": day, "week": week, "month": month}[q.period]
	expired := errors.New("请重新登录团队工作台")
	denied := errors.New("无权查看该范围的数据")
	var result gin.H
	err := a.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		leader, err := authorizedLeader(tx, c)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return expired
		}
		if err != nil {
			return err
		}
		if logs && !leader.canReadLogs() {
			return denied
		}
		members := leader.scopeGroups(tx.Table("employees AS e").Joins("JOIN teams AS t ON t.id = e.team_id")).
			Where("e.team_joined_at IS NOT NULL")
		if q.teamID != 0 {
			var n int64
			if err := leader.scopeGroups(tx.Table("teams AS t")).Where("t.id = ?", q.teamID).Count(&n).Error; err != nil {
				return err
			}
			if n == 0 {
				return denied
			}
			members = members.Where("t.id = ?", q.teamID)
		}
		// Keep both bounds in the join so members with no qualifying calls
		// remain visible. A rejoin starts a new history, even for period=total.
		join := "JOIN calls AS r ON r.employee_id=e.id AND r.created_at >= e.team_joined_at AND r.created_at < ?"
		args := []any{day.AddDate(0, 0, 1)}
		from := ""
		if !start.IsZero() {
			join += " AND r.created_at >= ?"
			args = append(args, start)
			from = start.Format(time.DateOnly)
		}
		if logs {
			const size = 20
			members = members.Where("e.id = ?", q.employeeID)
			var total int64
			if err := members.Session(&gorm.Session{}).Count(&total).Error; err != nil {
				return err
			}
			if total == 0 {
				return denied
			}
			calls := members.Joins(join, args...)
			if err := calls.Session(&gorm.Session{}).Count(&total).Error; err != nil {
				return err
			}
			fields := "r.id, r.created_at, r.model, r.input_tokens, r.output_tokens, r.status, r.duration_ms"
			if leader.canReadCost() {
				fields += ", r.amount AS cost"
			}
			items := []teamLogRow{}
			if err := calls.Select(fields).Order("r.created_at DESC, r.id DESC").Offset((q.page - 1) * size).Limit(size).Scan(&items).Error; err != nil {
				return err
			}
			result = gin.H{"total": total, "items": items}
			return nil
		}
		fields := `e.id, e.name, e.enabled, e.team_id, t.name AS team_name, e.team_joined_at AS joined_at,
			COUNT(r.id) AS requests,
			COUNT(IF(r.status BETWEEN 200 AND 299,1,NULL)) AS success,
			COUNT(IF(r.status<>0 AND r.status NOT BETWEEN 200 AND 299,1,NULL)) AS failed,
			COUNT(IF(r.status=0,1,NULL)) AS pending,
			COALESCE(SUM(r.input_tokens),0) AS input_tokens, COALESCE(SUM(r.output_tokens),0) AS output_tokens,
			COALESCE(ROUND(AVG(IF(r.status<>0,r.duration_ms,NULL)),1),0) AS avg_ms,
			MAX(r.created_at) AS last_used_at`
		if leader.canReadCost() {
			fields += ", COALESCE(SUM(r.amount),0) AS cost"
		}
		items := []teamTrafficRow{}
		if err := members.Joins("LEFT "+join, args...).Select(fields).Group("e.id, t.id").Order("e.team_id, e.id").Scan(&items).Error; err != nil {
			return err
		}
		result = gin.H{"period": q.period, "from": from, "to": day.Format(time.DateOnly), "items": items}
		return nil
	}, readSnapshot)
	switch err {
	case expired:
		fail(c, 401, expired.Error())
	case denied:
		fail(c, 403, denied.Error())
	case nil:
		c.JSON(200, result)
	default:
		fail(c, 503, "团队用量查询暂时不可用，请稍后重试")
	}
}
