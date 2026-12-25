package main

import (
	"database/sql"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func closedTestDatabase(t *testing.T) *gorm.DB {
	t.Helper()
	// A closed pool fails both standalone queries and transaction startup
	// without connecting to a local or external database.
	pool, err := sql.Open("mysql", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: pool, SkipInitializeWithVersion: true}),
		&gorm.Config{DisableAutomaticPing: true, Logger: logger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func TestPortalDatabaseOutage(t *testing.T) {
	a := &App{db: closedTestDatabase(t), loc: time.UTC, failures: []time.Time{time.Now()}}
	// Exercise the handlers without performing a separate audit write.
	router := gin.New()
	router.POST("/admin/api/login", a.auth)
	router.POST("/admin/api/password", a.auth)
	router.POST("/team/api/password", a.changeTeamPassword)
	router.GET("/team/api/traffic", a.teamTraffic)
	router.GET("/team/api/logs", a.teamLogs)
	for _, tt := range []struct{ method, path string }{
		{"POST", "/admin/api/login"}, {"POST", "/admin/api/password"}, {"POST", "/team/api/password"},
		{"GET", "/team/api/traffic"}, {"GET", "/team/api/logs?employee_id=1"},
	} {
		req := httptest.NewRequest(tt.method, tt.path, strings.NewReader(`{"old_password":"old","password":"new-password-for-test"}`))
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()
		router.ServeHTTP(resp, req)
		if resp.Code != 503 || strings.Contains(resp.Body.String(), "database is closed") || len(resp.Result().Cookies()) != 0 {
			t.Errorf("%s: expected a sanitized service error without cookie changes, got %d %s", tt.path, resp.Code, resp.Body)
		}
	}
	if len(a.failures) != 1 {
		t.Errorf("an outage must not consume or clear failed login attempts, got %d", len(a.failures))
	}
}

func TestEmployeeKeyDatabaseOutage(t *testing.T) {
	a := &App{db: closedTestDatabase(t), cfg: Config{Port: 27831}}
	router := a.router()
	key := "sk-yw-" + token()
	for _, tt := range []struct{ method, path string }{
		{"GET", "/v1/models"}, {"POST", "/v1/messages"}, {"POST", "/v1/responses"},
		{"GET", "/v1/usage/me"}, {"GET", "/v1/usage/personal"},
		{"POST", "/v1/mcp?model=public"}, {"GET", "/authorize/api/account"},
	} {
		req := httptest.NewRequest(tt.method, "http://127.0.0.1:27831"+tt.path, nil)
		req.RemoteAddr = "127.0.0.1:10101"
		req.Header.Set("Authorization", "Bearer "+key)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		body := rec.Body.String()
		if rec.Code != 503 || rec.Header().Get("WWW-Authenticate") != "" ||
			strings.Contains(body, key) || strings.Contains(body, "database is closed") ||
			strings.HasPrefix(tt.path, "/v1/") && !strings.Contains(body, `"type":"api_error"`) {
			t.Errorf("%s: expected a sanitized service error, got %d %s", tt.path, rec.Code, body)
		}
	}
}

func TestEmployeeKeySecondLookupFailureMySQL(t *testing.T) {
	a := integrationApp(t)
	employee := Employee{Name: "outage", Enabled: true}
	if err := a.db.Create(&employee).Error; err != nil {
		t.Fatal(err)
	}
	key, err := createKey(a.db, employee.ID, "test")
	if err != nil {
		t.Fatal(err)
	}
	// Let the key lookup succeed, then fail the employee lookup inside the
	// read-only snapshot. This must not look like a disabled employee.
	if err := a.db.Callback().Query().Before("gorm:query").Register("test:lookup_error", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*Employee); ok {
			tx.AddError(errors.New("simulated database outage"))
		}
	}); err != nil {
		t.Fatal(err)
	}
	h := a.router()
	for _, tt := range []struct {
		key  string
		want int
	}{{key, 503}, {"sk-yw-" + token(), 401}} {
		req := httptest.NewRequest("GET", "http://127.0.0.1:27831/v1/usage/me", nil)
		req.RemoteAddr = "127.0.0.1:10101"
		req.Header.Set("Authorization", "Bearer "+tt.key)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tt.want || strings.Contains(rec.Body.String(), "simulated") {
			t.Fatalf("expected %d, got %d %s", tt.want, rec.Code, rec.Body)
		}
	}
}
