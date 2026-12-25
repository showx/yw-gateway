package main

import (
	"gorm.io/gorm"
	"os"
	"testing"
	"time"
)

func testDatabase(t *testing.T) *gorm.DB {
	t.Helper()
	if os.Getenv("YW_TEST_MYSQL") != "1" {
		t.Skip("Set YW_TEST_MYSQL=1 after scripts/testdb.ps1")
	}
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	db, err := openDatabase(loc, &gorm.Config{}, ".private/test-mysql.json")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { raw.Close() })
	var name, user string
	if err := db.Raw("SELECT DATABASE(),CURRENT_USER()").Row().Scan(&name, &user); err != nil || name != "yw_gateway_test" {
		t.Fatal("Refusing to reset non-test database")
	}
	for _, m := range []any{&portalSession{}, &sessionSetting{}, &channelQuotaSetting{}, &usageAlert{}, &trafficPolicy{}, &chatGPTOutputSetting{}, &relaySetting{}, &transcriptRecord{}, &transcriptSetting{}, &TeamLeader{}, &Team{}, &AuditEvent{}, &WindowMonitor{}, &Call{}, &Model{}, &Channel{}, &EmployeeKey{}, &Employee{}, &Admin{}} {
		if err := db.Migrator().DropTable(m); err != nil {
			t.Fatal(err)
		}
	}
	if err := migrate(db); err != nil {
		t.Fatal(err)
	}
	return db
}
func TestPeriodsAndPricing(t *testing.T) {
	day, w, m := periods(time.Date(2026, 1, 1, 2, 3, 4, 0, time.UTC))
	if day.Day() != 1 || w.Day() != 29 || w.Weekday() != time.Monday || m.Month() != 1 {
		t.Fatal(day, w, m)
	}
	if charge(Route{InputPrice: 0.5, OutputPrice: 2.5}, 1000, 42) != 605000 {
		t.Fatal("incorrect price")
	}
}
