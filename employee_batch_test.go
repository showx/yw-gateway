package main

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestEmployeeBatchInput(t *testing.T) {
	a := &App{}
	loginRequest(t, a.router(), "invalid", "POST", "employees/batch", "{}", 401)
	r := gin.New()
	r.POST("/admin/api/employees/batch", a.batchEmployees)
	const member = `{"id":1,"revision":"snapshot"}`
	const start = `{"employees":[` + member + `],`
	for _, body := range []string{
		`{"employees":[],"enabled":true}`,
		`{"employees":[{"id":0,"revision":"old"}],"enabled":true}`,
		`{"employees":[{"id":1}],"enabled":true}`,
		`{"employees":[{"id":1,"revision":"old","enabled":true}],"rpm":0}`,
		`{"employees":[` + member + "," + member + `],"enabled":true}`,
		`{"employees":[` + strings.Repeat(member+",", 200) + member + `],"rpm":40}`,
		start + `"channel_ids":[]}`,
		start + `"enabled":null}`,
		start + `"enabled":"true"}`,
		start + `"enabled":true,"rpm":null}`,
		start + `"enabled":false}{}`,
		start + `"rpm":-1}`,
		start + `"rpm":1.5}`,
		start + `"rpm":100001}`,
		start + `"quotas":{}}`,
		start + `"quotas":{"quota":null}}`,
		start + `"quotas":{"monthly":{"mode":"set","value":1}}}`,
		start + `"quotas":{"quota":{"mode":"set"}}}`,
		start + `"quotas":{"quota":{"mode":"set","value":null}}}`,
		start + `"quotas":{"quota":{"mode":"set","value":"0"}}}`,
		start + `"quotas":{"quota":{"mode":"set","value":-1}}}`,
		start + `"quotas":{"quota":{"mode":"set","value":1.0000000001}}}`,
		start + `"quotas":{"quota":{"mode":"set","value":100000000.000000001}}}`,
		start + `"quotas":{"quota":{"mode":"add","value":0}}}`,
		start + `"quotas":{"quota":{"mode":"subtract","value":0}}}`,
		start + `"quotas":{"quota":{"mode":"unknown","value":1}}}`,
	} {
		loginRequest(t, r, "", "POST", "employees/batch", body, 400)
	}
}

func TestEmployeeBatchAmount(t *testing.T) {
	var edit employeeBatchEdit
	body := readIntegration[map[string]json.RawMessage](t, []byte(`{"employees":[],"quotas":{
		"daily_quota":{"mode":"set","value":0},
		"weekly_quota":{"mode":"subtract","value":1.001},
		"quota":{"mode":"add","value":1e-9},
		"total_quota":{"mode":"set","value":99999999.999999999}}}`))
	if err := edit.parse(body); err != nil {
		t.Fatal(err)
	}
	e := Employee{Daily: scale, Weekly: 2 * scale, Monthly: maxBatchQuota - 1}
	changes, err := edit.changes(e)
	want := map[string]any{"daily": int64(0), "weekly": int64(999000000), "monthly": int64(maxBatchQuota), "lifetime": int64(maxBatchQuota - 1)}
	if err != nil || !reflect.DeepEqual(changes, want) {
		t.Fatalf("unexpected changes: %v, %v", changes, err)
	}
	for _, row := range []Employee{{Weekly: units(1.001)}, {Weekly: scale}, {Monthly: maxBatchQuota}} {
		if _, err := edit.changes(row); err != errBatchRange {
			t.Fatal("relative change must not remove or exceed a limit")
		}
	}
	changes, err = edit.changes(Employee{Lifetime: maxBatchQuota - 1})
	if err != nil || len(changes) != 0 {
		t.Fatal("relative changes must skip unlimited periods, unchanged limits must be skipped")
	}
}

func TestEmployeeBatchRevision(t *testing.T) {
	zero := 0
	e := Employee{ID: 1, Monthly: maxBatchQuota}
	base := budgetSummary(e, totals{}).Revision
	if base == "" || budgetSummary(e, totals{Monthly: scale}).Revision != base {
		t.Fatal("usage must not invalidate an open editor")
	}
	for _, change := range []func(*Employee){
		func(e *Employee) { e.Monthly-- },
		func(e *Employee) { e.TeamID++ },
		func(e *Employee) { e.Enabled = true },
		func(e *Employee) { e.Name = "other" },
		func(e *Employee) { e.RPM = &zero },
		func(e *Employee) { e.ChannelIDs = []uint64{} },
	} {
		edited := e
		change(&edited)
		if employeeEditRevision(edited) == base {
			t.Fatal("changed settings must invalidate a stale editor")
		}
	}
}

func TestEmployeeBatchMySQL(t *testing.T) {
	a := integrationApp(t)
	admin, do := teamTestClient(t, a)
	const list = "/admin/api/employees"
	const path = list + "/batch"
	rpm := 12
	rows := []Employee{
		{Name: "A", TeamID: 5, Enabled: true, RPM: &rpm, ChannelIDs: []uint64{7}, Daily: units(3), Monthly: units(9)},
		{Name: "B", Models: []string{"legacy"}, Daily: units(2)},
		{Name: "C", Enabled: true, Monthly: scale},
	}
	if err := a.db.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}
	reload := func() []Employee {
		t.Helper()
		var current []Employee
		if err := a.db.Order("id").Find(&current).Error; err != nil || len(current) != len(rows) {
			t.Fatalf("unable to read employees: %v", err)
		}
		return current
	}
	targets := func() []employeeBatchTarget {
		t.Helper()
		all := readIntegration[[]employeeBatchTarget](t, do("GET", list, nil, admin, 200).Body.Bytes())
		traffic := do("GET", "/admin/api/employee-traffic", nil, admin, 200)
		report := readIntegration[struct{ Items []employeeBatchTarget }](t, traffic.Body.Bytes())
		if len(all) != 3 || !slices.Equal(all, report.Items) || all[1].Revision == "" || all[2].Revision == "" {
			t.Fatal("both lists must provide the same current revision")
		}
		return all[1:] // B, A in reverse ID order
	}
	original := targets()
	before := reload()
	body := integrationJSON{"employees": original, "quotas": integrationJSON{"daily_quota": integrationJSON{"mode": "subtract", "value": 2}}}
	do("POST", path, body, nil, 401)
	do("POST", "/team/api/employees/batch", body, admin, 404)
	do("POST", path, body, admin, 400) // B would hit zero after updating A.
	if !reflect.DeepEqual(before, reload()) {
		t.Fatal("a rejected deduction must roll back the entire batch")
	}
	body["quotas"] = integrationJSON{"quota": integrationJSON{"mode": "add", "value": 1.25}}
	invalid := slices.Clone(original)
	invalid[0].Revision = "stale"
	body["employees"] = invalid
	do("POST", path, body, admin, 409)
	invalid[0].ID = 99999
	do("POST", path, body, admin, 409)
	if !reflect.DeepEqual(before, reload()) {
		t.Fatal("a stale or missing employee must reject all updates")
	}
	apply := func(body integrationJSON, n int) {
		t.Helper()
		got := readIntegration[struct {
			OK      bool
			Updated int
		}](t, do("POST", path, body, admin, 200).Body.Bytes())
		if !got.OK || got.Updated != n {
			t.Fatalf("expected %d updates, got %+v", n, got)
		}
	}
	body["employees"] = original
	apply(body, 1)
	do("POST", path, body, admin, 409) // No double-credit on replay.
	firstPath := fmt.Sprintf("%s/%d", list, rows[0].ID)
	single := integrationJSON{"revision": original[1].Revision, "name": "A", "daily_quota": 3, "weekly_quota": 0, "quota": 9, "total_quota": 0}
	do("PUT", firstPath+"/quotas", single, admin, 409)
	single["channel_ids"] = []uint64{7}
	do("PUT", firstPath, single, admin, 409)
	before[0].Monthly = units(10.25)
	if !reflect.DeepEqual(before, reload()) {
		t.Fatal("partial quota edit changed unselected employees, unrelated fields or an unlimited quota")
	}
	auditPath := fmt.Sprintf("/admin/api/audit?resource=employee&action=batch_update&target_id=%d", rows[0].ID)
	audit := do("GET", auditPath, nil, admin, 200)
	events := readIntegration[struct{ Items []AuditEvent }](t, audit.Body.Bytes()).Items
	if len(events) != 1 || events[0].Change != "quotas" || events[0].Status != 200 {
		t.Fatal("missing per-employee audit for committed changes")
	}
	apply(integrationJSON{"employees": targets(), "rpm": 0}, 2)
	if current := reload(); current[0].RPM == nil || *current[0].RPM != 0 || current[1].RPM == nil || *current[1].RPM != 0 {
		t.Fatal("explicit zero must override the global limit")
	}
	apply(integrationJSON{"employees": targets(), "rpm": nil}, 2)
	apply(integrationJSON{"employees": targets(), "enabled": false}, 1)
	apply(integrationJSON{"employees": targets(), "enabled": false}, 0)
	apply(integrationJSON{"employees": targets(), "enabled": true}, 2)
	before[0].RPM, before[1].Enabled = nil, true
	if !reflect.DeepEqual(before, reload()) {
		t.Fatal("RPM and status changes must preserve grants and budgets")
	}
}
