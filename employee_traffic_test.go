package main

import (
	"bytes"
	"fmt"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestEmployeeTrafficAccessAndQuotaValidation(t *testing.T) {
	a := &App{}
	r := a.router()
	loginRequest(t, r, "invalid", "GET", "employee-traffic", "", 401)
	loginRequest(t, r, "invalid", "PUT", "employees/1/quotas", "{}", 401)

	// Invalid requests must fail before any database access.
	validation := gin.New()
	validation.PUT("/admin/api/employees/:id/quotas", a.saveEmployeeQuotas)
	for _, body := range []string{
		`{"quota":1,"weekly_quota":2,"total_quota":3}`,
		`{"quota":1,"weekly_quota":null,"daily_quota":1,"total_quota":3}`,
		`{"quota":-1,"weekly_quota":2,"daily_quota":1,"total_quota":3}`,
		`{"quota":1,"weekly_quota":2,"daily_quota":1,"total_quota":100000001}`,
		`{"quota":1,"weekly_quota":2,"daily_quota":1e-11,"total_quota":3}`,
	} {
		loginRequest(t, validation, "", "PUT", "employees/1/quotas", body, 400)
	}
}

func TestEmployeeTrafficMySQL(t *testing.T) {
	a := integrationApp(t)
	r := a.router()
	ticket := token()
	a.sessions[digest(ticket)] = time.Now().Add(time.Minute)
	now := time.Date(2026, 3, 4, 0, 5, 0, 0, a.loc)
	a.db.NowFunc = func() time.Time { return now }
	get := func(query string, status int) []byte {
		t.Helper()
		return loginRequest(t, r, ticket, "GET", "employee-traffic"+query, "", status)
	}
	get("?period=year", 400)
	if !bytes.Contains(get("", 200), []byte(`"items":[]`)) {
		t.Fatal("expected an empty employee list")
	}
	e := Employee{Name: "同名", Department: "A", Enabled: true, Models: []string{"private-model"}, Daily: units(5)}
	if err := a.db.Create(&e).Error; err != nil {
		t.Fatal(err)
	}
	if err := a.db.Create(&Employee{Name: e.Name, Department: "B"}).Error; err != nil {
		t.Fatal(err)
	}
	day, week, month := periods(now)
	for i, d := range []time.Time{day, week, month, month.Add(-time.Second)} {
		call := Call{EmployeeID: e.ID, KeyID: uint64(i + 1), RequestID: token(), CreatedAt: d,
			InputTokens: 10, OutputTokens: 2, Amount: units(0.25), Status: 200}
		if err := a.db.Create(&call).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := a.db.Create(&Call{EmployeeID: e.ID, RequestID: token(), Held: units(0.1)}).Error; err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		query, period, from string
		n                   int64
	}{
		{"?period=day", "day", "2026-03-04", 1},
		{"?period=week", "week", "2026-03-02", 2},
		{"", "month", "2026-03-01", 3},
		{"?period=total", "total", "", 4},
	} {
		data := get(tc.query, 200)
		if bytes.Contains(data, []byte(`"keys"`)) || bytes.Contains(data, []byte(`"models"`)) {
			t.Fatal("unexpected employee details")
		}
		report := readIntegration[struct {
			Period, From, To string
			Items            []employeeTrafficRow
		}](t, data)
		if report.Period != tc.period || report.From != tc.from || report.To != "2026-03-04" || len(report.Items) != 2 {
			t.Fatalf("invalid report for %s", tc.period)
		}
		zero, row := report.Items[0], report.Items[1]
		if zero.Enabled || zero.Usage != (UsageTotals{}) || row.ID != e.ID || !row.Enabled {
			t.Fatal("missing idle employee or incorrect grouping")
		}
		if row.Daily != 5 || row.DaySpent != 0.25 || row.WeekSpent != 0.5 || row.MonthSpent != 0.75 || row.TotalSpent != 1 {
			t.Fatalf("unexpected budget summary %+v", row.budgetView)
		}
		u := row.Usage
		if u.Requests != tc.n+1 || u.Tokens != tc.n*12 || u.Cost != float64(tc.n)*0.25 || u.Pending != 1 || u.HeldCost != 0.1 {
			t.Fatalf("incorrect %s aggregation %+v", tc.period, u)
		}
	}

	const update = `{"daily_quota":0,"weekly_quota":2,"quota":3.5,"total_quota":4,"enabled":false,"models":[]}`
	path := fmt.Sprintf("employees/%d/quotas", e.ID)
	loginRequest(t, r, ticket, "PUT", "employees/99999/quotas", update, 404)
	for range 2 {
		loginRequest(t, r, ticket, "PUT", path, update, 200)
	}
	var got Employee
	if err := a.db.First(&got, e.ID).Error; err != nil || got.Daily != 0 || got.Weekly != units(2) ||
		got.Monthly != units(3.5) || got.Lifetime != units(4) || !got.Enabled || got.Name != e.Name ||
		got.Department != e.Department || len(got.Models) != 1 || got.Models[0] != e.Models[0] {
		t.Fatal("quota-only update failed or modified other fields")
	}
	var event AuditEvent
	if err := a.db.Last(&event).Error; err != nil || event.Action != "update" || event.Resource != "employee" || event.TargetID != e.ID || event.Status != 200 {
		t.Fatal("missing quota audit event")
	}
}
