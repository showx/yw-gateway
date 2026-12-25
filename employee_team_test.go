package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestEmployeeTeamEditsMySQL(t *testing.T) {
	a := integrationApp(t)
	admin, do := teamTestClient(t, a)
	now := time.Date(2026, 9, 1, 10, 0, 0, 0, a.loc)
	a.db.NowFunc = func() time.Time { return now }
	groups := []Team{{Name: "A"}, {Name: "B"}}
	if err := a.db.Create(&groups).Error; err != nil {
		t.Fatal(err)
	}
	first, second := groups[0].ID, groups[1].ID
	const employees = "/admin/api/employees"
	body := integrationJSON{"name": "member", "enabled": true, "team_id": first, "channel_ids": []uint64{}}
	created := readIntegration[struct{ ID uint64 }](t, do("POST", employees, body, admin, 200).Body.Bytes())
	path := fmt.Sprintf("%s/%d", employees, created.ID)
	verify := func(teamID uint64, joined time.Time, v1, v2 uint64) {
		t.Helper()
		var current Employee
		if err := a.db.First(&current, created.ID).Error; err != nil || current.TeamID != teamID ||
			(joined.IsZero() != (current.TeamJoinedAt == nil)) || current.TeamJoinedAt != nil && !joined.Equal(*current.TeamJoinedAt) {
			t.Fatalf("unexpected membership: team %d, joined %v, err %v", current.TeamID, current.TeamJoinedAt, err)
		}
		var teams []Team
		if err := a.db.Order("id").Find(&teams).Error; err != nil || len(teams) != 2 || teams[0].Version != v1 || teams[1].Version != v2 {
			t.Fatalf("incorrect roster versions: %+v %v", teams, err)
		}
	}
	joined := now.Add(time.Millisecond)
	verify(first, joined, 2, 1)
	do("PUT", fmt.Sprintf("/admin/api/teams/%d", first), integrationJSON{"name": "A", "version": 1, "member_ids": []uint64{}}, admin, 409)
	now = now.Add(time.Hour)
	body["expected_team_id"] = first
	do("PUT", path, body, admin, 200)
	// Older editors may still send text. It cannot change real membership.
	do("PUT", path, integrationJSON{"name": "member", "enabled": true, "department": "B", "channel_ids": []uint64{}}, admin, 200)
	verify(first, joined, 2, 1)
	body["team_id"] = uint64(999)
	do("PUT", path, body, admin, 409)
	body["team_id"] = second
	body["channel_ids"] = []uint64{1234}
	do("PUT", path, body, admin, 400)
	verify(first, joined, 2, 1)
	body["channel_ids"] = []uint64{}
	do("PUT", path, body, admin, 200)
	verify(second, now.Add(time.Millisecond), 3, 2)
	list := do("GET", employees, nil, admin, 200).Body.String()
	if !strings.Contains(list, `"team_name":"B"`) || strings.Contains(list, "department") {
		t.Fatal("employee directory must only show the current team")
	}
	body["team_id"] = 0
	do("PUT", path, body, admin, 409)
	delete(body, "expected_team_id")
	do("PUT", path, body, admin, 400)
	verify(second, now.Add(time.Millisecond), 3, 2)
	body["expected_team_id"] = second
	do("PUT", path, body, admin, 200)
	verify(0, time.Time{}, 3, 3)
}
