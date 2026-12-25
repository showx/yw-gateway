package main

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func TestReportFiltersRejectAmbiguousQuery(t *testing.T) {
	a := &App{db: closedTestDatabase(t), loc: time.UTC}
	for _, query := range []string{
		"employee_id=&employee_id=2",
		"status=success&status=error",
		"model=%ZZ&status=success",
		"model=%FF",
		"from=2026-02-01;to=2026-02-10",
	} {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest("GET", "/admin/api/logs/export?"+query, nil)
		if q := a.filteredCalls(c); q != nil {
			sql := q.Session(&gorm.Session{DryRun: true}).Find(&[]Call{}).Statement.SQL.String()
			t.Errorf("ambiguous filter %q would run %s", query, sql)
		} else if rec.Code != 400 {
			t.Errorf("%q: expected 400, got %d", query, rec.Code)
		}
	}
}

func TestReportFiltersAllowValidLinks(t *testing.T) {
	a := &App{db: closedTestDatabase(t), loc: time.UTC}
	for _, query := range []string{
		"", "page=2&size=20&from=2026-02-01&to=2026-02-10&employee_id=2",
		"channel_id=0&channel=%E6%97%A7%3B%26%25&model=vendor%2Fchat",
		"channel_id=0&channel_empty=1&dimension=employees&sort=tokens",
	} {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest("GET", "/admin/api/logs?"+query, nil)
		if a.filteredCalls(c) == nil || rec.Code != 200 {
			t.Errorf("valid report link %q was rejected: %s", query, rec.Body)
		}
	}
}
