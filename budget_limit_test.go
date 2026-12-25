package main

import (
	"sync"
	"testing"
	"time"
)

func TestConcurrentFinalChargesMySQL(t *testing.T) {
	a := integrationApp(t)
	a.cfg.Concurrency = 8
	route := Route{Name: "team", ChannelID: 1, Channel: "mock", InputPrice: 1, OutputPrice: 1}
	e := Employee{Name: "budget", Enabled: true, Daily: 150000, Weekly: 300000, Monthly: 500000, Lifetime: 1000000}
	if err := a.db.Create(&e).Error; err != nil {
		t.Fatal(err)
	}
	var principals []*Principal
	for i := 0; i < 4; i++ {
		k, err := createKey(a.db, e.ID, "test")
		if err != nil {
			t.Fatal(err)
		}
		p, err := a.authorize(k)
		if err != nil {
			t.Fatal(err)
		}
		principals = append(principals, p)
	}
	submit := func(i int, in, out int64) func(Usage) {
		done, _, err := a.reserve(principals[i], []Route{route}, in, out, token())
		if err != nil {
			t.Fatal(err)
		}
		return done
	}
	submit(0, 100, 50)(Usage{Route: route, Status: 200, Input: 180, Output: 20})
	var first Call
	if err := a.db.First(&first).Error; err != nil || first.Amount != 150000 || first.Overage != 50000 || first.Held != 0 || first.InputTokens != 180 {
		t.Fatalf("cap failed %#v %v", first, err)
	}
	if _, status, err := a.reserve(principals[1], []Route{route}, 1, 1, token()); err == nil || status != 429 {
		t.Fatal("did not stop at quota")
	}
	if err := a.db.Model(&e).Update("daily", 0).Error; err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	start := make(chan struct{})
	for i := range principals {
		f := submit(i, 20, 10)
		group.Add(1)
		go func() {
			defer group.Done()
			<-start
			f(Usage{Route: route, Status: 200, Input: 60, Output: 20})
			f(Usage{Route: route, Status: 200, Input: 200, Output: 20})
		}()
	}
	close(start)
	group.Wait()
	var totals UsageTotals
	if err := a.db.Model(&Call{}).Select(usageSQL).Scan(&totals).Error; err != nil {
		t.Fatal(err)
	}
	if totals.Amount != 300000 || totals.Overage != 220000 || totals.Tokens != 520 || totals.Success != 5 || totals.Limited != 1 || totals.Pending != 0 || totals.Held != 0 || totals.Review != 4 {
		t.Fatalf("concurrent cap mismatch %+v", totals)
	}
	if _, status, _ := a.reserve(principals[3], []Route{route}, 1, 1, token()); status != 429 {
		t.Fatal("weekly cap missed")
	}
	if err := a.db.Model(&e).Update("weekly", 0).Error; err != nil {
		t.Fatal(err)
	}
	submit(2, 1, 1)(Usage{Route: route, Status: 499, Uncertain: true})
	r := a.router()
	ticket := token()
	a.sessions[digest(ticket)] = time.Now().Add(time.Minute)
	for filter, n := range map[string]int64{"overage": 4, "all": 5, "uncertain": 1} {
		logs := readIntegration[struct {
			Summary UsageTotals
			Items   []logView
		}](t, loginRequest(t, r, ticket, "GET", "logs?review="+filter, "", 200))
		if logs.Summary.Requests != n || logs.Summary.Review != n || int64(len(logs.Items)) != n {
			t.Errorf("bad filter %s %+v", filter, logs.Summary)
		}
		if filter == "all" && (logs.Summary.OverageCost != 0.00022 || logs.Summary.PricedCost != 0.00044 || logs.Summary.Cost != 0.00022) {
			t.Fatalf("wrong review breakdown %+v", logs.Summary)
		}
	}
	loginRequest(t, r, ticket, "GET", "logs?review=bad", "", 400)
}

func TestRecoveryAcrossBudgetPeriodsMySQL(t *testing.T) {
	a := integrationApp(t)
	e := Employee{Name: "monthly", Enabled: true, Monthly: 120, Lifetime: 300}
	if err := a.db.Create(&e).Error; err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 3, 1, 0, 0, 0, 0, a.loc)
	for _, c := range []Call{
		{RequestID: "previous", EmployeeID: e.ID, CreatedAt: start.Add(-time.Second), Held: 220},
		{RequestID: "march", EmployeeID: e.ID, CreatedAt: start, Amount: 110, Status: 200},
		{RequestID: "pending", EmployeeID: e.ID, CreatedAt: start, Held: 50},
		{RequestID: "next", EmployeeID: e.ID, CreatedAt: start.AddDate(0, 1, 0), Held: 120},
	} {
		if err := a.db.Create(&c).Error; err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := recoverHolds(a.db); err != nil {
			t.Fatal(err)
		}
	}
	for id, want := range map[string]int64{"previous": 0, "march": 110, "pending": 0, "next": 0} {
		var c Call
		if err := a.db.First(&c, "request_id = ?", id).Error; err != nil {
			t.Fatal(err)
		}
		if c.Amount != want || c.Overage != 0 || c.Held != 0 || id != "march" && (!c.Uncertain || !c.Estimated || !c.InputEstimated || !c.OutputEstimated || c.Status != 503) {
			t.Fatalf("recovery charged a hold or changed settled usage %+v", c)
		}
	}
}
