package main

import (
	"slices"
	"testing"
	"time"
)

func TestUsageQualityMySQL(t *testing.T) {
	a := integrationApp(t)
	r := a.router()
	ticket := token()
	a.sessions[digest(ticket)] = time.Now().Add(time.Hour)
	load := func(filter string) usageQuality {
		t.Helper()
		path := "dashboard?from=2026-05-03&to=2026-05-10" + filter
		v := readIntegration[struct {
			Quality usageQuality
		}](t, loginRequest(t, r, ticket, "GET", path, "", 200))
		return v.Quality
	}
	if q := load(""); q.Statuses == nil || len(q.Statuses) != 0 || q.Heatmap == nil || len(q.Heatmap) != 0 || q.PeakRPMAt != "" {
		t.Fatalf("expected empty quality series: %+v", q)
	}

	// Equally busy minutes on either side of a local Sunday/Monday boundary.
	start := time.Date(2026, 5, 3, 23, 59, 0, 0, a.loc)
	calls := make([]Call, 0, 102)
	for i := range 100 {
		c := Call{
			RequestID: token(), CreatedAt: start.Add(time.Duration(i) * time.Second),
			EmployeeID: 1, Model: "Case", ChannelID: 1, Channel: "Shared",
			DurationMs: int64(i), Status: 200, InputTokens: 2, OutputTokens: 1, Amount: 1,
		}
		if i >= 50 {
			c.CreatedAt = c.CreatedAt.Add(10 * time.Second)
			c.EmployeeID, c.Model, c.Channel = 2, "case", "Renamed"
			c.InputTokens, c.Amount = 3, 10
		}
		switch i {
		case 0, 1:
			c.Status, c.DurationMs = 429, 0
		case 98:
			c.ChannelID, c.Channel, c.Status = 0, "Shared", 503
		case 99:
			c.ChannelID, c.Channel = 0, "shared"
		}
		calls = append(calls, c)
	}
	calls = append(calls,
		Call{RequestID: token(), CreatedAt: start.AddDate(0, 0, 7), EmployeeID: 1, Model: "Case", DurationMs: 8000, Held: scale},
		Call{RequestID: token(), CreatedAt: start.AddDate(0, 0, 7).Add(time.Minute), Status: 502, InputTokens: 999, DurationMs: 999},
	)
	if err := a.db.Create(&calls).Error; err != nil {
		t.Fatal(err)
	}
	q := load("")
	if q.P50Ms != 49 || q.P95Ms != 94 || q.P99Ms != 98 || q.MaxMs != 99 {
		t.Fatalf("incorrect nearest ranks: %+v", q)
	}
	if q.Employees != 2 || q.Models != 2 || q.Channels != 3 {
		t.Fatalf("wrong distinct counts: %+v", q)
	}
	if q.PeakRPM != 50 || q.PeakRPMAt != "2026-05-03 23:59" || q.PeakTPM != 200 || q.PeakTPMAt != "2026-05-04 00:00" {
		t.Fatalf("peak values and first occurrences: %+v", q)
	}
	if !slices.Equal(q.Statuses, []usageStatus{{200, 97}, {429, 2}, {0, 1}, {503, 1}}) {
		t.Fatalf("status distribution: %+v", q.Statuses)
	}
	want := []usageHeatCell{
		{Weekday: 0, Hour: 0, Requests: 50, Tokens: 200, Failed: 1, Cost: dollars(500)},
		{Weekday: 6, Hour: 23, Requests: 51, Tokens: 150, Failed: 2, Cost: dollars(50)},
	}
	if !slices.Equal(q.Heatmap, want) {
		t.Fatalf("heatmap: %+v", q.Heatmap)
	}
	q = load("&model=Case&status=error")
	if q.P99Ms != 0 || q.Employees != 1 || q.Models != 1 || q.Channels != 1 || q.PeakRPM != 2 || q.PeakTPM != 6 ||
		!slices.Equal(q.Statuses, []usageStatus{{429, 2}}) || len(q.Heatmap) != 1 || q.Heatmap[0].Failed != 2 {
		t.Fatalf("filtered errors: %+v", q)
	}
	q = load("&status=pending")
	if q.MaxMs != 0 || q.Channels != 0 || q.PeakRPM != 1 || q.PeakTPM != 0 || q.PeakTPMAt != "2026-05-10 23:59" ||
		len(q.Heatmap) != 1 || q.Heatmap[0].Cost != 0 || q.Heatmap[0].Failed != 0 {
		t.Fatalf("pending-only range: %+v", q)
	}
}
