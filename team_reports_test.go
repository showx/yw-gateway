package main

import (
	"bytes"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func TestTeamReportQueries(t *testing.T) {
	for _, raw := range []string{
		"period=year", "period=", "period=week&period=day", "team_id=0", "team_id=-1",
		"team_id=1&team_id=2", "employee_id=1", "team_id=1&can_view_cost=1", "team_id=%ZZ",
	} {
		if _, ok := parseTeamReport(raw, false); ok {
			t.Errorf("accepted traffic query %q", raw)
		}
	}
	for _, raw := range []string{
		"", "employee_id=0", "employee_id=1&employee_id=2", "employee_id=1&team_id=1",
		"employee_id=1&page=0", "employee_id=1&page=10000001", "employee_id=1&size=30",
		"employee_id=1&unknown=%ZZ", "employee_id=18446744073709551616",
	} {
		if _, ok := parseTeamReport(raw, true); ok {
			t.Errorf("accepted log query %q", raw)
		}
	}
}

func TestTeamReportsMySQL(t *testing.T) {
	a := integrationApp(t)
	now := time.Date(2026, 3, 4, 12, 0, 0, 0, a.loc)
	a.db.NowFunc = func() time.Time { return now }
	create := func(row any) {
		t.Helper()
		if err := a.db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	first, second, other := Team{Name: "A"}, Team{Name: "B"}, Team{Name: "private-marker"}
	create(&first)
	create(&second)
	create(&other)
	leader := TeamLeader{Username: "leader", Name: "lead", TeamIDs: []uint64{first.ID, second.ID}, Version: 1, Enabled: true}
	create(&leader)
	day, week, month := periods(now)
	joined := month.Add(-time.Hour + 123*time.Millisecond)
	e := Employee{Name: "member", Department: "design", Enabled: true, TeamID: first.ID, TeamJoinedAt: &joined, Models: []string{"private-marker"}}
	idle := Employee{Name: "member", TeamID: second.ID, TeamJoinedAt: &day}
	outside := Employee{Name: "private-marker", TeamID: other.ID, TeamJoinedAt: &joined}
	create(&e)
	create(&idle)
	create(&outside)
	create(&Employee{Name: "private-marker", TeamID: first.ID})
	create(&Employee{Name: "private-marker"})
	for i, at := range []time.Time{joined, month, week, day} {
		create(&Call{EmployeeID: e.ID, CreatedAt: at, RequestID: token(), Model: "alias", Channel: "private-marker",
			UpstreamModel: "private-marker", KeyName: "private-marker", Error: "private-marker",
			InputTokens: 2, OutputTokens: 3, Status: []int{200, 201, 502, 0}[i], DurationMs: int64(100 * (i + 1)),
			Amount: []int64{units(0.125), units(0.25), 0, 0}[i]})
	}
	for _, row := range []Call{
		{EmployeeID: e.ID, CreatedAt: joined.Add(-time.Millisecond)},
		{EmployeeID: e.ID, CreatedAt: day.AddDate(0, 0, 1)},
		{EmployeeID: outside.ID, CreatedAt: day},
		{EmployeeID: idle.ID, CreatedAt: day.Add(-time.Millisecond)},
	} {
		row.RequestID, row.Model, row.Amount = token(), "private-marker", units(100)
		create(&row)
	}

	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("teamLeaderID", leader.ID)
		c.Set("teamLeaderVersion", uint64(1))
		c.Next()
	})
	router.GET("/team/api/traffic", a.teamTraffic)
	router.GET("/team/api/logs", a.teamLogs)
	get := func(path string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest("GET", "/team/api/"+path, nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != want || strings.Contains(w.Body.String(), "private-marker") {
			t.Fatalf("%s: unexpected disclosure or status %d, want %d", path, w.Code, want)
		}
		return w.Body.Bytes()
	}
	update := func(field string, value any) {
		t.Helper()
		if err := a.db.Model(&leader).Update(field, value).Error; err != nil {
			t.Fatal(err)
		}
	}
	logs := fmt.Sprintf("logs?employee_id=%d&period=total", e.ID)
	get("traffic?period=invalid", 400)
	get("logs", 400)
	get(fmt.Sprintf("traffic?team_id=%d", other.ID), 403)
	get(logs, 403)
	for _, tc := range []struct {
		query, period, from string
		count               int64
	}{
		{"?period=day", "day", "2026-03-04", 1},
		{"?period=week", "week", "2026-03-02", 2},
		{"", "month", "2026-03-01", 3},
		{"?period=total", "total", "", 4},
	} {
		data := get("traffic"+tc.query, 200)
		report := readIntegration[struct {
			Period, From, To string
			Items            []teamTrafficRow
		}](t, data)
		if bytes.Contains(data, []byte(`"cost"`)) || len(report.Items) != 2 ||
			report.Period != tc.period || report.From != tc.from || report.To != "2026-03-04" {
			t.Fatalf("unexpected traffic envelope for %s", tc.period)
		}
		row, zero := report.Items[0], report.Items[1]
		if row.ID != e.ID || !row.Enabled || row.TeamName != first.Name || !row.JoinedAt.Equal(joined) ||
			row.Requests != tc.count || row.InputTokens != tc.count*2 || row.OutputTokens != tc.count*3 ||
			row.Pending != 1 || row.LastUsedAt == nil || !row.LastUsedAt.Equal(day) ||
			zero.ID != idle.ID || zero.Enabled || zero.Requests != 0 || zero.Pending != 0 || zero.LastUsedAt != nil {
			t.Fatalf("incorrect traffic for %s: %+v", tc.period, report.Items)
		}
		if tc.period == "total" && (row.Success != 2 || row.Failed != 1 || row.AvgMs != 200) {
			t.Fatal("pending or out-of-scope calls changed settled usage")
		}
	}
	update("can_view_logs", true)
	get(fmt.Sprintf("logs?employee_id=%d", outside.ID), 403)
	get("logs?employee_id=999999", 403)
	type page struct {
		Total int
		Items []struct {
			ID    uint64
			Model string
			Cost  *float64
		}
	}
	data := get(logs, 200)
	p := readIntegration[page](t, data)
	if bytes.Contains(data, []byte(`"cost"`)) || p.Total != 4 || len(p.Items) != 4 || p.Items[0].Model != "alias" {
		t.Fatal("incorrect log visibility")
	}
	update("can_view_cost", true)
	p = readIntegration[page](t, get(logs, 200))
	if p.Total != 4 || p.Items[3].Cost == nil || *p.Items[3].Cost != 0.125 {
		t.Fatal("missing permitted log cost")
	}
	for _, team := range []struct {
		id   uint64
		cost float64
	}{{first.ID, 0.375}, {second.ID, 0}} {
		report := readIntegration[struct{ Items []struct{ Cost *float64 } }](t, get(fmt.Sprintf("traffic?period=total&team_id=%d", team.id), 200))
		if len(report.Items) != 1 || report.Items[0].Cost == nil || *report.Items[0].Cost != team.cost {
			t.Fatal("incorrect single-team selection or cost")
		}
	}

	// Equal timestamps need a stable tie-breaker across pages.
	var last uint64
	for range 20 {
		row := Call{EmployeeID: e.ID, RequestID: token(), CreatedAt: now}
		create(&row)
		last = row.ID
	}
	daily := fmt.Sprintf("logs?employee_id=%d&period=day", e.ID)
	p1 := readIntegration[page](t, get(daily, 200))
	p2 := readIntegration[page](t, get(daily+"&page=2", 200))
	if p1.Total != 21 || len(p1.Items) != 20 || p1.Items[0].ID != last ||
		p2.Total != 21 || len(p2.Items) != 1 || p2.Items[0].Model != "alias" {
		t.Fatal("invalid log order or page size")
	}
	if err := a.db.Model(&e).Update("team_id", other.ID).Error; err != nil {
		t.Fatal(err)
	}
	get(logs, 403)
	update("version", 2)
	get("traffic", 401)
	get(logs, 401)

	update("version", 1)
	if err := a.db.Callback().Query().Before("gorm:query").Register("test:leader_lookup_error", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*TeamLeader); ok {
			tx.AddError(errors.New("private-marker"))
		}
	}); err != nil {
		t.Fatal(err)
	}
	get("traffic", 503)
	get(logs, 503)
}
