package main

import (
	"fmt"
	"testing"
	"time"
)

func TestChannelFailureAlertsMySQL(t *testing.T) {
	a := integrationApp(t)
	now := time.Date(2026, 7, 1, 0, 12, 0, 0, a.loc)
	a.db.Config.NowFunc = func() time.Time { return now }
	channel := Channel{Name: "fixture", AuthType: "chatgpt", ChatProfile: "private-profile", Enabled: true}
	if err := a.db.Create(&channel).Error; err != nil {
		t.Fatal(err)
	}
	router := a.router()
	ticket := token()
	a.sessions[digest(ticket)] = time.Now().Add(time.Minute)
	alerts := func() []channelFailureAlert {
		t.Helper()
		data := loginRequest(t, router, ticket, "GET", "attention", "", 200)
		return readIntegration[attentionCounts](t, data).ChannelFailures
	}
	add := func(id uint64, status, ago int) {
		t.Helper()
		end := now.Add(-time.Duration(ago) * time.Minute)
		record := Call{RequestID: token(), ChannelID: id, Channel: "old label", Status: status,
			CreatedAt: end.Add(-5 * time.Minute), SettledAt: &end}
		if err := a.db.Create(&record).Error; err != nil {
			t.Fatal(err)
		}
	}
	add(channel.ID, 502, 15) // left boundary excluded
	add(channel.ID, 504, 14) // started before the window and before midnight
	add(channel.ID, 502, 7)
	add(channel.ID, 200, 4)
	add(channel.ID, 499, 3)
	add(channel.ID, 429, 2)
	add(channel.ID, 502, -30)
	add(channel.ID+1, 502, 1)
	for i := 0; i < 3; i++ {
		add(0, 503, i)
	}
	if got := alerts(); len(got) != 0 {
		t.Fatalf("spurious channel failure: %+v", got)
	}
	add(channel.ID, 503, 0)
	if got := alerts(); len(got) != 1 || got[0].ChannelID != channel.ID || got[0].Name != channel.Name ||
		got[0].Failures != 3 || got[0].Timeouts != 1 || !got[0].LastFailureAt.Equal(now) ||
		!got[0].FirstCallAt.Equal(now.Add(-19*time.Minute)) {
		t.Fatalf("incorrect rolling incident: %+v", got)
	}
	now = now.Add(time.Minute)
	if got := alerts(); len(got) != 0 {
		t.Fatalf("expired incident: %+v", got)
	}
}

func TestBillingReviewMySQL(t *testing.T) {
	a := integrationApp(t)
	r := a.router()
	ticket := token()
	a.sessions[digest(ticket)] = time.Now().Add(time.Minute)
	e := Employee{Name: "example", Enabled: true, Monthly: 100, Daily: 100}
	if err := a.db.Create(&e).Error; err != nil {
		t.Fatal(err)
	}
	calls := []Call{
		{EmployeeID: e.ID, Status: 502, RequestID: "exception", Uncertain: true, Overage: 9, Amount: 80},
		{EmployeeID: e.ID, Status: 200, RequestID: "normal"},
		{EmployeeID: e.ID, Status: 0, RequestID: "pending", Held: 3},
		{EmployeeID: e.ID, Status: 200, RequestID: "over", Overage: 3},
	}
	if err := a.db.Create(&calls).Error; err != nil {
		t.Fatal(err)
	}
	path := func(i int) string { return fmt.Sprintf("logs/%d/review", calls[i].ID) }
	post := func(i int, result string, status int) {
		t.Helper()
		loginRequest(t, r, ticket, "POST", path(i), fmt.Sprintf(`{"result":%q}`, result), status)
	}
	get := func(p string) []byte { t.Helper(); return loginRequest(t, r, ticket, "GET", p, "", 200) }
	loginRequest(t, r, "invalid", "GET", "attention", "", 401)
	loginRequest(t, r, "invalid", "POST", path(0), `{"result":"matched"}`, 401)
	post(0, "note", 400)
	post(0, "reopen", 409)
	post(1, "matched", 409)
	post(2, "no_charge", 409)
	counts := readIntegration[attentionCounts](t, get("attention"))
	if counts.Pending != 2 || counts.Warning != 1 {
		t.Fatalf("attention counts: %+v", counts)
	}
	post(0, "variance", 200)
	var event AuditEvent
	if err := a.db.Last(&event).Error; err != nil || event.Change != "variance" || event.TargetID != calls[0].ID {
		t.Fatal("review result missing from audit")
	}
	post(0, "matched", 409)
	type page struct {
		Summary UsageTotals
		Items   []logView
	}
	pending := readIntegration[page](t, get("logs?review=pending"))
	if len(pending.Items) != 1 || pending.Summary.Unreviewed != 1 || pending.Items[0].ID != calls[3].ID {
		t.Fatal("wrong review queue")
	}
	done := readIntegration[page](t, get("logs?review=done"))
	if len(done.Items) != 1 || done.Summary.Unreviewed != 0 || done.Items[0].ReviewResult != "variance" || done.Items[0].ReviewedAt == nil {
		t.Fatal("missing review result")
	}
	if summary := readIntegration[page](t, get("logs?review=all")).Summary; summary.Review != 2 || summary.Unreviewed != 1 || summary.Cost != dollars(80) || summary.OverageCost != dollars(12) {
		t.Fatal("review changed billing history")
	}
	post(0, "reopen", 200)
	var original Call
	if err := a.db.First(&original, calls[0].ID).Error; err != nil || original.ReviewResult != "" || original.ReviewedAt != nil || original.Overage != 9 || original.Amount != 80 || !original.Uncertain {
		t.Fatal("reopen must preserve call and charges")
	}
	post(0, "no_charge", 200)
	post(3, "matched", 200)
	if counts := readIntegration[attentionCounts](t, get("attention")); counts.Pending != 0 || counts.Warning != 1 {
		t.Fatalf("unexpected attention after review: %+v", counts)
	}
}

func TestPeriodComparisonMySQL(t *testing.T) {
	a := integrationApp(t)
	now := time.Date(2026, 1, 2, 13, 10, 0, 0, a.loc)
	a.db.Config.NowFunc = func() time.Time { return now }
	r := a.router()
	ticket := token()
	a.sessions[digest(ticket)] = time.Now().Add(time.Minute)
	type dashboard struct {
		Summary  UsageTotals
		Previous *UsageTotals
		From     string `json:"previous_from"`
		To       string `json:"previous_to"`
		Aligned  bool   `json:"previous_aligned"`
	}
	get := func(from, to string) dashboard {
		t.Helper()
		return readIntegration[dashboard](t, loginRequest(t, r, ticket, "GET", "dashboard?from="+from+"&to="+to+"&key_id=5&review=pending", "", 200))
	}
	d, _, _ := periods(now)
	calls := []Call{}
	add := func(at time.Time, key uint64, flag bool) {
		calls = append(calls, Call{CreatedAt: at, RequestID: token(), Status: 200, Amount: units(1), KeyID: key, Uncertain: flag})
	}
	add(d.AddDate(0, 0, -3).Add(-time.Second), 5, true)
	add(d.AddDate(0, 0, -3), 5, true)
	add(d.AddDate(0, 0, -2), 5, false)
	add(d.AddDate(0, 0, -2), 6, true)
	add(now.AddDate(0, 0, -2), 5, true)
	add(d.AddDate(0, 0, -1), 5, true)
	add(now.AddDate(0, 0, -1), 5, true)
	if err := a.db.Create(&calls).Error; err != nil {
		t.Fatal(err)
	}
	current := get("2026-01-01", "2026-01-02")
	if current.Summary.Requests != 2 || current.Previous == nil || current.Previous.Requests != 1 || current.Previous.Cost != 1 || current.Previous.Unreviewed != 1 || current.From != "2025-12-30" || current.To != "2025-12-31" || !current.Aligned {
		t.Fatalf("incorrect partial comparison: %+v", current)
	}
	empty := get("2026-01-02", "2026-01-02")
	if empty.Summary.Requests != 0 || empty.Previous == nil || empty.Previous.Requests != 1 {
		t.Fatal("empty periods still need a baseline")
	}
	full := get("2026-01-01", "2026-01-01")
	if full.Aligned || full.Previous == nil || full.Previous.Requests != 1 || full.Previous.Cost != 1 {
		t.Fatal("historical comparison should include entire prior day")
	}
	if get("2026-01-03", "2026-01-03").Previous != nil || get("1000-01-01", "1000-01-01").Previous != nil {
		t.Fatal("invalid baseline returned")
	}
}
