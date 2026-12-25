package main

import (
	"context"
	"log"
	"time"

	"gorm.io/gorm"
)

const (
	usageWindow = 5 * time.Minute
	alertTTL    = 24 * time.Hour
)

// One row per employee. The triggering call ID stays stable during a
// continuous burst, even as the totals and the window move forward.
type usageAlert struct {
	EmployeeID  uint64    `gorm:"primaryKey;autoIncrement:false" json:"employee_id"`
	EventID     uint64    `json:"id"`
	Employee    string    `gorm:"size:96" json:"employee"`
	Tokens      int64     `json:"tokens"`
	PricedCost  float64   `gorm:"type:decimal(20,9)" json:"priced_cost"`
	TokenLimit  int64     `json:"token_limit"`
	CostLimit   float64   `gorm:"type:decimal(9,2)" json:"cost_limit"`
	DetectedAt  time.Time `json:"detected_at"`
	WindowStart time.Time `json:"window_start"`
	WindowEnd   time.Time `gorm:"index" json:"window_end"`
	FirstCallAt time.Time `json:"first_call_at"`
}

// Summarize only committed usage. Nothing here can roll back a charge or
// cause a second upstream request. The UI need not be open for detection.
func (a *App) checkUsageAlert(record Call) {
	p := a.currentTrafficPolicy()
	if p.TokenLimit == 0 && p.CostLimit == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := a.detectUsageAlert(a.db.WithContext(ctx), record, p); err != nil {
		log.Printf("请求 %s 用量告警检查失败，已结算费用不受影响", record.RequestID)
	}
}

func (a *App) detectUsageAlert(db *gorm.DB, record Call, p trafficPolicy) error {
	end := db.NowFunc().In(a.loc).Truncate(time.Millisecond)
	start := end.Add(-usageWindow)
	var total struct {
		Tokens, Priced int64
		FirstCallAt    time.Time
	}
	// idx_employee_settled bounds this read even for long-lived accounts.
	// An ongoing stream counts at settlement, including across midnight.
	err := db.Model(&Call{}).Select(`
		LEAST(SUM(input_tokens + output_tokens), 9223372036854775807) AS tokens,
		LEAST(SUM(amount + overage), 9223372036854775807) AS priced,
		MIN(created_at) AS first_call_at`).
		Where("employee_id = ? AND settled_at > ? AND settled_at <= ? AND status <> 0",
			record.EmployeeID, start, end).
		Group("employee_id").Scan(&total).Error
	if err != nil {
		return err
	}
	if (p.TokenLimit == 0 || total.Tokens < p.TokenLimit) &&
		(p.CostLimit == 0 || total.Priced < units(p.CostLimit)) {
		return nil
	}
	alert := usageAlert{
		EmployeeID: record.EmployeeID, Employee: record.Employee, EventID: record.ID,
		DetectedAt: end, WindowStart: start, WindowEnd: end, FirstCallAt: total.FirstCallAt,
		Tokens: total.Tokens, PricedCost: dollars(total.Priced), TokenLimit: p.TokenLimit, CostLimit: p.CostLimit,
	}
	// The instance lock ensures a single writer process. Serialize only
	// above-threshold updates and never overwrite a newer sample.
	a.usageAlertMu.Lock()
	defer a.usageAlertMu.Unlock()
	var last usageAlert
	if err := db.Where("employee_id = ?", record.EmployeeID).Limit(1).Find(&last).Error; err != nil {
		return err
	}
	if last.WindowEnd.After(end) || last.WindowEnd.Equal(end) && last.Tokens >= alert.Tokens && last.PricedCost >= alert.PricedCost {
		return nil
	}
	if last.WindowEnd.After(start) {
		alert.EventID, alert.DetectedAt = last.EventID, last.DetectedAt
	}
	return db.Save(&alert).Error
}

func (a *App) deleteExpiredAlerts(ctx context.Context) error {
	return a.db.WithContext(ctx).Where("window_end <= ?", a.db.NowFunc().Add(-alertTTL)).Delete(&usageAlert{}).Error
}
