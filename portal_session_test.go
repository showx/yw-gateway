package main

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestPortalSessionsAcrossRestartMySQL(t *testing.T) {
	a := integrationApp(t)
	_, do := teamTestClient(t, a)
	restart := func() {
		t.Helper()
		a = newApp(a.db, a.cfg, a.loc, a.box)
		t.Cleanup(a.client.CloseIdleConnections)
		if err := a.loadPortalSessions(); err != nil {
			t.Fatal(err)
		}
		_, do = teamTestClient(t, a)
	}
	const (
		console = "/admin/api/"
		team    = "/team/api/"
		user    = "reports.user"
	)
	type data = integrationJSON
	login := func(username, password string) *http.Cookie {
		t.Helper()
		rec := do("POST", console+"login", data{"username": username, "password": password}, nil, 200)
		cs := rec.Result().Cookies()
		if len(cs) != 1 || cs[0].MaxAge != 7*24*60*60 {
			t.Fatalf("expected a seven-day session for %s", username)
		}
		return cs[0]
	}
	check := func(portal string, ticket *http.Cookie, valid bool) {
		t.Helper()
		rec := do("GET", portal+"session", nil, ticket, 200)
		if readIntegration[data](t, rec.Body.Bytes())["authenticated"] != valid {
			t.Fatalf("%s session: expected authenticated=%t", portal, valid)
		}
		path, status := console+"settings", 200
		if portal == team {
			path = team + "traffic"
		}
		if !valid {
			status = 401
		}
		do("GET", path, nil, ticket, status)
	}

	rootPassword, teamPassword := token(), token()
	setup := do("POST", console+"setup", data{"password": rootPassword}, nil, 200).Result().Cookies()[0]
	root := login("admin", rootPassword)
	account := data{"username": user, "name": "Reports", "role": "admin", "enabled": true}
	receipt := readIntegration[struct {
		ID       uint64
		Password string
	}](t, do("POST", console+"leaders", account, root, 200).Body.Bytes())
	tmp := do("POST", team+"login", data{"username": user, "password": receipt.Password}, nil, 200).Result().Cookies()[0]
	do("POST", team+"password", data{"old_password": receipt.Password, "password": teamPassword}, tmp, 200)
	reporter := login(user, teamPassword)

	restart()
	check(console, root, true)
	check(console, setup, true)
	check(team, reporter, true)
	check(team, tmp, false)
	// Rename valid cookies to exercise server-side portal isolation.
	check(console, &http.Cookie{Name: cookie, Value: reporter.Value}, false)
	check(team, &http.Cookie{Name: teamCookieName, Value: root.Value}, false)

	do("POST", console+"logout", data{}, setup, 200)
	do("POST", team+"logout", data{}, reporter, 200)
	restart()
	check(console, setup, false)
	check(team, reporter, false)
	check(console, root, true)

	otherDevice := login("admin", rootPassword)
	reporter = login(user, teamPassword)
	newTeamPassword := token()
	do("POST", team+"password", data{"old_password": teamPassword, "password": newTeamPassword}, reporter, 200)
	restart()
	check(team, reporter, false)
	check(console, otherDevice, true)

	reporter = login(user, newTeamPassword)
	created := do("POST", console+"teams", data{"name": "A", "member_ids": []int{}}, root, 200)
	group := readIntegration[Team](t, created.Body.Bytes())
	account["version"], account["role"] = 3, "leader"
	account["team_ids"], account["can_view_cost"], account["can_view_logs"] = []uint64{group.ID}, false, false
	do("PUT", fmt.Sprintf("%sleaders/%d", console, receipt.ID), account, root, 200)
	restart()
	check(team, reporter, false)
	reporter = login(user, newTeamPassword)

	do("POST", console+"password", data{"old_password": rootPassword, "password": token()}, root, 200)
	restart()
	check(console, root, false)
	check(console, otherDevice, false)
	check(team, reporter, true)
}

func TestPortalSessionLifetimeMySQL(t *testing.T) {
	a := integrationApp(t)
	_, do := teamTestClient(t, a)
	const (
		api     = "/admin/api/"
		setting = api + "settings/session"
	)
	body := integrationJSON{"password": token()}
	root := do("POST", api+"setup", body, nil, 200).Result().Cookies()[0]
	if root.MaxAge != 7*24*3600 {
		t.Fatal("setup did not issue the default session lifetime")
	}
	for _, bad := range []any{nil, -1, 0, 0.5, "7", 721} {
		do("PUT", setting, integrationJSON{"session_hours": bad}, root, 400)
	}
	if a.loginHours() != 168 {
		t.Fatal("invalid setting changed the default")
	}
	do("PUT", setting, integrationJSON{"session_hours": 1}, nil, 401)
	for _, valid := range []int{720, 1} {
		response := do("PUT", setting, integrationJSON{"session_hours": valid}, root, 200)
		if readIntegration[sessionSetting](t, response.Body.Bytes()).SessionHours != valid {
			t.Fatal("missing saved lifetime in response")
		}
	}
	audit := do("GET", api+"audit?resource=settings&action=session_lifetime&result=success", nil, root, 200)
	if readIntegration[integrationJSON](t, audit.Body.Bytes())["total"] != float64(2) {
		t.Fatal("settings updates not audited")
	}
	short := do("POST", api+"login", body, nil, 200).Result().Cookies()[0]
	if short.MaxAge != 3600 {
		t.Fatal("new cookie ignored the setting")
	}
	var row portalSession
	if err := a.db.Where("id = ?", digest(short.Value)).Take(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.Portal != cookie || strings.Contains(fmt.Sprint(row), short.Value) || time.Until(row.ExpiresAt) < 59*time.Minute || time.Until(row.ExpiresAt) > time.Hour+time.Second {
		t.Fatal("bad stored credential or expiration")
	}
	// Simulate a session that expires during downtime and a separate one
	// that has a week left. A restart cannot renew or shorten either one.
	if err := a.db.Model(&row).Update("expires_at", a.db.NowFunc().Add(-time.Second)).Error; err != nil {
		t.Fatal(err)
	}
	restarted := newApp(a.db, a.cfg, a.loc, a.box)
	t.Cleanup(restarted.client.CloseIdleConnections)
	if err := restarted.loadPortalSessions(); err != nil {
		t.Fatal(err)
	}
	_, do = teamTestClient(t, restarted)
	do("GET", api+"settings", nil, short, 401)
	settings := do("GET", api+"settings", nil, root, 200)
	if readIntegration[sessionSetting](t, settings.Body.Bytes()).SessionHours != 1 || time.Until(restarted.sessions[digest(root.Value)]) < 6*24*time.Hour {
		t.Fatal("saved setting or existing deadline changed across restart")
	}
	rotated := do("POST", api+"login", body, root, 200).Result().Cookies()[0]
	if rotated.MaxAge != 3600 || rotated.Value == root.Value {
		t.Fatal("new login must rotate the cookie with the saved lifetime")
	}
	if err := restarted.loadPortalSessions(); err != nil {
		t.Fatal(err)
	}
	do("GET", api+"settings", nil, root, 401)
	do("GET", api+"settings", nil, rotated, 200)
}

func TestPortalLogoutFailsClosedOnDatabaseError(t *testing.T) {
	a := newApp(closedTestDatabase(t), Config{Port: 27831}, time.UTC, nil)
	t.Cleanup(a.client.CloseIdleConnections)
	root, do := teamTestClient(t, a)
	team := &http.Cookie{Name: teamCookieName, Value: token()}
	a.teamAuth.sessions = map[string]teamSessionEntry{digest(team.Value): {1, 1, time.Now().Add(time.Hour)}}
	for path, ticket := range map[string]*http.Cookie{"/admin/api/": root, "/team/api/": team} {
		for _, op := range []string{"session", "logout"} {
			method := "GET"
			if op == "logout" {
				method = "POST"
			}
			rec := do(method, path+op, integrationJSON{}, ticket, 503)
			if len(rec.Result().Cookies()) > 0 || strings.Contains(rec.Body.String(), "database is closed") {
				t.Fatal("outage must not change cookies or expose internal errors")
			}
		}
	}
	if len(a.sessions) != 1 || len(a.teamAuth.sessions) != 1 {
		t.Fatal("failed logout must not desynchronize the session indexes")
	}
}
