package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Walk from a model call to the operator's bell with a simulated upstream.
// Rejecting a request locally must neither call the provider nor change its
// authentication status. Recovery must clear only the corresponding alert.
func TestTrafficControlsEndToEndMySQL(t *testing.T) {
	a := integrationApp(t)
	a.network.running = true
	now := time.Now().In(a.loc).Truncate(time.Second)
	a.db.Config.NowFunc = func() time.Time { return now }
	r, ticket := a.router(), token()
	a.sessions[digest(ticket)] = time.Now().Add(time.Hour)
	loginRequest(t, r, ticket, "PUT", "settings/traffic", `{"rpm":2,"token_limit":23,"cost_limit":0}`, 200)
	get := func() attentionCounts {
		t.Helper()
		return readIntegration[attentionCounts](t, loginRequest(t, r, ticket, "GET", "attention", "", 200))
	}
	create := func(row any) {
		t.Helper()
		if err := a.db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	ch := Channel{AuthType: "chatgpt", ChatProfile: "test-profile", Enabled: true, Name: "chat"}
	create(&ch)
	create(&Model{Name: "public", UpstreamModel: "fixture", ChannelID: ch.ID, Enabled: true})
	e := Employee{Name: "user", Enabled: true, ChannelIDs: []uint64{ch.ID}}
	create(&e)
	key, err := createKey(a.db, e.ID, "test")
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	a.codexRequest = func(context.Context, string, string, []byte, http.Header) (*http.Response, error) {
		calls++
		if calls == 1 {
			return nativeResponse(401, "application/json", `{"error":"private-detail"}`), nil
		}
		if calls == 2 {
			return nativeResponse(429, "application/json", "{}"), nil
		}
		return nativeResponse(200, "text/event-stream", nativeEvents), nil
	}
	call := func(want int) http.Header {
		t.Helper()
		req := httptest.NewRequest("POST", "http://127.0.0.1:27831/v1/responses", strings.NewReader(nativeToolBody))
		req.RemoteAddr = "127.0.0.1:12345"
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != want || strings.Contains(rec.Body.String(), "private-detail") {
			t.Fatalf("HTTP %d, want %d", rec.Code, want)
		}
		return rec.Header()
	}
	call(502)
	if x := get(); x.Reauth != 1 || len(x.ReauthChannels) != 1 || x.ReauthChannels[0].ID != ch.ID {
		t.Fatal("final upstream 401 did not reach the bell")
	}
	call(429)
	if call(429).Get("Retry-After") != "60" || calls != 2 || get().Reauth != 1 {
		t.Fatal("rate limiting reached the provider or cleared a sign-out")
	}
	now = now.Add(time.Minute)
	call(200)
	if x := get(); x.Reauth != 0 || len(x.ReauthChannels) != 0 || len(x.UsageAlerts) != 1 || x.UsageAlerts[0].Tokens != 23 {
		t.Fatal("failed to transition from sign-out to metered usage", x)
	}
}

func TestTrafficPolicyValidation(t *testing.T) {
	for _, p := range []trafficPolicy{
		{ChatGPTConcurrency: 1},
		{ChatGPTConcurrency: 512, RPM: 100000, TokenLimit: 1_000_000_000, CostLimit: 1e6},
		{ChatGPTConcurrency: 2, CostLimit: 0.29},
	} {
		if !p.valid() {
			t.Errorf("rejected %+v", p)
		}
	}
	for _, p := range []trafficPolicy{
		{ChatGPTConcurrency: -1}, {ChatGPTConcurrency: 0}, {ChatGPTConcurrency: 513},
		{ChatGPTConcurrency: 1, RPM: -1}, {ChatGPTConcurrency: 1, RPM: 100001},
		{ChatGPTConcurrency: 1, TokenLimit: -1}, {ChatGPTConcurrency: 1, TokenLimit: 1_000_000_001},
		{ChatGPTConcurrency: 1, CostLimit: 0.001}, {ChatGPTConcurrency: 1, CostLimit: -1}, {ChatGPTConcurrency: 1, CostLimit: 1_000_001},
	} {
		if p.valid() {
			t.Errorf("accepted %+v", p)
		}
	}
}

func TestTrafficPolicyMySQL(t *testing.T) {
	a := integrationApp(t)
	if err := a.loadTrafficPolicy(); err != nil || a.defaultRPM() != 60 {
		t.Fatal("missing defaults", err)
	}
	r := a.router()
	ticket := token()
	a.sessions[digest(ticket)] = time.Now().Add(time.Hour)
	const path = "settings/traffic"
	const body = `{"chatgpt_concurrency":1,"rpm":12,"token_limit":0,"cost_limit":0.29}`
	loginRequest(t, r, "invalid", "PUT", path, body, 401)
	for _, invalid := range []string{`{}`, `{"rpm":null,"cost_limit":1,"token_limit":0}`, `{"rpm":2.5,"cost_limit":1,"token_limit":0}`, `{"rpm":0,"cost_limit":0.001,"token_limit":0}`} {
		loginRequest(t, r, ticket, "PUT", path, invalid, 400)
	}
	for _, invalid := range []string{"-1", "0", "513", "1.5"} {
		loginRequest(t, r, ticket, "PUT", path, strings.Replace(body, `"chatgpt_concurrency":1`, `"chatgpt_concurrency":`+invalid, 1), 400)
	}
	type settings struct {
		Policy trafficPolicy `json:"traffic_policy"`
	}
	read := func() trafficPolicy {
		return readIntegration[settings](t, loginRequest(t, r, ticket, "GET", "settings", "", 200)).Policy
	}
	if p := read(); p.ChatGPTConcurrency != 2 || p.RPM != 60 || p.TokenLimit != 500000 || p.CostLimit != 5 {
		t.Fatal(p)
	}
	loginRequest(t, r, ticket, "PUT", path, body, 200)
	var event AuditEvent
	if err := a.db.Last(&event).Error; err != nil || event.Resource != "settings" || event.Action != "traffic_policy" || event.Status != 200 {
		t.Fatal("missing traffic policy audit", err, event)
	}
	reloaded := &App{db: a.db}
	if err := reloaded.loadTrafficPolicy(); err != nil || reloaded.currentTrafficPolicy() != a.currentTrafficPolicy() {
		t.Fatal("policy changed across restart", err)
	}
	if p := read(); p.ChatGPTConcurrency != 1 || p.RPM != 12 || p.TokenLimit != 0 || p.CostLimit != 0.29 {
		t.Fatal(p)
	}
	loginRequest(t, r, ticket, "PUT", path, `{"rpm":0,"cost_limit":0,"token_limit":0}`, 200)
	if err := reloaded.loadTrafficPolicy(); err != nil || reloaded.defaultRPM() != 0 || read() != (trafficPolicy{ChatGPTConcurrency: 1}) {
		t.Fatal("legacy updates should disable RPM and alerts without resetting the account limit", err)
	}
	if err := a.db.Migrator().DropTable(&trafficPolicy{}); err != nil {
		t.Fatal(err)
	}
	loginRequest(t, r, ticket, "PUT", path, strings.Replace(body, `"chatgpt_concurrency":1`, `"chatgpt_concurrency":3`, 1), 500)
	if a.defaultRPM() != 0 || a.currentTrafficPolicy().ChatGPTConcurrency != 1 {
		t.Fatal("uncommitted settings became active")
	}
}

func TestChatGPTConcurrencyMigrationMySQL(t *testing.T) {
	a := integrationApp(t)
	db := a.db
	// Simulate an installation with a saved policy predating account limits.
	if err := db.Migrator().DropColumn(&trafficPolicy{}, "ChatGPTConcurrency"); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO traffic_policies (id, rpm, token_limit, cost_limit) VALUES (1, 7, 0, 0.25)").Error; err != nil {
		t.Fatal(err)
	}
	if err := migrate(db); err != nil {
		t.Fatal(err)
	}
	if err := a.loadTrafficPolicy(); err != nil {
		t.Fatal(err)
	}
	if got := a.currentTrafficPolicy(); got != (trafficPolicy{ID: 1, RPM: 7, CostLimit: 0.25, ChatGPTConcurrency: 2}) {
		t.Fatal("unexpected upgraded policy", got)
	}
}

func TestEmployeeUsageAlertsMySQL(t *testing.T) {
	a := integrationApp(t)
	now := time.Date(2026, 1, 31, 23, 59, 0, 0, a.loc)
	a.db.Config.NowFunc = func() time.Time { return now }
	a.trafficPolicy.Store(&trafficPolicy{TokenLimit: 100, CostLimit: 1})
	r := a.router()
	ticket := token()
	a.sessions[digest(ticket)] = time.Now().Add(time.Hour)
	get := func() []usageAlert {
		t.Helper()
		return readIntegration[attentionCounts](t, loginRequest(t, r, ticket, "GET", "attention", "", 200)).UsageAlerts
	}
	e := Employee{Name: "Test", Enabled: true, Lifetime: units(0.25)}
	if err := a.db.Create(&e).Error; err != nil {
		t.Fatal(err)
	}
	key := func() *Principal {
		t.Helper()
		k := EmployeeKey{EmployeeID: e.ID, Digest: digest(token()), Enabled: true}
		if err := a.db.Create(&k).Error; err != nil {
			t.Fatal(err)
		}
		return &Principal{EmployeeID: e.ID, KeyID: k.ID}
	}
	p, q := key(), key()
	route := Route{ChannelID: 1, Name: "unit"}
	begin := func(who *Principal) func(Usage) {
		t.Helper()
		finish, _, err := a.reserve(who, []Route{route}, 0, 0, token())
		if err != nil {
			t.Fatal(err)
		}
		return finish
	}
	start := now
	first := begin(p)
	now = now.Add(6 * time.Minute)
	first(Usage{Route: route, Status: 200, Input: 60, CacheRead: 55})
	if len(get()) != 0 {
		t.Fatal("cache hits counted twice")
	}
	begin(q)(Usage{Route: route, Status: 200, Output: 40})
	alerts := get()
	if len(alerts) != 1 || alerts[0].Tokens != 100 || alerts[0].PricedCost != 0 || alerts[0].EventID == 0 ||
		alerts[0].EmployeeID != e.ID || !alerts[0].FirstCallAt.Equal(start) || !alerts[0].WindowStart.Equal(now.Add(-5*time.Minute)) {
		t.Fatal("missing zero-priced multi-key alert", alerts)
	}
	firstID := alerts[0].EventID
	now = now.Add(time.Second)
	begin(p)(Usage{Route: route, Status: 200, Output: 10})
	if rows := get(); len(rows) != 1 || rows[0].EventID != firstID || rows[0].Tokens != 110 {
		t.Fatal("burst should update one alert", rows)
	}
	now = now.Add(5 * time.Minute)
	route.InputPrice = 1_000_000
	begin(q)(Usage{Route: route, Status: 200, Input: 1})
	next := get()
	if len(next) != 1 || next[0].EventID == firstID || next[0].Tokens != 1 || next[0].PricedCost != 1 {
		t.Fatal("incorrect rolling boundary, ID or pre-cap cost", next)
	}
	var bill Call
	if err := a.db.Last(&bill).Error; err != nil || bill.Amount != units(0.25) || bill.Overage != units(0.75) {
		t.Fatal("alert changed settlement", err)
	}
	now = now.Add(24 * time.Hour)
	if len(get()) != 0 {
		t.Fatal("an expired alert remained visible")
	}
	if err := a.deleteExpiredAlerts(t.Context()); err != nil {
		t.Fatal(err)
	}
	var n int64
	if err := a.db.Model(&usageAlert{}).Count(&n).Error; err != nil || n != 0 {
		t.Fatal("expiry cleanup failed", err)
	}
}

func TestAttentionReauthChannelsMySQL(t *testing.T) {
	a := integrationApp(t)
	r := a.router()
	ticket := token()
	a.sessions[digest(ticket)] = time.Now().Add(time.Hour)
	owner := uint64(21)
	channels := []Channel{
		{Name: "has-problem", ChatProfile: "hidden-profile", AuthType: "chatgpt", WindowData: `{"needs_reauth":true}`},
		{Name: "valid", ChatProfile: "good", AuthType: "chatgpt"},
		{Name: "unbound", AuthType: "chatgpt", OwnerEmployeeID: &owner},
		{Name: "api", AuthType: "api_key", Secret: "hidden-key"},
	}
	if err := a.db.Create(&channels).Error; err != nil {
		t.Fatal(err)
	}
	data := loginRequest(t, r, ticket, "GET", "attention", "", 200)
	counts := readIntegration[attentionCounts](t, data)
	if counts.Reauth != 1 || len(counts.ReauthChannels) != 1 || counts.ReauthChannels[0].Name != "has-problem" ||
		counts.ReauthChannels[0].ID != channels[0].ID || bytes.Contains(data, []byte("hidden-")) {
		t.Fatal("incorrect channel details or privacy filtering")
	}
}
