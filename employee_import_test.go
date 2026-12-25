package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func TestEmployeeImportInput(t *testing.T) {
	a := &App{}
	r := gin.New()
	r.POST("/admin/api/employees/import", a.importEmployees)
	for _, body := range []string{
		`{"team_id":0,"version":1,"names":["a"]}`,
		`{"team_id":1,"names":["a"]}`,
		`{"team_id":1,"version":1,"names":[]}`,
		`{"team_id":1,"version":1,"names":[` + strings.Repeat(`"a",`, 200) + `"b"]}`,
		`{"team_id":1,"version":1,"names":["a","  "]}`,
		`{"team_id":1,"version":1,"names":["a","b\tc"]}`,
		`{"team_id":1,"version":1,"names":["a","` + strings.Repeat("名", 97) + `"]}`,
		`{"team_id":1,"version":1,"names":["a"],"daily_quota":-1}`,
	} {
		loginRequest(t, r, "", "POST", "employees/import", body, 400)
	}
}

func TestEmployeeImportMySQL(t *testing.T) {
	a := integrationApp(t)
	admin, do := teamTestClient(t, a)
	now := time.Date(2026, 9, 1, 10, 0, 0, 0, a.loc)
	a.db.NowFunc = func() time.Time { return now }
	expires := now.Add(24 * time.Hour)
	teams := []Team{{Name: "A", ChannelIDs: []uint64{7}, Models: []string{"shared"}}, {Name: "B"}}
	if err := a.db.Create(&teams).Error; err != nil {
		t.Fatal(err)
	}
	team := teams[0]
	old := Employee{Name: "Pat", TeamID: teams[1].ID, Monthly: units(9)}
	if err := a.db.Create(&old).Error; err != nil {
		t.Fatal(err)
	}
	const path = "/admin/api/employees/import"
	body := integrationJSON{
		"team_id": team.ID, "version": team.Version, "names": []string{" Jo ", "  PAT", "小明", "jo"},
		"quota": 3, "weekly_quota": 2, "daily_quota": 1, "total_quota": 4, "key_expires_at": expires,
	}
	do("POST", path, body, nil, 401)
	do("POST", "/team/api/employees/import", body, admin, 404)
	resp := do("POST", path, body, admin, 200)
	type result struct {
		Created []importedEmployee
		Skipped []string
	}
	got := readIntegration[result](t, resp.Body.Bytes())
	if resp.Header().Get("Cache-Control") != "no-store" || len(got.Created) != 2 ||
		got.Created[0].Name != "Jo" || got.Created[1].Name != "小明" || !slices.Equal(got.Skipped, []string{"PAT", "jo"}) {
		t.Fatal("expected a noncacheable receipt in roster order with existing and repeated names skipped")
	}
	// A replay with a stale version must fail. Refreshing then retrying must
	// neither issue another key nor invalidate an open team editor.
	do("POST", path, body, admin, 409)
	body["version"] = team.Version + 1
	retry := do("POST", path, body, admin, 200)
	if again := readIntegration[result](t, retry.Body.Bytes()); again.Created == nil || len(again.Created) != 0 || len(again.Skipped) != 4 {
		t.Fatal("retry should skip the entire roster")
	}
	var current Team
	if err := a.db.First(&current, team.ID).Error; err != nil || current.Version != team.Version+1 {
		t.Fatal("roster version should change once per nonempty import")
	}
	directory := do("GET", "/admin/api/employees", nil, admin, 200).Body.String()
	employees := readIntegration[[]employeeView](t, []byte(directory))
	if len(employees) != 3 || employees[2].ID != old.ID || employees[2].Enabled || employees[2].TeamID != old.TeamID ||
		employees[2].budgets.Monthly != 9 || len(employees[2].Keys) != 0 {
		t.Fatal("import changed an existing disabled employee in another team")
	}
	audit := do("GET", "/admin/api/audit?resource=employee", nil, admin, 200).Body.String()
	events := readIntegration[struct{ Items []AuditEvent }](t, []byte(audit)).Items
	if len(events) != 2 {
		t.Fatal("expected one creation audit per new employee")
	}
	teamAudit := do("GET", "/admin/api/audit?resource=team&action=import_employees&result=success", nil, admin, 200)
	imports := readIntegration[struct{ Items []AuditEvent }](t, teamAudit.Body.Bytes()).Items
	if len(imports) != 2 || imports[0].TargetID != team.ID || imports[1].TargetID != team.ID {
		t.Fatal("missing import history for this team")
	}
	for _, row := range got.Created {
		e, k, err := employeeForKey(a.db, row.Key)
		if err != nil || e.ID != row.ID || e.Name != row.Name || e.TeamID != team.ID || e.TeamJoinedAt == nil ||
			!e.TeamJoinedAt.Equal(now.Add(time.Millisecond)) || e.ChannelIDs == nil || len(e.ChannelIDs) != 0 ||
			e.Daily != units(1) || e.Weekly != units(2) || e.Monthly != units(3) || e.Lifetime != units(4) ||
			k.Name != "默认 Key" || k.ExpiresAt == nil || !k.ExpiresAt.Equal(expires) {
			t.Fatal("incorrect employee, membership, budget or key")
		}
		p := Principal{TeamID: e.TeamID, ChannelIDs: e.ChannelIDs}
		if g, err := p.teamGrant(a.db); err != nil || !slices.Equal(g.ChannelIDs, team.ChannelIDs) || !slices.Equal(g.Models, team.Models) {
			t.Fatal("imported employee did not inherit team access")
		}
		if !slices.ContainsFunc(events, func(event AuditEvent) bool {
			return event.Action == "create" && event.TargetID == e.ID && event.RelatedID == k.ID && event.Status == 200
		}) || strings.Contains(audit, row.Name) || strings.Contains(audit+directory+retry.Body.String(), row.Key) {
			t.Fatal("missing audit link or sensitive data exposed after issuance")
		}
	}
	var count int64
	if err := a.db.Model(&EmployeeKey{}).Count(&count).Error; err != nil || count != 2 {
		t.Fatal("expected exactly two keys after retry")
	}
}

func TestEmployeeImportConcurrentTeamsMySQL(t *testing.T) {
	a := integrationApp(t)
	admin, _ := teamTestClient(t, a)
	r := a.router()
	teams := []Team{{Name: "A"}, {Name: "B"}}
	if err := a.db.Create(&teams).Error; err != nil {
		t.Fatal(err)
	}
	// With the same list submitted to different groups, locking either team
	// alone cannot protect the name check. Only one batch may issue keys.
	names := make([]string, 200)
	for i := range names {
		names[i] = fmt.Sprintf("member-%03d", i)
	}
	results := make(chan *httptest.ResponseRecorder, len(teams))
	for _, team := range teams {
		body, err := json.Marshal(integrationJSON{"team_id": team.ID, "version": team.Version, "names": names})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", "http://127.0.0.1/admin/api/employees/import", bytes.NewReader(body))
		req.RemoteAddr = "127.0.0.1:51312"
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(admin)
		go func() {
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			results <- w
		}()
	}
	first, second := <-results, <-results
	var issued, skipped int
	for _, w := range []*httptest.ResponseRecorder{first, second} {
		if w.Code != 200 {
			t.Fatalf("concurrent batch returned %d", w.Code)
		}
		got := readIntegration[struct {
			Created []importedEmployee
			Skipped []string
		}](t, w.Body.Bytes())
		issued += len(got.Created)
		skipped += len(got.Skipped)
	}
	if issued != len(names) || skipped != len(names) {
		t.Fatalf("issued %d, skipped %d", issued, skipped)
	}
}

func TestEmployeeImportRollbackMySQL(t *testing.T) {
	a := integrationApp(t)
	admin, do := teamTestClient(t, a)
	team := Team{Name: "group"}
	if err := a.db.Create(&team).Error; err != nil {
		t.Fatal(err)
	}
	const path = "/admin/api/employees/import"
	body := integrationJSON{"team_id": team.ID + 1, "version": team.Version, "names": []string{"one", "two"}}
	do("POST", path, body, admin, 409)
	body["team_id"], body["key_expires_at"] = team.ID, a.db.NowFunc().Add(-time.Hour)
	do("POST", path, body, admin, 400)
	delete(body, "key_expires_at")
	// Fail the second key after the first employee and key have been inserted.
	issued := 0
	if err := a.db.Callback().Create().Before("gorm:create").Register("test:fail_second_key", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*EmployeeKey); ok {
			issued++
			if issued == 2 {
				tx.AddError(errors.New("simulated key failure"))
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	resp := do("POST", path, body, admin, 500)
	if issued != 2 || strings.Contains(resp.Body.String(), "sk-yw-") {
		t.Fatal("expected failure on second key without partial receipt")
	}
	for _, model := range []any{&Employee{}, &EmployeeKey{}} {
		var count int64
		if err := a.db.Model(model).Count(&count).Error; err != nil || count != 0 {
			t.Fatalf("partial %T persisted on failed import", model)
		}
	}
	var current Team
	if err := a.db.First(&current, team.ID).Error; err != nil || current.Version != team.Version {
		t.Fatal("failed import changed roster version")
	}
}
