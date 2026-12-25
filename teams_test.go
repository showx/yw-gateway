package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

var teamTestOrigin = "http://" + testPrivateIP(1) + ":27831"

func TestTeamPortalBoundary(t *testing.T) {
	a := &App{lanBase: teamTestOrigin + "/v1"}
	r := a.router()
	for path, want := range map[string]int{"/team/": 200, "/team/api/session": 403} {
		req := httptest.NewRequest("GET", teamTestOrigin+path, nil)
		req.RemoteAddr = testPrivateIP(2) + ":50000"
		req.Header.Set("Sec-Fetch-Mode", "navigate")
		req.Header.Set("Sec-Fetch-Dest", "document")
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("cross-site navigation %s status %d want %d", path, rec.Code, want)
		}
	}
	for _, tc := range []struct {
		path, origin, forwarded string
		status                  int
	}{
		{"/team/", "", "", 200},
		{"/team/mark.svg", "", "", 200},
		{"/", "", "", 200},
		{"/index.html", "", "", 404},
		{"/admin/api/teams", "", "", 401},
		{"/team/api/session", "", "", 200},
		{"/team/api/session", "http://other.invalid", "", 403},
		{"/team/api/session", "", "127.0.0.1", 403},
		{"/team/api/traffic", "", "", 401},
		{"/team/api/logs?employee_id=1", "", "", 401},
		{"/team/api/employees", "", "", 404},
		{"/team/assets/index.html", "", "", 404},
	} {
		req := httptest.NewRequest("GET", teamTestOrigin+tc.path, nil)
		req.RemoteAddr = testPrivateIP(3) + ":50123"
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		if tc.forwarded != "" {
			req.Header.Set("Forwarded", tc.forwarded)
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != tc.status {
			t.Errorf("%s status=%d want %d", tc.path, rec.Code, tc.status)
		}
		if tc.path == "/team/" && (!strings.Contains(rec.Body.String(), "/team/assets/") || !strings.Contains(rec.Header().Get("Cache-Control"), "no-store")) {
			t.Error("portal loaded wrong entry")
		}
	}
}

func teamTestClient(t *testing.T, a *App) (*http.Cookie, func(string, string, any, *http.Cookie, int) *httptest.ResponseRecorder) {
	t.Helper()
	a.lanBase = teamTestOrigin + "/v1"
	r := a.router()
	a.sessions[digest("admin-test-session")] = time.Now().Add(time.Hour)
	admin := &http.Cookie{Name: cookie, Value: "admin-test-session"}
	do := func(method, path string, payload any, session *http.Cookie, want int) *httptest.ResponseRecorder {
		t.Helper()
		data, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		base, addr := "http://127.0.0.1:27831", "127.0.0.1:51111"
		if strings.HasPrefix(path, "/team/") {
			base, addr = teamTestOrigin, testPrivateIP(4)+":52222"
		}
		req := httptest.NewRequest(method, base+path, strings.NewReader(string(data)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", base)
		req.RemoteAddr = addr
		if session != nil {
			req.AddCookie(session)
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != want {
			var e struct{ Error string }
			_ = json.Unmarshal(rec.Body.Bytes(), &e)
			t.Fatalf("%s %s status=%d want=%d %s", method, path, rec.Code, want, e.Error)
		}
		return rec
	}
	return admin, do
}

func TestTeamManagementLifecycle(t *testing.T) {
	a := integrationApp(t)
	admin, do := teamTestClient(t, a)
	type data = map[string]any
	const teams = "/admin/api/teams"
	const leads = "/admin/api/leaders"
	const api = "/team/api/"
	for _, name := range []string{"A", "B"} {
		if err := a.db.Create(&Employee{Name: name, Department: "Original", Enabled: true, ChannelIDs: []uint64{42}, Monthly: scale}).Error; err != nil {
			t.Fatal(err)
		}
	}
	do("GET", teams, nil, nil, 401)
	do("POST", teams, data{"name": "A", "member_ids": []int{1}}, admin, 200)
	do("POST", teams, data{"name": "B", "member_ids": []int{1, 2}}, admin, 409)
	do("POST", teams, data{"name": "B", "member_ids": []int{2}}, admin, 200)
	do("POST", teams, data{"name": "A", "member_ids": []int{}}, admin, 409)
	do("PUT", teams+"/1", data{"name": "A", "version": 1, "member_ids": []int{1, 1}}, admin, 400)
	do("PUT", teams+"/1", data{"name": "A", "version": 1, "member_ids": []int{1, 9999}}, admin, 409)
	do("PUT", teams+"/1", data{"name": "A", "version": 2, "member_ids": []int{}}, admin, 409)
	var before, after Employee
	if err := a.db.First(&before, 1).Error; err != nil || before.TeamID != 1 || before.TeamJoinedAt == nil {
		t.Fatal("membership not saved")
	}
	do("PUT", teams+"/1", data{"name": "A1", "version": 1, "member_ids": []int{1}}, admin, 200)
	if err := a.db.First(&after, 1).Error; err != nil || after.TeamJoinedAt == nil || !after.TeamJoinedAt.Equal(*before.TeamJoinedAt) || after.Department != "Original" || after.Monthly != scale || len(after.ChannelIDs) != 1 || after.ChannelIDs[0] != 42 {
		t.Fatal("lost employee state")
	}
	do("DELETE", teams+"/1", data{"version": 2}, admin, 409)
	body := data{"name": "Leader", "username": "team.lead", "enabled": true, "team_ids": []int{1}, "can_view_cost": false, "can_view_logs": false}
	receipt := do("POST", leads, body, admin, 200)
	var result struct{ Password string }
	if err := json.Unmarshal(receipt.Body.Bytes(), &result); err != nil || len(result.Password) < 16 {
		t.Fatal("missing generated password")
	}
	directory := do("GET", teams, nil, admin, 200).Body.String()
	if strings.Contains(directory, "password") || strings.Contains(directory, result.Password) || strings.Contains(directory, "channel_ids") || !strings.Contains(directory, teamTestOrigin+"/#dashboard") {
		t.Fatal("unsafe directory")
	}
	login := func(password string, change bool) *http.Cookie {
		t.Helper()
		rec := do("POST", api+"login", data{"username": "team.lead", "password": password}, nil, 200)
		cs := rec.Result().Cookies()
		if len(cs) != 1 || cs[0].Name != teamCookieName || !cs[0].HttpOnly || cs[0].SameSite != http.SameSiteStrictMode || cs[0].Path != "/team/api" {
			t.Fatal("wrong portal cookie")
		}
		if strings.Contains(rec.Body.String(), `"must_change":true`) != change {
			t.Fatal("wrong change requirement")
		}
		if change && strings.Contains(rec.Body.String(), "A1") {
			t.Fatal("exposed team before password change")
		}
		return cs[0]
	}
	tmp := login(result.Password, true)
	do("GET", api+"traffic", nil, tmp, 401)
	do("GET", api+"traffic", nil, admin, 401)
	do("GET", teams, nil, tmp, 401)
	const changed = "safe passphrase 123"
	do("POST", api+"password", data{"old_password": result.Password, "password": changed}, tmp, 200)
	do("GET", api+"traffic", nil, tmp, 401)
	current := login(changed, false)
	do("GET", api+"traffic", nil, current, 200)
	do("GET", api+"logs?employee_id=1", nil, current, 403)
	body["version"] = 2
	body["can_view_logs"] = true
	do("PUT", leads+"/1", body, admin, 200)
	do("PUT", leads+"/1", body, admin, 409)
	do("GET", api+"traffic", nil, current, 401)
	current = login(changed, false)
	do("GET", api+"logs?employee_id=1", nil, current, 200)
	do("GET", api+"logs?employee_id=2", nil, current, 403)
	do("PUT", teams+"/1", data{"name": "A1", "version": 2, "member_ids": []int{}}, admin, 200)
	do("GET", api+"logs?employee_id=1", nil, current, 403)
	do("DELETE", teams+"/1", data{"version": 3}, admin, 409)
	reset := do("POST", leads+"/1/reset-password", data{"version": 3}, admin, 200)
	do("GET", api+"traffic", nil, current, 401)
	do("POST", api+"login", data{"username": "team.lead", "password": changed}, nil, 401)
	var fresh struct{ Password string }
	if json.Unmarshal(reset.Body.Bytes(), &fresh) != nil || fresh.Password == "" || fresh.Password == result.Password {
		t.Fatal("unsafe reset")
	}
	current = login(fresh.Password, true)
	do("POST", api+"logout", data{}, current, 200)
	do("GET", api+"traffic", nil, current, 401)
	if err := a.db.Model(&TeamLeader{}).Where("id=1").Update("temporary_until", time.Now().Add(-time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	do("POST", api+"login", data{"username": "team.lead", "password": fresh.Password}, nil, 401)
	body["version"] = 4
	body["team_ids"] = []int{}
	do("PUT", leads+"/1", body, admin, 400)
	body["enabled"] = false
	do("PUT", leads+"/1", body, admin, 200)
	do("DELETE", teams+"/1", data{"version": 3}, admin, 200)
	audit := do("GET", "/admin/api/audit?resource=leader", nil, admin, 200).Body.String()
	if strings.Contains(audit, result.Password) || strings.Contains(audit, fresh.Password) || !strings.Contains(audit, `"action":"reset"`) || !strings.Contains(audit, `"action":"password"`) {
		t.Fatal("missing audit event or leaked password")
	}
}
