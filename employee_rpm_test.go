package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestEmployeeRPMInput(t *testing.T) {
	a := &App{}
	r := gin.New()
	r.POST("/admin/api/employees", a.saveEmployee)
	r.PUT("/admin/api/employees/:id", a.saveEmployee)
	for _, raw := range []string{"-1", "100001", "1.2", "true", `"20"`, "[]", "{}"} {
		body := `{"name":"employee","rpm":` + raw + "}"
		loginRequest(t, r, "", "POST", "employees", body, 400)
		loginRequest(t, r, "", "PUT", "employees/1", body, 400)
	}
	zero := 0
	for _, e := range []Employee{{RPM: &zero}, {}} {
		b, err := json.Marshal(employeeView{Employee: e})
		if err != nil {
			t.Fatal(err)
		}
		got := readIntegration[map[string]json.RawMessage](t, b)["rpm"]
		if e.RPM == nil && string(got) != "null" || e.RPM != nil && string(got) != "0" {
			t.Fatalf("ambiguous rpm field: %s", got)
		}
	}
	// An explicit zero must bypass the rolling query even when the default is positive.
	if limit, err := a.checkEmployeeRPM(nil, Employee{RPM: &zero}, time.Now()); limit != nil || err != nil {
		t.Fatal(limit, err)
	}
}

func TestEmployeeRPMRetry(t *testing.T) {
	limit := &employeeRPMError{limit: 10, retryAfter: 3}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest("POST", "/v1/messages", nil)
	setLimitRetry(c, errors.New("budget"))
	if rec.Header().Get("Retry-After") != "" {
		t.Fatal("unexpected retry on a non-rate error")
	}
	setLimitRetry(c, limit)
	relayError(c, 429, limit.Error())
	if rec.Code != 429 || rec.Header().Get("Retry-After") != "3" || !strings.Contains(rec.Body.String(), "rate_limit_error") {
		t.Fatal(rec.Code, rec.Header(), rec.Body)
	}
	const call = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"imagegen","arguments":{"prompt":"test"}}}`
	rec = mockImageMCP(t, call, nil, func(c *gin.Context, _ string, _ []byte, _ bool) ([]byte, string) {
		setLimitRetry(c, limit)
		return nil, limit.Error()
	})
	if rec.Code != 429 || rec.Header().Get("Retry-After") != "3" || !strings.Contains(rec.Body.String(), `"isError":true`) {
		t.Fatal(rec.Code, rec.Header(), rec.Body)
	}
}

func TestEmployeeRPMAdminMySQL(t *testing.T) {
	a := integrationApp(t)
	r, ticket := a.router(), token()
	a.sessions[digest(ticket)] = time.Now().Add(time.Minute)
	created := readIntegration[struct{ ID uint64 }](t, loginRequest(t, r, ticket, "POST", "employees", `{"name":"employee","rpm":100000}`, 200))
	path := fmt.Sprintf("employees/%d", created.ID)
	for _, tc := range []struct{ input, want string }{
		{"", "100000"}, {`,"rpm":0`, "0"}, {"", "0"}, {`,"rpm":null`, "null"}, {`,"rpm":1`, "1"},
	} {
		loginRequest(t, r, ticket, "PUT", path, `{"name":"employee","channel_ids":[]`+tc.input+"}", 200)
		rows := readIntegration[[]map[string]json.RawMessage](t, loginRequest(t, r, ticket, "GET", "employees", "", 200))
		if len(rows) != 1 || string(rows[0]["rpm"]) != tc.want {
			t.Fatalf("edit %q should yield %s: %s", tc.input, tc.want, rows)
		}
	}
}

func TestEmployeeRPMWindowMySQL(t *testing.T) {
	a := integrationApp(t)
	now := time.Date(2026, 3, 2, 0, 0, 15, 0, a.loc)
	a.db.NowFunc = func() time.Time { return now }
	a.trafficPolicy.Store(&trafficPolicy{RPM: 2})
	e := Employee{Name: "employee", Enabled: true}
	if err := a.db.Create(&e).Error; err != nil {
		t.Fatal(err)
	}
	key, err := createKey(a.db, e.ID, "client")
	if err != nil {
		t.Fatal(err)
	}
	p, err := a.authorize(key)
	if err != nil {
		t.Fatal(err)
	}
	// No usage or cost is required. Only the upstream 429 should occupy a slot.
	calls := []Call{
		{EmployeeID: e.ID, RequestID: "expired", CreatedAt: now.Add(-time.Minute), Status: 200},
		{EmployeeID: e.ID, RequestID: "upstream", CreatedAt: now.Add(-59500 * time.Millisecond), Status: 429, ChannelID: 2},
		{EmployeeID: e.ID, RequestID: "local", CreatedAt: now.Add(-time.Second), Status: 429},
		{EmployeeID: e.ID + 1, RequestID: "other", CreatedAt: now, Status: 200},
	}
	if err := a.db.Create(&calls).Error; err != nil {
		t.Fatal(err)
	}
	route := Route{Name: "free", ChannelID: 1}
	reserve := func(wait int) {
		t.Helper()
		done, status, err := a.reserve(p, []Route{route}, 0, 0, token())
		if wait == 0 {
			if err != nil {
				t.Fatal(err)
			}
			done(Usage{Route: route, Status: 200})
			return
		}
		var denied *employeeRPMError
		if status != 429 || done != nil || !errors.As(err, &denied) || denied.retryAfter != wait {
			t.Fatalf("want 429 retry in %d, got %d %v", wait, status, err)
		}
	}
	reserve(0)
	reserve(1)
	// A policy change applies immediately, starting from the newest admission.
	a.trafficPolicy.Store(&trafficPolicy{RPM: 1})
	reserve(60)
	a.trafficPolicy.Store(&trafficPolicy{RPM: 2})
	now = now.Add(500 * time.Millisecond)
	reserve(0)
	reserve(60)
	now = now.Add(59500 * time.Millisecond)
	reserve(0)
}

func TestEmployeeRPMConcurrentMySQL(t *testing.T) {
	a := integrationApp(t)
	const attempts = 8
	a.cfg.Concurrency = attempts
	rpm := 1
	e := Employee{Name: "employee", Enabled: true, RPM: &rpm}
	if err := a.db.Create(&e).Error; err != nil {
		t.Fatal(err)
	}
	var keys [2]*Principal
	for i := range keys {
		key, err := createKey(a.db, e.ID, fmt.Sprint(i))
		if err != nil {
			t.Fatal(err)
		}
		keys[i], err = a.authorize(key)
		if err != nil {
			t.Fatal(err)
		}
	}
	route := Route{Name: "free", ChannelID: 1}
	start := make(chan struct{})
	results := make(chan func(Usage), attempts)
	for i := range attempts {
		go func() {
			<-start
			done, status, err := a.reserve(keys[i%2], []Route{route}, 0, 0, token())
			if done == nil && (status != 429 || err == nil) {
				t.Errorf("unexpected admission result %d %v", status, err)
			}
			results <- done
		}()
	}
	close(start)
	var admitted []func(Usage)
	for range attempts {
		if done := <-results; done != nil {
			admitted = append(admitted, done)
		}
	}
	for _, done := range admitted {
		done(Usage{Route: route, Status: 200})
	}
	if len(admitted) != 1 {
		t.Fatalf("expected one admission across keys, got %d", len(admitted))
	}
}
