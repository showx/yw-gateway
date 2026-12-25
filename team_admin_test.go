package main

import (
	"bytes"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestTeamRoleScope(t *testing.T) {
	for _, tc := range []struct {
		role              string
		ids               []uint64
		scope, logs, cost bool
	}{
		{"", []uint64{1}, false, false, false},
		{"superadmin", []uint64{1}, false, false, false},
		{"leader", nil, false, false, false},
		{"leader", []uint64{2}, true, true, true},
		{"admin", []uint64{2}, false, false, false},
		{"admin", []uint64{}, true, false, true},
	} {
		l := TeamLeader{Role: tc.role, TeamIDs: tc.ids, CanViewCost: true, CanViewLogs: true}
		if l.hasScope() != tc.scope || (l.hasScope() && l.canReadLogs()) != tc.logs || (l.hasScope() && l.canReadCost()) != tc.cost {
			t.Fatalf("wrong reporting permissions for %q with groups %v", tc.role, tc.ids)
		}
	}
}

func TestTeamRoleMigration(t *testing.T) {
	db := testDatabase(t)
	// Reproduce the old account schema in the isolated test database.
	old := TeamLeader{Name: "original", Username: "original", TeamIDs: []uint64{2}, Enabled: true, CanViewLogs: true}
	if err := db.Create(&old).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Migrator().DropColumn(&TeamLeader{}, "Role"); err != nil {
		t.Fatal(err)
	}
	if err := migrate(db); err != nil {
		t.Fatal(err)
	}
	var l TeamLeader
	if err := db.First(&l, old.ID).Error; err != nil {
		t.Fatal(err)
	}
	if l.Role != "leader" || !l.canReadLogs() || l.canReadCost() || len(l.TeamIDs) != 1 || l.TeamIDs[0] != 2 {
		t.Fatal("migration changed pre-existing leader permissions")
	}
}

func TestTeamAdministrator(t *testing.T) {
	a := integrationApp(t)
	root, do := teamTestClient(t, a)
	type data = map[string]any
	const (
		accounts = "/admin/api/leaders"
		groups   = "/admin/api/teams"
		portal   = "/team/api/"
		traffic  = portal + "traffic"
		logs     = portal + "logs?employee_id=1"
	)
	body := data{"username": "reports.user", "name": "Reports", "role": "admin", "enabled": true,
		"can_view_cost": true, "can_view_logs": false, "team_ids": []int{}}
	invalid := data{"role": "superadmin", "username": "admin", "can_view_logs": true, "can_view_cost": false, "team_ids": []int{1}}
	for field, value := range invalid {
		original := body[field]
		body[field] = value
		do("POST", accounts, body, root, 400)
		body[field] = original
	}
	receipt := readIntegration[struct {
		ID       uint64
		Password string
	}](t, do("POST", accounts, body, root, 200).Body.Bytes())
	path := fmt.Sprintf("%s/%d", accounts, receipt.ID)
	login := func(password string, change bool) *http.Cookie {
		t.Helper()
		r := do("POST", portal+"login", data{"username": body["username"], "password": password}, nil, 200)
		session := readIntegration[TeamLeader](t, r.Body.Bytes())
		if session.Role != body["role"] || session.MustChange != change || change && (session.CanViewCost || session.CanViewLogs) {
			t.Fatal("wrong role or permissions during sign-in")
		}
		return r.Result().Cookies()[0]
	}
	tmp := login(receipt.Password, true)
	do("GET", traffic, nil, tmp, 401)
	const password = "reporting-only test passphrase"
	do("POST", portal+"password", data{"old_password": receipt.Password, "password": password}, tmp, 200)
	current := login(password, false)
	assertScope := func(count int) {
		t.Helper()
		r := do("GET", portal+"session", nil, current, 200)
		session := readIntegration[struct {
			Role  string
			Teams []Team
			Cost  bool `json:"can_view_cost"`
			Logs  bool `json:"can_view_logs"`
		}](t, r.Body.Bytes())
		if session.Role != "admin" || session.Teams == nil || len(session.Teams) != count || !session.Cost || session.Logs {
			t.Fatal("incorrect admin session permissions or team count")
		}
	}
	assertScope(0)
	do("GET", traffic, nil, current, 200)
	for _, name := range []string{"one", "two", "private-marker"} {
		if err := a.db.Create(&Employee{Name: name, Enabled: true}).Error; err != nil {
			t.Fatal(err)
		}
	}
	for i, name := range []string{"first", "second"} {
		do("POST", groups, data{"name": name, "member_ids": []int{i + 1}}, root, 200)
	}
	do("POST", groups, data{"name": "empty", "member_ids": []int{}}, root, 200)
	assertScope(3)
	do("DELETE", groups+"/3", data{"version": 1}, root, 200)
	assertScope(2)

	var members []Employee
	if err := a.db.Order("id").Find(&members).Error; err != nil {
		t.Fatal(err)
	}
	now := a.db.NowFunc().Add(-time.Hour)
	joined := now.Add(-time.Minute)
	if err := a.db.Model(&Employee{}).Where("team_id > 0").Update("team_joined_at", joined).Error; err != nil {
		t.Fatal(err)
	}
	for _, e := range members {
		for _, at := range []time.Time{joined.Add(-time.Second), now} {
			call := Call{RequestID: token(), CreatedAt: at, EmployeeID: e.ID, Status: 200, Amount: units(0.25),
				Model: "private-marker", Error: "private-marker", Channel: "private-marker", KeyName: "private-marker"}
			if err := a.db.Create(&call).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	checkReport := func(filter string, want int) {
		t.Helper()
		r := do("GET", traffic+"?period=total"+filter, nil, current, 200)
		report := readIntegration[struct {
			Items []struct {
				Requests int
				Cost     float64
			}
		}](t, r.Body.Bytes())
		if len(report.Items) != want || strings.Contains(r.Body.String(), "private-marker") {
			t.Fatal("wrong membership or leaked private fields")
		}
		for _, item := range report.Items {
			if item.Requests != 1 || item.Cost != 0.25 {
				t.Fatal("admin included a pre-join call or lost cost")
			}
		}
	}
	checkReport("", 2)
	checkReport("&team_id=2", 1)
	do("GET", traffic+"?team_id=99999", nil, current, 403)
	do("GET", traffic+"?role=admin", nil, current, 400)
	do("GET", logs, nil, current, 403)
	for _, endpoint := range []string{groups, "/admin/api/logs", "/admin/api/logs/export", "/admin/api/logs/1/transcript", "/admin/api/transcripts/settings"} {
		do("GET", endpoint, nil, current, 401)
	}
	do("POST", accounts, body, current, 401)
	do("PUT", "/admin/api/transcripts/settings", data{"enabled": true}, current, 401)
	do("PUT", "/admin/api/settings/responses", data{"max_mib": 32}, current, 401)
	// Even an inconsistent stored flag must not enable per-request access.
	if err := a.db.Model(&TeamLeader{}).Where("id=?", receipt.ID).Update("can_view_logs", true).Error; err != nil {
		t.Fatal(err)
	}
	assertScope(2)
	do("GET", logs, nil, current, 403)

	body["team_ids"], body["can_view_cost"], body["version"] = []int{1}, false, 2
	delete(body, "role")
	do("PUT", path, body, root, 409)
	body["role"], body["can_view_logs"] = "leader", true
	do("PUT", path, body, root, 200)
	do("GET", traffic, nil, current, 401)
	current = login(password, false)
	if r := do("GET", traffic, nil, current, 200); bytes.Contains(r.Body.Bytes(), []byte(`"cost"`)) {
		t.Fatal("downgrade retained the previous cost permission")
	}
	do("GET", traffic+"?team_id=2", nil, current, 403)
	do("GET", logs, nil, current, 200)
	body["role"], body["team_ids"], body["can_view_logs"], body["can_view_cost"], body["version"] = "admin", []int{}, false, true, 3
	do("PUT", path, body, root, 200)
	do("GET", logs, nil, current, 401)
	current = login(password, false)
	checkReport("", 2)
	do("GET", logs, nil, current, 403)
	body["version"], body["enabled"] = 4, false
	do("PUT", path, body, root, 200)
	do("GET", traffic, nil, current, 401)
	do("POST", portal+"login", data{"username": body["username"], "password": password}, nil, 401)
	audit := do("GET", "/admin/api/audit?resource=leader", nil, root, 200).Body.String()
	if !strings.Contains(audit, "role_admin") || !strings.Contains(audit, "role_leader") || strings.Contains(audit, receipt.Password) {
		t.Fatal("role audit missing or unsafe")
	}
}
