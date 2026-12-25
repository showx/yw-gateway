package main

import (
	"fmt"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestTeamChannelEligibility(t *testing.T) {
	api := map[uint64]bool{1: true, 2: true}
	for _, tc := range []struct {
		personal []uint64
		want     bool
	}{
		{nil, false}, {[]uint64{}, true}, {[]uint64{1, 2}, true},
		{[]uint64{3}, false}, {[]uint64{1, 3}, false},
	} {
		if got := canInherit(tc.personal, api); got != tc.want {
			t.Errorf("canInherit(%#v) = %t, want %t", tc.personal, got, tc.want)
		}
	}
}

func TestTeamChannelUpgradeMySQL(t *testing.T) {
	db := testDatabase(t)
	for _, field := range []string{"channel_ids", "models"} {
		if err := db.Migrator().DropColumn(&Team{}, field); err != nil {
			t.Fatal(err)
		}
	}
	old := Team{Name: "existing", Description: "before", Version: 7}
	if err := db.Omit("ChannelIDs", "Models").Create(&old).Error; err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := migrate(db); err != nil {
			t.Fatal(err)
		}
		var got Team
		if err := db.First(&got, old.ID).Error; err != nil || got.Name != old.Name || got.Description != old.Description ||
			got.Version != old.Version || len(got.ChannelIDs) != 0 || len(got.Models) != 0 {
			t.Fatalf("migration changed existing group: %+v, %v", got, err)
		}
	}
}

func TestTeamChannelRoutesMySQL(t *testing.T) {
	a := integrationApp(t)
	admin, do := teamTestClient(t, a)
	router := a.router()
	create := func(row any) {
		t.Helper()
		if err := a.db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	group := Channel{Name: "group", AuthType: "chatgpt", ChatProfile: "group-profile", Priority: 100, Enabled: true}
	api := Channel{Name: "api", Secret: a.seal("api"), Enabled: true}
	create(&group)
	create(&api)
	ownerID := uint64(42)
	private := Channel{Name: "private", OwnerEmployeeID: &ownerID, AuthType: "chatgpt", ChatProfile: "private-profile", Enabled: true}
	create(&private)
	create(&[]Model{
		{ChannelID: group.ID, Name: "group", Enabled: true, InputPrice: 1, OutputPrice: 1},
		{ChannelID: group.ID, Name: "shared", Enabled: true, InputPrice: 1, OutputPrice: 1},
		{ChannelID: group.ID, Name: "extra", Enabled: true},
		{ChannelID: group.ID, Name: "inactive"},
		{ChannelID: api.ID, Name: "shared", Enabled: true},
		{ChannelID: api.ID, Name: "api-only", Enabled: true},
		{ChannelID: private.ID, Name: "private", Enabled: true},
	})
	employees := []Employee{
		{Name: "empty", Enabled: true, ChannelIDs: []uint64{}},
		{Name: "api", Enabled: true, ChannelIDs: []uint64{api.ID}},
		{Name: "explicit", Enabled: true, ChannelIDs: []uint64{private.ID}, ID: ownerID},
		{Name: "legacy", Enabled: true, Models: []string{"api-only"}},
		{Name: "missing", Enabled: true, ChannelIDs: []uint64{9999}},
	}
	var members []uint64
	keys := map[string]string{}
	for i := range employees {
		e := &employees[i]
		create(e)
		key, err := createKey(a.db, e.ID, "client")
		if err != nil {
			t.Fatal(err)
		}
		members = append(members, e.ID)
		keys[e.Name] = key
	}

	const teams = "/admin/api/teams"
	var teamPath string
	save := func(version int, channels []uint64, models []string, status int) {
		t.Helper()
		body := integrationJSON{"name": "team", "member_ids": members, "version": version}
		if channels != nil {
			body["channel_ids"], body["models"] = channels, models
		}
		if version > 0 {
			do("PUT", teamPath, body, admin, status)
			return
		}
		response := do("POST", teams, body, admin, status)
		if status == 200 {
			teamPath = fmt.Sprintf("%s/%d", teams, readIntegration[Team](t, response.Body.Bytes()).ID)
		}
	}
	for _, invalid := range []uint64{0, 9999, api.ID, private.ID} {
		save(0, []uint64{invalid}, []string{}, 400)
	}
	channels, models := []uint64{group.ID}, []string{"group", "shared"}
	save(0, channels, []string{"api-only"}, 400)
	save(0, channels, models, 200)
	save(1, channels, nil, 400) // Null must not remove the team's model restriction.
	save(1, nil, nil, 200)      // A membership-only editor must preserve the defaults.
	directory := readIntegration[struct {
		Teams     []Team
		Employees []teamMember
	}](t, do("GET", teams, nil, admin, 200).Body.Bytes())
	if len(directory.Teams) != 1 || !slices.Equal(directory.Teams[0].ChannelIDs, channels) ||
		!slices.Equal(directory.Teams[0].Models, models) || len(directory.Employees) != len(employees) {
		t.Fatal("team directory lost the group grant or members")
	}
	for _, row := range directory.Employees {
		if row.CanInherit != (row.ID == employees[0].ID || row.ID == employees[1].ID) {
			t.Fatalf("incorrect inheritance for employee %d", row.ID)
		}
	}
	rows := readIntegration[[]Employee](t, do("GET", "/admin/api/employees", nil, admin, 200).Body.Bytes())
	if len(rows) != len(employees) {
		t.Fatal("employee list is incomplete")
	}
	for _, row := range rows {
		e := employees[slices.Index(members, row.ID)]
		if !slices.Equal(row.TeamChannelIDs, channels) || !slices.Equal(row.TeamModels, models) ||
			!slices.Equal(row.ChannelIDs, e.ChannelIDs) || (row.ChannelIDs == nil) != (e.ChannelIDs == nil) {
			t.Fatalf("employee %d has lost or mixed grants", row.ID)
		}
	}

	get := func(user, path string, forwarded bool) []byte {
		t.Helper()
		req := httptest.NewRequest("GET", teamTestOrigin+"/v1/"+path, nil)
		req.RemoteAddr = testPrivateIP(2) + ":45001"
		req.Header.Set("Authorization", "Bearer "+keys[user])
		if forwarded {
			req.Header.Set("X-Forwarded-For", testPrivateIP(3))
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatalf("%s for %s returned %d", path, user, w.Code)
		}
		return w.Body.Bytes()
	}
	list := func(user string, want ...string) {
		t.Helper()
		res := readIntegration[struct{ Data []struct{ ID string } }](t, get(user, "models", false))
		var got []string
		for _, model := range res.Data {
			got = append(got, model.ID)
		}
		slices.Sort(got)
		if res.Data == nil || !slices.Equal(got, want) {
			t.Fatalf("%s models = %v, want %v", user, got, want)
		}
	}
	list("empty", "group", "shared")
	list("api", "api-only", "group", "shared")
	list("explicit", "private")
	list("legacy", "api-only")
	list("missing")
	if err := a.db.Model(&private).Update("enabled", false).Error; err != nil {
		t.Fatal(err)
	}
	list("explicit")
	if len(readIntegration[struct{ Data []any }](t, get("empty", "models", true)).Data) != 0 {
		t.Fatal("forwarded request exposed inherited ChatGPT models")
	}
	if readIntegration[struct{ Pricing string }](t, get("empty", "usage/personal", false)).Pricing != "priced" {
		t.Fatal("personal pricing must exclude the ungranted free model")
	}
	p, err := a.authorize(keys["api"])
	if err != nil {
		t.Fatal(err)
	}
	if routes, err := a.routes(p, "shared"); err != nil || len(routes) == 0 || routes[0].ChannelID != api.ID {
		t.Fatalf("higher group priority overrode personal channel: %v", err)
	}
	routes, err := a.routes(p, "group")
	if err != nil || len(routes) != 1 || routes[0].ChannelID != group.ID || !routes[0].ChatLAN {
		t.Fatalf("missing inherited route: %v", err)
	}
	finish, _, err := a.reserve(p, routes, 1, 1, token())
	if err != nil {
		t.Fatal(err)
	}
	finish(Usage{Route: routes[0], Status: 200})
	rejected := func() {
		t.Helper()
		if done, status, err := a.reserve(p, routes, 1, 1, token()); done != nil || err == nil || status != 403 {
			t.Fatalf("revoked inherited route was admitted: %d, %v", status, err)
		}
	}
	profile := group.ChatProfile
	if err := a.db.Model(&group).Update("chat_profile", "replacement").Error; err != nil {
		t.Fatal(err)
	}
	rejected()
	if err := a.db.Model(&group).Update("chat_profile", profile).Error; err != nil {
		t.Fatal(err)
	}
	save(2, channels, []string{"shared"}, 200)
	rejected()
	list("api", "api-only", "shared")
	save(3, channels, []string{}, 200)
	list("empty", "extra", "group", "shared")
	members = slices.Delete(members, 1, 2)
	save(4, nil, nil, 200)
	rejected()
	list("api", "api-only", "shared")
	// A channel converted to an API key must lose its team-wide grant.
	if err := a.db.Model(&group).Update("auth_type", "api_key").Error; err != nil {
		t.Fatal(err)
	}
	list("empty")
	if err := a.db.Model(&group).Update("auth_type", "chatgpt").Error; err != nil {
		t.Fatal(err)
	}
	save(5, []uint64{}, []string{}, 200)
	list("empty")
}
