package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestEmployeeChannelInput(t *testing.T) {
	a := &App{}
	r := gin.New()
	r.POST("/admin/api/employees", a.saveEmployee)
	r.PUT("/admin/api/employees/:id", a.saveEmployee)
	for _, input := range []string{`null`, `0`, `[0]`, `[1,null]`, `[-1]`, `["1"]`, `[1.5]`, `[],"models":["m"]`} {
		body := `{"name":"employee","channel_ids":` + input + `}`
		loginRequest(t, r, "", "POST", "employees", body, 400)
		loginRequest(t, r, "", "PUT", "employees/1", body, 400)
	}
	for _, tc := range []struct {
		ids  []uint64
		want string
	}{{nil, "null"}, {[]uint64{}, "[]"}, {[]uint64{9}, "[9]"}} {
		data, err := json.Marshal(employeeView{Employee: Employee{ChannelIDs: tc.ids}})
		if err != nil {
			t.Fatal(err)
		}
		fields := readIntegration[map[string]json.RawMessage](t, data)
		if string(fields["channel_ids"]) != tc.want {
			t.Fatalf("channel_ids must be %s", tc.want)
		}
	}
}

func TestEmployeeChannelsAdminMySQL(t *testing.T) {
	a := integrationApp(t)
	r := a.router()
	ticket := token()
	a.sessions[digest(ticket)] = time.Now().Add(time.Minute)
	request := func(method, path, body string, status int) []byte {
		t.Helper()
		return loginRequest(t, r, ticket, method, path, body, status)
	}
	employees := func() []employeeView {
		t.Helper()
		return readIntegration[[]employeeView](t, request("GET", "employees", "", 200))
	}
	channels := []Channel{{Name: "one", Enabled: true}, {Name: "two"}}
	if err := a.db.Create(&channels).Error; err != nil {
		t.Fatal(err)
	}
	const old = `{"name":"old","enabled":true,"models":["model"]}`
	const none = `{"name":"none","enabled":true,"channel_ids":[]}`
	const missing = `{"name":"missing","channel_ids":[99999]}`
	ids := []uint64{channels[0].ID, channels[1].ID}
	assigned := fmt.Sprintf(`{"name":"assigned","enabled":true,"models":[],"channel_ids":[%d,%d,%d]}`, ids[1], ids[0], ids[0])
	request("POST", "employees", missing, 400)
	request("POST", "employees", old, 200)
	request("POST", "employees", none, 200)
	request("POST", "employees", assigned, 200)
	rows := employees()
	if len(rows) != 3 || !slices.Equal(rows[0].ChannelIDs, ids) || rows[1].ChannelIDs == nil || len(rows[1].ChannelIDs) != 0 ||
		rows[2].ChannelIDs != nil || !slices.Equal(rows[2].Models, []string{"model"}) {
		t.Fatal("invalid channel grants or legacy permissions after creation")
	}
	path := fmt.Sprintf("employees/%d", rows[2].ID)
	request("PUT", path, old, 200)
	request("PUT", path, assigned, 200)
	request("PUT", path, missing, 400)
	request("PUT", path, old, 409)
	request("PUT", path+"/quotas", `{"quota":3,"weekly_quota":2,"daily_quota":1,"total_quota":4}`, 200)
	row := employees()[2]
	if row.Name != "assigned" || !slices.Equal(row.ChannelIDs, ids) || len(row.Models) != 0 || row.DaySpent != 0 || row.budgets.Daily != 1 {
		t.Fatal("stale edits or quota update changed employee grants")
	}
	request("PUT", path, none, 200)
	request("PUT", path, old, 409)
	if e := employees()[2]; e.ChannelIDs == nil || len(e.ChannelIDs) != 0 || len(e.Models) != 0 {
		t.Fatal("clearing grants must not fall back to legacy permissions")
	}
	request("POST", "employees", `{"name":"unassigned","enabled":true}`, 200)
	if e := employees()[0]; e.ChannelIDs == nil || len(e.ChannelIDs) != 0 {
		t.Fatal("missing grants on new employee must default to no access")
	}
}

func TestEmployeeChannelUpgradeMySQL(t *testing.T) {
	a := integrationApp(t)
	db := a.db
	if err := db.Migrator().DropColumn(&Employee{}, "channel_ids"); err != nil {
		t.Fatal(err)
	}
	old := Employee{Name: "legacy", Models: []string{"existing"}, Enabled: true, Weekly: units(5)}
	if err := db.Omit("ChannelIDs").Create(&old).Error; err != nil {
		t.Fatal(err)
	}
	key, err := createKey(db, old.ID, "existing")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := migrate(db); err != nil {
			t.Fatal(err)
		}
		p, err := a.authorize(key)
		if err != nil || p.ChannelIDs != nil || !slices.Equal(p.Models, old.Models) {
			t.Fatal("existing key or access changed during upgrade")
		}
		var got Employee
		if err := db.First(&got, old.ID).Error; err != nil || got.Weekly != old.Weekly {
			t.Fatal("existing budget changed during upgrade")
		}
	}
}
