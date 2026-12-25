package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// Route fixtures intentionally pass sensitive-looking data on every surface.
// The audit record may only contain server-defined labels and numeric metadata.
func TestAuditAllowlist(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	const marker = "private-sentinel"
	for _, tc := range []struct {
		method, path, id string
		status           int
		resource, action string
		target, related  uint64
	}{
		{"POST", "employees", "", 200, "employee", "create", 5, 13},
		{"POST", "employees", "", 409, "employee", "create", 0, 0},
		{"POST", "employees/:id/keys", "7", 200, "key", "issue", 23, 7},
		{"POST", "keys/:id/rotate", "9", 200, "key", "rotate", 23, 9},
		{"POST", "keys/:id/rotate", "9", 409, "key", "rotate", 0, 9},
		{"PUT", "keys/:id", "008", 200, "key", "update", 8, 0},
		{"DELETE", "windows/:id", "sub-46", 404, "monitor", "unbind", 46, 0},
		{"DELETE", "channels/:id", marker, 400, "channel", "delete", 0, 0},
		{"DELETE", "channels/:id", "18446744073709551616", 400, "channel", "delete", 0, 0},
		{"POST", "logs/:id/review", "85", 200, "log", "review", 85, 0},
		{"GET", "logs/export", "", 200, "log", "export", 0, 0},
		{"POST", "password", "", 401, "admin", "password", 0, 0},
		{"POST", "login", "", 401, "", "", 0, 0},
		{"POST", "oauth/chatgpt/resume", "", 200, "", "", 0, 0},
		{"DELETE", "oauth/chatgpt/:id", marker, 200, "", "", 0, 0},
		{"GET", "audit", "", 200, "", "", 0, 0},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			var events []AuditEvent
			r := gin.New()
			r.Use(func(c *gin.Context) { recordAudit(c, func(e AuditEvent) { events = append(events, e) }) })
			path := "/admin/api/" + tc.path
			r.Handle(tc.method, path, func(c *gin.Context) {
				if tc.resource == "key" {
					auditTarget(c, 23)
				}
				if tc.resource == "employee" {
					auditTarget(c, 5)
					auditRelated(c, 13)
				}
				c.Set("audit.change", marker)
				c.String(tc.status, marker)
			})
			url := strings.Replace(path, ":id", tc.id, 1) + "?code=" + marker
			req := httptest.NewRequest(tc.method, url, strings.NewReader(marker))
			req.Header.Set("Authorization", marker)
			req.AddCookie(&http.Cookie{Name: "auth", Value: marker})
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != tc.status || w.Body.String() != marker {
				t.Fatal("response altered")
			}
			if tc.resource == "" {
				if len(events) != 0 {
					t.Fatal("unexpected audit")
				}
				return
			}
			if len(events) != 1 {
				t.Fatal("missing or duplicate event")
			}
			e := events[0]
			if e.Action != tc.action || e.Resource != tc.resource || e.TargetID != tc.target || e.RelatedID != tc.related || e.Status != tc.status {
				t.Fatal("incorrect audit metadata")
			}
			data, err := json.Marshal(e)
			if err != nil || bytes.Contains(data, []byte(marker)) {
				t.Fatal("sensitive data recorded")
			}
		})
	}
}

func TestAuditEmployeeBatch(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	changed := []uint64{3, 17}
	for _, tc := range []struct {
		change  string
		status  int
		ids     []uint64
		want    string
		targets []uint64
	}{
		{"quotas", 200, changed, "quotas", changed},
		{"rpm", 200, changed, "rpm", changed},
		{"enable", 200, changed, "enable", changed},
		{"disable", 200, changed, "disable", changed},
		{"private-sentinel", 200, changed, "", changed},
		{"quotas", 200, nil, "quotas", []uint64{0}},
		{"quotas", 409, changed, "", []uint64{0}},
	} {
		t.Run(tc.change+"-"+strconv.Itoa(tc.status), func(t *testing.T) {
			var events []AuditEvent
			r := gin.New()
			r.Use(func(c *gin.Context) {
				recordAudit(c, func(e AuditEvent) { events = append(events, auditEvents(c, e)...) })
			})
			const path = "/admin/api/employees/batch"
			r.POST(path, func(c *gin.Context) {
				c.Set("audit.batch", tc.ids)
				c.Set("audit.change", tc.change)
				c.Status(tc.status)
			})
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest("POST", path, nil))
			if w.Code != tc.status || len(events) != len(tc.targets) {
				t.Fatalf("status %d, events %+v", w.Code, events)
			}
			for i, e := range events {
				if e.Resource != "employee" || e.Action != "batch_update" || e.Change != tc.want ||
					e.Status != tc.status || e.TargetID != tc.targets[i] || e.RelatedID != 0 {
					t.Fatalf("unexpected batch audit %+v", e)
				}
			}
		})
	}
}

func TestAuditPanicPreservesRecovery(t *testing.T) {
	r := gin.New()
	var event AuditEvent
	r.Use(func(c *gin.Context) {
		defer func() {
			if recover() != nil {
				c.AbortWithStatus(500)
			}
		}()
		recordAudit(c, func(e AuditEvent) { event = e })
	})
	r.POST("/admin/api/models", func(c *gin.Context) { panic("handler failed") })
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("POST", "/admin/api/models", nil))
	if w.Code != 500 || event.Status != 500 || event.Resource != "model" {
		t.Fatal("panic reported as success")
	}
}

func TestAuditAdminHistory(t *testing.T) {
	a := integrationApp(t)
	r := a.router()
	ticket := token()
	a.sessions[digest(ticket)] = time.Now().Add(time.Minute)
	loginRequest(t, r, "invalid", "GET", "audit", "", 401)
	loginRequest(t, r, "invalid", "POST", "employees", "{}", 401)
	// Calls rejected before admin authentication do not enter the audit stream.
	created := readIntegration[struct {
		ID  uint64
		Key string
	}](t, loginRequest(t, r, ticket, "POST", "employees", `{"name":"private-employee","enabled":true}`, 200))
	loginRequest(t, r, ticket, "POST", "employees", "{}", 400)
	type history struct {
		Total, Success, Failed int
		Items                  []AuditEvent
	}
	query := func(s string) history {
		data := loginRequest(t, r, ticket, "GET", "audit?"+s, "", 200)
		for _, secret := range []string{"private-employee", created.Key, ticket} {
			if secret == "" || bytes.Contains(data, []byte(secret)) {
				t.Fatal("unsafe history response")
			}
		}
		return readIntegration[history](t, data)
	}
	p := query("size=1&page=2")
	if p.Total != 2 || p.Success != 1 || p.Failed != 1 || len(p.Items) != 1 || p.Items[0].TargetID != created.ID || created.ID == 0 {
		t.Fatal("incorrect history or order")
	}
	defaultID := p.Items[0].RelatedID
	if defaultID == 0 {
		t.Fatal("missing employee's default Key")
	}
	day := p.Items[0].CreatedAt.In(a.loc).Format(time.DateOnly)
	p = query("resource=employee&action=create&result=success&from=" + day + "&to=" + day + "&target_id=" + strconv.FormatUint(created.ID, 10))
	if p.Total != 1 || p.Success != 1 || p.Failed != 0 {
		t.Fatal("incorrect filter")
	}
	p = query("result=failed")
	if p.Total != 1 || p.Success != 1 || p.Failed != 1 || len(p.Items) != 1 || p.Items[0].Status != 400 {
		t.Fatalf("incorrect failed tab, expected 1 result and 1 success/1 failure across tabs, got %+v", p)
	}
	for _, s := range []string{"resource=bad", "resource=key&action=import", "target_id=-7", "result=ok", "from=2026-01-02&to=2026-01-01"} {
		loginRequest(t, r, ticket, "GET", "audit?"+s, "", 400)
	}

	// The same number can identify both an employee and a Key. Trace a Key
	// across creation and replacement without including unrelated changes.
	old := strconv.FormatUint(defaultID, 10)
	next := readIntegration[struct{ ID uint64 }](t, loginRequest(t, r, ticket, "POST", "keys/"+old+"/rotate", `{"grace_hours":0}`, 200))
	p = query("resource=key&target_id=" + old)
	if p.Total != 2 || len(p.Items) != 2 || p.Items[0].Action != "rotate" || p.Items[0].TargetID != next.ID || p.Items[1].Action != "create" {
		t.Fatalf("incomplete history of old Key: %+v", p)
	}
	p = query("resource=employee&target_id=" + strconv.FormatUint(created.ID, 10))
	if p.Total != 1 || len(p.Items) != 1 || p.Items[0].Resource != "employee" {
		t.Fatal("employee ID confused with Key ID")
	}
}
