package main

import (
	"bytes"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPersonalUSD(t *testing.T) {
	for n, want := range map[int64]string{0: "0.00", 1: "0.000000001", units(1.2): "1.20", units(10): "10.00", 10000000000000001: "10000000.000000001"} {
		got := monthlyUSD(n)
		if got["amount"] != want || got["unit"] != "usd" {
			t.Fatalf("amount %d rendered as %v", n, got)
		}
	}
}

func TestPersonalUsageMySQL(t *testing.T) {
	a := integrationApp(t)
	origin := "http://" + net.IPv4(192, 168, 1, 12).String() + ":27831"
	a.lanBase = origin + "/v1"
	r := a.router()
	now := time.Date(2026, 3, 4, 10, 5, 0, 0, a.loc)
	a.db.NowFunc = func() time.Time { return now }
	day, week, month := periods(now)
	save := func(row any) {
		t.Helper()
		if err := a.db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	ch := Channel{Name: "hidden-account", Enabled: true, AuthType: "chatgpt", ChatProfile: "private"}
	save(&ch)
	m := Model{Name: "internal-model", ChannelID: ch.ID, Enabled: true}
	save(&m)
	e := Employee{Name: "private-staff", Enabled: true, Daily: units(.45), Monthly: units(5), Lifetime: units(12), ChannelIDs: []uint64{ch.ID}}
	save(&e)
	other := Employee{Name: "second-staff", Enabled: true}
	save(&other)
	issue := func(id uint64, expiry *time.Time) (string, uint64) {
		t.Helper()
		k, kid, err := issueKey(a.db, id, "private-key", expiry)
		if err != nil {
			t.Fatal(err)
		}
		return k, kid
	}
	key, kid := issue(e.ID, nil)
	sibling, second := issue(e.ID, nil)
	expired, _ := issue(e.ID, &now)
	another, _ := issue(other.ID, nil)
	for _, d := range []time.Time{day, week, month, month.Add(-time.Second)} {
		save(&Call{EmployeeID: e.ID, KeyID: second, RequestID: token(), Status: 200, CreatedAt: d, Amount: units(.25), InputTokens: 5, OutputTokens: 3})
	}
	save(&Call{EmployeeID: e.ID, KeyID: kid, RequestID: token(), CreatedAt: now, Held: units(.25)})
	save(&Call{EmployeeID: other.ID, RequestID: token(), CreatedAt: now, Amount: units(99), Status: 200})
	ticket := token()
	a.sessions[digest(ticket)] = time.Now().Add(time.Minute)
	get := func(path, auth string, status int, headers ...string) []byte {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, origin+"/v1/usage/"+path, nil)
		req.RemoteAddr = net.IPv4(192, 168, 1, 10).String() + ":4321"
		req.AddCookie(&http.Cookie{Name: cookie, Value: ticket})
		if auth != "" {
			req.Header.Set("Authorization", "Bearer "+auth)
		}
		for i := 0; i < len(headers); i += 2 {
			req.Header.Add(headers[i], headers[i+1])
		}
		resp := httptest.NewRecorder()
		r.ServeHTTP(resp, req)
		if resp.Code != status || !strings.Contains(resp.Header().Get("Cache-Control"), "no-store") {
			t.Fatalf("status %d for %s, expected %d", resp.Code, path, status)
		}
		for _, secret := range []string{key, sibling, ch.Name, e.Name, m.Name, "private-key", other.Name, "employee_id"} {
			if bytes.Contains(resp.Body.Bytes(), []byte(secret)) {
				t.Fatal("unexpected employee or credential data")
			}
		}
		return resp.Body.Bytes()
	}
	for _, path := range []string{"me", "personal"} {
		get(path, "", 401)
		get(path, "sk-yw-"+token(), 401)
		get(path, expired, 401)
		get(path+"?employee_id=2", key, 400)
		get(path, key, 403, "Origin", "https://unrelated.test")
		get(path, key, 403, "X-Forwarded-For", net.IPv4(192, 168, 1, 5).String())
		get(path, key, 400, "X-Api-Key", key)
		get(path, key, 401, "Authorization", "Bearer "+another)
	}
	type money struct{ Amount, Unit string }
	type provider struct {
		Reached bool
		Periods []struct {
			Period  string
			Start   int64  `json:"period_start"`
			End     int64  `json:"period_end"`
			Current money  `json:"current_usage_amount"`
			Limit   *money `json:"effective_usage_limit"`
		} `json:"usage_periods"`
	}
	result := readIntegration[provider](t, get("me", key, 200))
	if result.Reached || len(result.Periods) != 1 {
		t.Fatal("expected a single monthly period")
	}
	p := result.Periods[0]
	if p.Period != "month" || p.Start != month.Unix() || p.End != month.AddDate(0, 1, 0).Unix() || p.Current != (money{"1.00", "usd"}) || p.Limit == nil || *p.Limit != (money{"5.00", "usd"}) {
		t.Fatalf("unexpected billing period: %+v", p)
	}
	unbounded := get("me", another, 200)
	if !bytes.Contains(unbounded, []byte(`"effective_usage_limit":null`)) || !bytes.Contains(unbounded, []byte(`"reached":false`)) {
		t.Fatal("unlimited must be explicit")
	}
	type report struct {
		Pricing string
		Periods []struct {
			Period           string
			Limit, Remaining *float64
			Spent, Held      float64
			Requests         int
			Input            int        `json:"input_tokens"`
			Output           int        `json:"output_tokens"`
			Reset            *time.Time `json:"reset_at"`
		}
	}
	data := get("personal", key, 200, "Origin", origin)
	if !bytes.Equal(data, get("personal", sibling, 200)) {
		t.Fatal("keys belonging to the same employee must see identical totals")
	}
	got := readIntegration[report](t, data)
	if got.Pricing != "free" || len(got.Periods) != 4 {
		t.Fatalf("unexpected pricing or periods: %+v", got)
	}
	for i, name := range []string{"day", "week", "month", "total"} {
		row := got.Periods[i]
		if row.Period != name || row.Requests != i+2 || row.Input != (i+1)*5 || row.Output != (i+1)*3 || row.Spent != float64(i+1)*.25 || row.Held != .25 {
			t.Fatalf("bad period: %+v", row)
		}
		if i == 1 {
			if row.Limit != nil || row.Remaining != nil {
				t.Fatal("weekly quota should be unlimited")
			}
		} else if row.Remaining == nil || *row.Remaining != []float64{0, 0, 4, 10.75}[i] {
			t.Fatalf("bad remaining amount for %s", name)
		}
		if (row.Reset == nil) != (i == 3) {
			t.Fatal("incorrect reset time")
		}
	}
	var calls int64
	var k EmployeeKey
	if a.db.Model(&Call{}).Count(&calls).Error != nil || calls != 6 || a.db.First(&k, kid).Error != nil || k.LastUsedAt != nil {
		t.Fatal("a read must not bill or modify usage")
	}
	update := func(row any, field string, value any) {
		t.Helper()
		if err := a.db.Model(row).Update(field, value).Error; err != nil {
			t.Fatal(err)
		}
	}
	update(&e, "monthly", units(1))
	if !readIntegration[provider](t, get("me", key, 200)).Reached {
		t.Fatal("missing exact limit signal")
	}
	for _, tc := range []struct {
		field string
		value any
		want  string
	}{{"input_price", 2, "partial"}, {"output_price", 3, "priced"}, {"enabled", false, "unavailable"}} {
		update(&m, tc.field, tc.value)
		if readIntegration[report](t, get("personal", key, 200)).Pricing != tc.want {
			t.Fatalf("expected pricing %s", tc.want)
		}
	}
	update(&k, "enabled", false)
	get("me", key, 401)
	update(&e, "enabled", false)
	get("personal", sibling, 401)
}
