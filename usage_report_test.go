package main

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestChannelReportUpgradeMySQL(t *testing.T) {
	db := testDatabase(t)
	// Recreate the previous calls schema in the guarded test database.
	m := db.Migrator()
	for _, index := range []string{"idx_call_channel", "idx_call_key", "idx_review"} {
		if err := m.DropIndex(&Call{}, index); err != nil {
			t.Fatal(err)
		}
	}
	for _, column := range []string{"ChannelID", "AuthType", "UpstreamModel", "Overage", "Uncertain", "ReviewedAt", "ReviewResult"} {
		if err := m.DropColumn(&Call{}, column); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Exec("INSERT INTO calls (request_id,created_at,employee_id,key_id,channel,input_tokens,output_tokens,amount,status) VALUES ('legacy',NOW(),3,5,'旧渠道',123,456,78901,200)").Error; err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := migrate(db); err != nil {
			t.Fatal(err)
		}
		var c Call
		if err := db.First(&c, "request_id = ?", "legacy").Error; err != nil {
			t.Fatal(err)
		}
		if c.ChannelID != 0 || c.Channel != "旧渠道" || c.UpstreamModel != "" || c.AuthType != "" || c.Overage != 0 || c.Uncertain || c.ReviewedAt != nil || c.ReviewResult != "" ||
			c.EmployeeID != 3 || c.KeyID != 5 || c.Amount != 78901 || c.InputTokens != 123 || c.OutputTokens != 456 ||
			!m.HasIndex(&Call{}, "idx_review") || !m.HasIndex(&Call{}, "idx_call_channel") || !m.HasIndex(&Call{}, "idx_call_key") {
			t.Fatal("migration changed historical usage, attributed an unknown channel, or lost an index")
		}
	}
}

func TestFinalRouteAccountingMySQL(t *testing.T) {
	a := integrationApp(t)
	e := Employee{Name: "本机测试", Enabled: true}
	if err := a.db.Create(&e).Error; err != nil {
		t.Fatal(err)
	}
	k := EmployeeKey{EmployeeID: e.ID, Enabled: true, Name: "test", Digest: digest(token())}
	if err := a.db.Create(&k).Error; err != nil {
		t.Fatal(err)
	}
	routes := []Route{
		{Name: "model", ChannelID: 1, Channel: "首选", InputPrice: 2},
		{Name: "model", ChannelID: 2, Channel: "备用", ChatProfile: "test-profile", UpstreamModel: "test-upstream"},
	}
	done, _, err := a.reserve(&Principal{EmployeeID: e.ID, KeyID: k.ID, Local: true}, routes, 100, 10, "local-test")
	if err != nil {
		t.Fatal(err)
	}
	done(Usage{Route: routes[1], Status: 200, Input: 27, Output: 3})
	done(Usage{Route: routes[0], Status: 503, Input: 100})
	var c Call
	if err := a.db.First(&c, "request_id = ?", "local-test").Error; err != nil {
		t.Fatal(err)
	}
	if c.ChannelID != 2 || c.Channel != "备用" || c.UpstreamModel != "test-upstream" || c.AuthType != "chatgpt" ||
		c.InputTokens != 27 || c.OutputTokens != 3 || c.Held != 0 || c.Amount != 0 || c.Status != 200 {
		t.Fatal("expected single settlement on final route")
	}
}

func TestUsageReportsMySQL(t *testing.T) {
	a := integrationApp(t)
	r := a.router()
	ticket := token()
	a.sessions[digest(ticket)] = time.Now().Add(time.Hour)
	get := func(path string, status int) []byte { return loginRequest(t, r, ticket, "GET", path, "", status) }
	for _, s := range []string{"report-options", "dashboard?from=2026-05-01&to=2026-05-02", "logs", "logs/export"} {
		loginRequest(t, r, "unknown", "GET", s, "", 401)
	}
	const dates = "from=2026-05-01&to=2026-05-02"
	start := time.Date(2026, 5, 1, 0, 0, 0, 0, a.loc)
	type view struct {
		Summary UsageTotals
		Trend   []usagePoint
		Ranking []struct {
			Name   string
			Filter map[string]string
			UsageTotals
		}
		GroupTotal int `json:"group_total"`
		Hourly     bool
	}
	load := func(query string) view { return readIntegration[view](t, get("dashboard?"+query, 200)) }
	none := load(dates)
	if none.Summary.Requests != 0 || len(none.Trend) != 2 || none.Trend[1].Stamp != "2026-05-02" {
		t.Fatal("empty date range not filled")
	}
	e := Employee{Name: "李一", Department: "A", Enabled: true}
	if err := a.db.Create(&e).Error; err != nil {
		t.Fatal(err)
	}
	secret := token()
	k := EmployeeKey{EmployeeID: e.ID, Name: "key one", Prefix: "sk-yw-" + token()[:8], Digest: digest(secret)}
	if err := a.db.Create(&k).Error; err != nil {
		t.Fatal(err)
	}
	ch := Channel{Name: "新名称", AuthType: "api_key", Secret: "not-a-key"}
	if err := a.db.Create(&ch).Error; err != nil {
		t.Fatal(err)
	}
	data := []Call{
		{CreatedAt: start.Add(-time.Second), Status: 200, Amount: 9 * scale},
		{CreatedAt: start, EmployeeID: e.ID, Employee: "旧名称", KeyID: k.ID, KeyName: k.Name, Department: "A", Model: "Case", ChannelID: ch.ID, Channel: "旧名", AuthType: "api_key", Status: 200, InputTokens: 12, OutputTokens: 5, DurationMs: 500, Amount: 2001},
		{CreatedAt: start.Add(time.Hour), EmployeeID: e.ID, Employee: e.Name, KeyID: k.ID, KeyName: k.Name, Department: "A", Model: "Case", ChannelID: ch.ID, Channel: ch.Name, AuthType: "api_key", Status: 503, Estimated: true, DurationMs: 1000, Amount: 3000},
		{CreatedAt: start.Add(24 * time.Hour), EmployeeID: e.ID, Employee: e.Name, KeyID: 29, KeyName: "revoked", Model: "case", Channel: "旧名", Status: 200, InputTokens: 30, OutputTokens: 10, DurationMs: 100},
		{CreatedAt: start.Add(46 * time.Hour), EmployeeID: 21, Employee: "李二", KeyID: 24, KeyName: "other", Department: "B", Model: "case", Status: 429},
		{CreatedAt: start.Add(48*time.Hour - time.Millisecond), EmployeeID: 21, Employee: "李二", KeyID: 24, KeyName: "other", Department: "B", Model: "case", Status: 0, Held: 1200},
		{CreatedAt: start.Add(48 * time.Hour), Status: 200, Amount: 5 * scale},
	}
	for i := range data {
		data[i].RequestID = token()
	}
	if err := a.db.Create(&data).Error; err != nil {
		t.Fatal(err)
	}
	v := load(dates)
	s := v.Summary
	if s.Requests != 5 || s.Tokens != 57 || s.InputTokens != 42 || s.OutputTokens != 15 || s.Cost != 0.000005001 || s.HeldCost != 0.0000012 || s.AvgMs != 400 || s.Estimated != 1 || s.EstimatedCost != 0.000003 || s.Failed != 2 || s.Success != 2 || s.Pending != 1 || s.Limited != 1 || s.ServerError != 1 {
		t.Fatalf("wrong summary %+v", s)
	}
	if len(v.Trend) != 2 || v.Trend[0].Tokens != 17 || v.Trend[1].Requests != 3 || !strings.HasPrefix(v.Ranking[0].Name, "李一 #") {
		t.Fatal("trend or renaming mismatch")
	}
	for dim, n := range map[string]int{"employees": 2, "keys": 3, "models": 2, "departments": 3, "channels": 3} {
		res := load(dates + "&dimension=" + dim + "&sort=cost")
		if res.GroupTotal != n || len(res.Ranking) != n {
			t.Fatalf("dimension %s expected %d got %d/%d", dim, n, len(res.Ranking), res.GroupTotal)
		}
		var count int64
		for _, item := range res.Ranking {
			query := url.Values{}
			for key, value := range item.Filter {
				query.Set(key, value)
			}
			result := readIntegration[struct {
				Summary UsageTotals
				Total   int64
				Items   []logView
			}](t, get("logs?"+dates+"&size=1&"+query.Encode(), 200))
			if result.Summary != item.UsageTotals || result.Total != item.Requests || len(result.Items) != 1 {
				t.Fatalf("wrong drilldown %s %+v %+v", dim, item.UsageTotals, result.Summary)
			}
			count += item.Requests
		}
		if count != 5 {
			t.Fatal("groups do not reconcile")
		}
	}
	if z := load(dates + "&dimension=channels&page=2&size=1"); len(z.Ranking) != 1 || z.GroupTotal != 3 {
		t.Fatal("incorrect pagination")
	}
	z := load("from=2026-05-01&to=2026-05-01&estimated=true&key_id=" + fmt.Sprint(k.ID))
	if len(z.Trend) != 24 || !z.Hourly || z.Trend[1].Requests != 1 || z.Summary.Failed != 1 || z.Summary.Requests != 1 || z.GroupTotal != 1 {
		t.Fatalf("hourly %+v", z.Summary)
	}
	for query, want := range map[string]int64{"status=server_error": 1, "status=limited": 1, "estimated=false": 3, "model=Case": 2, "model=case": 3, "status=pending": 1, "channel_id=0&channel_empty=1": 2, "auth_type=unknown": 3, "auth_type=api_key": 2, "request_id=" + data[1].RequestID: 1, "department_empty=1": 1} {
		if n := load(dates + "&" + query).Summary.Requests; n != want {
			t.Errorf("%s: got %d want %d", query, n, want)
		}
	}
	opts := string(get("report-options", 200))
	if strings.Contains(opts, k.Digest) || strings.Contains(opts, k.Prefix) || strings.Contains(opts, ch.Secret) || !strings.Contains(opts, "revoked") || !strings.Contains(opts, "旧名") {
		t.Fatal("missing historical option or exposed secret")
	}
	for _, path := range []string{"logs?from=2026-02-30", "logs?status=other", "logs?key_id=0", "logs?from=2026-12-13&to=2026-11-30", "dashboard?from=2020-01-01&to=2026-01-01", "dashboard?" + dates + "&sort=other", "dashboard?" + dates + "&dimension=other"} {
		get(path, 400)
	}
}
