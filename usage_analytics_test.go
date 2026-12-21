package main

import (
	"slices"
	"testing"
	"time"
)

func TestDashboardAnalyticsMySQL(t *testing.T) {
	a := integrationApp(t)
	now := time.Date(2026, 5, 5, 12, 0, 0, 0, a.loc)
	a.db.NowFunc = func() time.Time { return now }
	create := func(rows any) {
		t.Helper()
		if err := a.db.Create(rows).Error; err != nil {
			t.Fatal(err)
		}
	}
	create(&[]Team{{ID: 10, Name: "甲组"}, {ID: 20, Name: "乙组"}, {ID: 30, Name: "丙组"}})
	create(&[]Employee{{ID: 1, TeamID: 10}, {ID: 2, TeamID: 20}, {ID: 3}, {ID: 4, TeamID: 30}})
	mon := now.Add(-27 * time.Hour) // Monday at 09:00 in Shanghai
	cutoff := now.AddDate(0, 0, -2)
	call := func(id uint64, at time.Time, code int, ms, cost int64) Call {
		c := Call{EmployeeID: id, CreatedAt: at, RequestID: token(), Status: code, DurationMs: ms, Amount: cost * scale}
		if code == 0 {
			c.Held = 10 * scale
		} else {
			c.InputTokens = 5
		}
		return c
	}
	calls := []Call{
		call(1, mon, 503, 100, 6), call(1, mon, 0, 0, 0), call(1, mon, 0, 0, 0),
		call(2, mon, 503, 99, 0), call(2, mon, 200, 100, 24), call(2, mon.AddDate(0, 0, 1), 503, 100, 0),
		call(3, mon.Add(time.Hour), 503, 100, 0), call(3, mon, 200, 120, 8),
		call(4, mon, 0, 0, 0),
		call(1, cutoff.Add(-time.Second), 200, 50, 5), call(1, cutoff, 200, 50, 9),
	}
	create(&calls)

	r := a.router()
	ticket := token()
	a.sessions[digest(ticket)] = time.Now().Add(time.Hour)
	const dates = "?from=2026-05-04&to=2026-05-05"
	type report struct {
		Summary, Previous UsageTotals
		PreviousTrend     []usagePoint `json:"previous_trend"`
		Aligned           bool         `json:"previous_aligned"`
		Ranking           []usageRank
		Quality           usageQuality
		Items             []logView
	}
	get := func(path, filters string) report {
		t.Helper()
		return readIntegration[report](t, loginRequest(t, r, ticket, "GET", path+dates+filters, "", 200))
	}
	load := func(filters string) report {
		t.Helper()
		d := get("dashboard", "&dimension=teams"+filters)
		var requests, tokens, failed, statuses int64
		var cost float64
		for _, cell := range d.Quality.Heatmap {
			requests += cell.Requests
			tokens += cell.Tokens
			failed += cell.Failed
			cost += cell.Cost
		}
		for _, s := range d.Quality.Statuses {
			statuses += s.Requests
		}
		s := d.Summary
		if requests != s.Requests || statuses != s.Requests || failed != s.Failed || tokens != s.Tokens || cost != s.Cost {
			t.Fatalf("quality and totals disagree for %q: %+v %+v", filters, d.Quality, s)
		}
		return d
	}

	// Completed failure rates 1, 2/3, 1/2 and average charges $6, $8, $4.
	// Including pending calls would place 甲组 third for both metrics.
	for sort, want := range map[string][]string{"failure_rate": {"10", "20", "0", "30"}, "avg_cost": {"20", "10", "0", "30"}} {
		d := load("&sort=" + sort)
		var got []string
		for _, row := range d.Ranking {
			got = append(got, row.Filter["team_id"])
		}
		if !slices.Equal(got, want) || d.Ranking[2].Name != "未分组" || d.Ranking[3].Pending != 1 {
			t.Fatalf("%s ranking: %+v", sort, d.Ranking)
		}
	}
	d := load("&team_id=10")
	p := d.PreviousTrend
	if !d.Aligned || len(p) != 2 || p[0].Stamp != "2026-05-02" || p[0].Requests != 0 || p[1].Stamp != "2026-05-03" ||
		p[1].UsageTotals != d.Previous || d.Previous.Requests != 1 || d.Previous.Cost != 5 {
		t.Fatalf("previous series: %+v, total %+v", p, d.Previous)
	}
	for filter, count := range map[string]int64{
		"&team_id=0": 2, "&team_id=10": 3, "&min_ms=0": 6, "&weekday=0&hour=9&code=503&min_ms=100": 1,
	} {
		d, logs := load(filter), get("logs", filter)
		if d.Summary.Requests != count || logs.Summary != d.Summary || int64(len(logs.Items)) != count ||
			(count == 1 && logs.Items[0].RequestID != calls[0].RequestID) {
			t.Fatalf("drilldown %s: dashboard %+v logs %+v", filter, d.Summary, logs.Summary)
		}
	}
	if err := a.db.Model(&Employee{ID: 1}).Updates(Employee{TeamID: 20, TeamJoinedAt: &now}).Error; err != nil {
		t.Fatal(err)
	}
	old, moved := load("&team_id=10"), load("&team_id=20")
	if old.Summary.Requests != 0 || old.Previous.Requests != 0 || moved.Summary.Requests != 6 ||
		moved.Previous.Cost != 5 || len(moved.Ranking) != 1 || moved.Ranking[0].Name != "乙组" {
		t.Fatal("admin history must follow the current roster")
	}
	for _, invalid := range []string{"team_id=-1", "code=99", "code=600", "weekday=7", "hour=24", "hour=x", "min_ms=-1", "min_ms=9007199254740992"} {
		loginRequest(t, r, ticket, "GET", "dashboard"+dates+"&"+invalid, "", 400)
	}
}
