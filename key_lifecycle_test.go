package main

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestKeyLifecycleMySQL(t *testing.T) {
	a := integrationApp(t)
	r := a.router()
	ticket := token()
	a.sessions[digest(ticket)] = time.Now().Add(time.Minute)
	call := func(method, path, body string, status int) []byte {
		t.Helper()
		return loginRequest(t, r, ticket, method, path, body, status)
	}
	deadline := a.db.NowFunc().Add(time.Hour).Truncate(time.Second)
	call("POST", "employees", `{"name":"x","key_expires_at":"2000-01-01T00:00:00Z"}`, 400)
	created := readIntegration[struct {
		ID  uint64
		Key string
	}](t, call("POST", "employees", fmt.Sprintf(`{"name":"Example","enabled":true,"key_expires_at":%q}`, deadline.UTC().Format(time.RFC3339)), 200))
	p, err := a.authorize(created.Key)
	if err != nil || p.EmployeeID != created.ID {
		t.Fatal("initial authorization failed")
	}
	path := fmt.Sprintf("keys/%d", p.KeyID)
	for _, bad := range []string{`{}`, `{"grace_hours":5}`, `{"grace_hours":0,"expires_at":"invalid"}`} {
		call("POST", path+"/rotate", bad, 400)
	}
	loginRequest(t, r, "invalid", "POST", path+"/rotate", `{"grace_hours":24}`, 401)
	type response struct {
		code int
		data []byte
	}
	out := make(chan response, 2)
	for range 2 {
		go func() {
			req := httptest.NewRequest("POST", "http://127.0.0.1:27831/admin/api/"+path+"/rotate", strings.NewReader(`{"grace_hours":24}`))
			req.RemoteAddr = "127.0.0.1:12345"
			req.Header.Set("Content-Type", "application/json")
			req.AddCookie(&http.Cookie{Name: cookie, Value: ticket})
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			out <- response{w.Code, w.Body.Bytes()}
		}()
	}
	first, second := <-out, <-out
	if first.code != 200 {
		first, second = second, first
	}
	if first.code != 200 || second.code != 409 {
		t.Fatalf("expected one replacement, got %d and %d", first.code, second.code)
	}
	next := readIntegration[struct {
		ID  uint64
		Key string
	}](t, first.data)
	if _, err := a.authorize(next.Key); err != nil {
		t.Fatal("new key invalid")
	}
	if _, err := a.authorize(created.Key); err != nil {
		t.Fatal("handover rejected old key")
	}
	var keys []EmployeeKey
	if err := a.db.Order("id").Find(&keys).Error; err != nil || len(keys) != 2 || keys[0].ReplacedBy == nil || *keys[0].ReplacedBy != next.ID {
		t.Fatal("rotation chain invalid")
	}
	for _, k := range keys {
		if k.ExpiresAt == nil || !k.ExpiresAt.Equal(deadline) {
			t.Fatal("rotation must preserve original expiry without extension")
		}
	}
	for _, endpoint := range []string{"employees", "audit"} {
		result := call("GET", endpoint, "", 200)
		for _, secret := range []string{created.Key, next.Key, digest(next.Key)} {
			if bytes.Contains(result, []byte(secret)) {
				t.Fatal("key material exposed")
			}
		}
	}
	counts := readIntegration[attentionCounts](t, call("GET", "attention", "", 200))
	if counts.Expiring != 1 {
		t.Fatal("retiring key must not trigger renewal")
	}
	call("PUT", path, `{"expires_at":null}`, 409)
	call("PUT", path, `{"enabled":false}`, 200)
	call("PUT", path, `{"enabled":true}`, 409)
	if _, err := a.authorize(created.Key); err == nil {
		t.Fatal("retired key still usable")
	}
	replacement := fmt.Sprintf("keys/%d", next.ID)
	call("PUT", replacement, `{"expires_at":null}`, 200)
	if err := a.db.First(&EmployeeKey{}, "id = ? AND expires_at IS NULL", next.ID).Error; err != nil {
		t.Fatal("renewal unavailable")
	}
	last := readIntegration[struct {
		ID  uint64
		Key string
	}](t, call("POST", replacement+"/rotate", `{"grace_hours":0}`, 200))
	if _, err := a.authorize(next.Key); err == nil {
		t.Fatal("immediate rotation left source enabled")
	}
	p, err = a.authorize(last.Key)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.db.Model(&EmployeeKey{}).Where("id = ?", last.ID).Update("expires_at", a.db.NowFunc().Add(-time.Second)).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := a.authorize(last.Key); err == nil {
		t.Fatal("expired key authenticated")
	}
	if _, status, err := a.reserve(p, []Route{{Name: "model"}}, 5, 5, "expired"); err == nil || status != 403 {
		t.Fatal("reservation allowed stale authorization")
	}
	call("POST", fmt.Sprintf("keys/%d/rotate", last.ID), `{"grace_hours":0}`, 409)
	if stats := readIntegration[struct {
		Active int `json:"active_keys"`
	}](t, call("GET", "dashboard", "", 200)); stats.Active != 0 {
		t.Fatal("expired key counted as active")
	}
	call("POST", fmt.Sprintf("employees/%d/keys", p.EmployeeID), fmt.Sprintf(`{"name":"x","expires_at":%q}`, deadline.Format(time.RFC3339)), 200)
}

func TestKeyLifecycleMigrationMySQL(t *testing.T) {
	a := integrationApp(t)
	m := a.db.Migrator()
	for _, col := range []string{"ExpiresAt", "ReplacedBy"} {
		if err := m.DropColumn(&EmployeeKey{}, col); err != nil {
			t.Fatal(err)
		}
	}
	e := Employee{Enabled: true, Name: "example"}
	if err := a.db.Create(&e).Error; err != nil {
		t.Fatal(err)
	}
	plain := "sk-yw-" + token()
	if err := a.db.Exec("INSERT INTO employee_keys (employee_id, name, digest, enabled) VALUES (?, ?, ?, 1)", e.ID, "legacy", digest(plain)).Error; err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := migrate(a.db); err != nil {
			t.Fatal(err)
		}
		if _, err := a.authorize(plain); err != nil {
			t.Fatal("existing key lost authorization")
		}
		var k EmployeeKey
		if err := a.db.First(&k).Error; err != nil || k.ExpiresAt != nil || k.ReplacedBy != nil {
			t.Fatal("unexpected lifetime change")
		}
	}
}
