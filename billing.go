package main

import (
	"errors"
	"fmt"
	"log"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (a *App) authorize(key string) (*Principal, error) {
	e, k, err := employeeForKey(a.db, key)
	if err != nil {
		return nil, err
	}
	return &Principal{EmployeeID: e.ID, KeyID: k.ID, ChannelIDs: e.ChannelIDs, Models: e.Models}, nil
}

func employeeForKey(db *gorm.DB, key string) (*Employee, *EmployeeKey, error) {
	var k EmployeeKey
	var e Employee
	invalid := errors.New("Key 无效、已过期、已停用或已撤销")
	if !strings.HasPrefix(key, "sk-yw-") || len(key) != 49 {
		return nil, nil, invalid
	}
	if db.Where("digest = ? AND enabled = ?", digest(key), true).First(&k).Error != nil || k.expired(db.NowFunc()) {
		return nil, nil, invalid
	}
	if db.Where("enabled = ?", true).First(&e, k.EmployeeID).Error != nil {
		return nil, nil, invalid
	}
	return &e, &k, nil
}

func (a *App) routes(p *Principal, model string) ([]Route, error) {
	var models []Model
	q := a.db.Where("enabled = ?", true)
	channelsQuery := a.db.Where("enabled = ?", true)
	// Only pre-upgrade employees have NULL channel_ids. An explicitly
	// empty list grants nothing, including on the gateway computer.
	if p.ChannelIDs != nil {
		if len(p.ChannelIDs) == 0 {
			return nil, nil
		}
		q = q.Where("channel_id IN ?", p.ChannelIDs)
		channelsQuery = channelsQuery.Where("id IN ?", p.ChannelIDs).
			Where("(owner_employee_id IS NULL OR (owner_employee_id = ? AND auth_type = 'chatgpt'))", p.EmployeeID)
	} else {
		channelsQuery = channelsQuery.Where("owner_employee_id IS NULL")
		if len(p.Models) > 0 {
			q = q.Where("name IN ?", p.Models)
		}
	}
	if model != "" {
		q = q.Where("name = ?", model)
	}
	if err := q.Order("id").Find(&models).Error; err != nil {
		return nil, err
	}
	var channels []Channel
	if err := channelsQuery.Order("priority DESC,id").Find(&channels).Error; err != nil {
		return nil, err
	}
	routes := []Route{}
	for _, ch := range channels {
		chatLAN := ch.AuthType == "chatgpt" && p.ChannelIDs != nil
		if ch.AuthType == "chatgpt" && (ch.ChatProfile == "" || !p.Local && !chatLAN) {
			continue
		}
		var key string
		for _, m := range models {
			if m.ChannelID != ch.ID {
				continue
			}
			if model != "" && key == "" && ch.AuthType != "chatgpt" {
				var err error
				key, err = a.unseal(ch.Secret)
				if err != nil {
					return nil, errors.New("渠道密钥无法解密，请检查本地密钥文件")
				}
			}
			routes = append(routes, Route{
				ChatProfile: ch.ChatProfile, ChatLAN: chatLAN, privateChannel: ch.OwnerEmployeeID != nil,
				ChannelID: ch.ID, ConfigTag: ch.Secret, Protocol: ch.Protocol, Name: m.Name,
				UpstreamModel: m.UpstreamModel, BaseURL: ch.BaseURL, APIKey: key, Channel: ch.Name,
				InputPrice: m.InputPrice, OutputPrice: m.OutputPrice,
			})
		}
	}
	return routes, nil
}

func periods(now time.Time) (day, week, month time.Time) {
	day = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	week = day.AddDate(0, 0, -((int(day.Weekday()) + 6) % 7))
	month = day.AddDate(0, 0, 1-day.Day())
	return
}

type totals struct {
	EmployeeID                               uint64
	Daily, Weekly, Monthly, Lifetime, Active int64
}

func spending(db *gorm.DB, now time.Time, includeHeld bool) *gorm.DB {
	d, w, m := periods(now)
	col := "amount"
	if includeHeld {
		col = "(amount + held)"
	}
	return db.Model(&Call{}).Select(fmt.Sprintf(
		"employee_id, SUM(IF(created_at>=? AND created_at<?, %[1]s,0)) AS daily, SUM(IF(created_at>=? AND created_at<?, %[1]s,0)) AS weekly, SUM(IF(created_at>=? AND created_at<?, %[1]s,0)) AS monthly, SUM(%[1]s) AS lifetime, SUM(status=0) AS active", col),
		d, d.AddDate(0, 0, 1), w, w.AddDate(0, 0, 7), m, m.AddDate(0, 1, 0)).Group("employee_id")
}

type budgetLimit struct {
	name      string
	cap, used int64
}

func budgetsFor(e Employee, t totals) [4]budgetLimit {
	return [4]budgetLimit{
		{"今日", e.Daily, t.Daily}, {"本周", e.Weekly, t.Weekly}, {"本月", e.Monthly, t.Monthly}, {"累计", e.Lifetime, t.Lifetime},
	}
}

// Prices have six decimals per million tokens. Round once per finalized request.
func charge(r Route, in, out int64) int64 {
	cost := (float64(max(0, in))*r.InputPrice + float64(max(0, out))*r.OutputPrice) * 1000
	if math.IsInf(cost, 0) || math.IsNaN(cost) || cost > float64(1e18) {
		return 1e18
	}
	return int64(math.Round(cost))
}

func (a *App) reserve(p *Principal, routes []Route, maxInput, maxOutput int64, requestID string) (func(Usage), int, error) {
	if len(routes) == 0 {
		return nil, 404, errors.New("没有可用渠道")
	}
	var hold int64
	for _, r := range routes {
		hold = max(hold, charge(r, maxInput, maxOutput))
	}
	var record Call
	denied := errors.New("rejected")
	err := a.db.Transaction(func(tx *gorm.DB) error {
		// Lock the employee row first so concurrent keys cannot spend the same headroom.
		var e Employee
		var k EmployeeKey
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&e, p.EmployeeID).Error; err != nil {
			return err
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("employee_id = ?", e.ID).First(&k, p.KeyID).Error; err != nil {
			return err
		}
		now := tx.NowFunc().In(a.loc).Truncate(time.Millisecond)
		if !e.Enabled || !k.Enabled || k.expired(now) {
			return denied
		}
		// Assignments can change after authorization. Recheck every possible
		// destination, including lower-priority retries, under the employee lock.
		for _, route := range routes {
			if e.ChannelIDs != nil {
				if !slices.Contains(e.ChannelIDs, route.ChannelID) {
					return denied
				}
			} else if route.privateChannel || (route.ChatProfile != "" && !p.Local) || (len(e.Models) > 0 && !slices.Contains(e.Models, route.Name)) {
				return denied
			}
			// A personal profile can be replaced or disconnected after route
			// selection. Every explicitly assigned ChatGPT route (even local)
			// must still refer to the same enabled account at admission.
			if route.ChatProfile != "" && e.ChannelIDs != nil {
				var ch Channel
				if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).
					Select("owner_employee_id", "chat_profile").
					Where("id = ? AND enabled AND auth_type = 'chatgpt'", route.ChannelID).
					First(&ch).Error; err != nil {
					return err
				}
				if ch.ChatProfile != route.ChatProfile || (ch.OwnerEmployeeID != nil) != route.privateChannel ||
					ch.OwnerEmployeeID != nil && *ch.OwnerEmployeeID != e.ID {
					return denied
				}
			}
		}
		var t totals
		if err := spending(tx, now, true).Where("employee_id = ?", e.ID).Scan(&t).Error; err != nil {
			return err
		}
		record = Call{RequestID: requestID, CreatedAt: now, EmployeeID: e.ID, Employee: e.Name, Department: e.Department, KeyID: k.ID, KeyName: k.Name, Model: routes[0].Name, Held: hold}
		if t.Active >= int64(a.cfg.Concurrency) {
			record.Status = 429
			record.Error = "员工并发请求达到上限"
		}
		for _, limit := range budgetsFor(e, t) {
			if record.Status != 0 {
				break
			}
			if limit.cap > 0 && (limit.used >= limit.cap || hold > limit.cap-limit.used) {
				record.Status = 429
				record.Error = limit.name + "额度不足以预留本次费用，请降低最大输出或联系管理员"
			}
		}
		if record.Status != 0 {
			record.Held = 0
		}
		if err := tx.Create(&record).Error; err != nil {
			return err
		}
		return tx.Model(&k).Update("last_used_at", now).Error
	})
	if errors.Is(err, denied) || errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, 403, errors.New("当前 Key 或渠道授权已失效")
	}
	if err != nil {
		log.Printf("预留失败 %s: %v", requestID, err)
		return nil, 503, errors.New("无法预留额度")
	}
	if record.Status != 0 {
		return nil, record.Status, errors.New(record.Error)
	}
	var once sync.Once
	return func(u Usage) {
		once.Do(func() {
			if u.Status == 0 {
				u.Status = 502
			}
			if len([]rune(u.Error)) > 250 {
				u.Error = string([]rune(u.Error)[:250])
			}
			amount := charge(u.Route, u.Input, u.Output)
			auth := ""
			if u.Route.ChatProfile != "" {
				auth = "chatgpt"
			} else if u.Route.ChannelID != 0 {
				auth = "api_key"
			}
			// Save only the final route's public identity, never its credentials.
			updates := map[string]any{
				"input_tokens": max(0, u.Input), "output_tokens": max(0, u.Output),
				"uncertain":  u.Uncertain || u.Route.ChatProfile != "" && (u.Status == 499 || u.Status >= 500),
				"channel_id": u.Route.ChannelID, "channel": u.Route.Channel, "auth_type": auth, "upstream_model": u.Route.UpstreamModel,
				"duration_ms": time.Since(record.CreatedAt).Milliseconds(), "status": u.Status, "error": u.Error, "estimated": u.Estimated,
			}
			for i := 0; i < 4; i++ {
				if settleCall(a.db, record, amount, updates) == nil {
					return
				}
				time.Sleep(time.Duration(i+1) * 200 * time.Millisecond)
			}
			log.Printf("请求 %s 未能结算，预留仍保留，请核对上游账单", requestID)
		})
	}, 0, nil
}

// Reservations control admission. Final charges share the same employee lock
// and use the request's original period, even after midnight. Payments are
// allocated in settlement order. Keep the full priced usage for reconciliation.
func settleCall(db *gorm.DB, record Call, amount int64, updates map[string]any) error {
	return db.Transaction(func(tx *gorm.DB) error {
		debit := amount
		var e Employee
		if record.EmployeeID != 0 && amount > 0 {
			err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&e, record.EmployeeID).Error
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			if e.Daily > 0 || e.Weekly > 0 || e.Monthly > 0 || e.Lifetime > 0 {
				var t totals
				if err := spending(tx, record.CreatedAt, false).Where("employee_id = ?", record.EmployeeID).Scan(&t).Error; err != nil {
					return err
				}
				for _, limit := range budgetsFor(e, t) {
					if limit.cap > 0 {
						debit = min(debit, max(int64(0), limit.cap-limit.used))
					}
				}
			}
		}
		updates["held"], updates["amount"], updates["overage"] = 0, debit, amount-debit
		return tx.Model(&Call{}).Where("id = ? AND status = 0", record.ID).Updates(updates).Error
	})
}

// Only the process holding the MySQL instance lock starts recovery. Retry
// safely after another interruption. Never rewrite an already settled row.
func recoverHolds(db *gorm.DB) error {
	var pending []Call
	return db.Where("status = 0").FindInBatches(&pending, 100, func(_ *gorm.DB, _ int) error {
		for _, record := range pending {
			err := settleCall(db, record, record.Held, map[string]any{"status": 503, "error": "上次运行中断，暂按预留计费，请核对上游账单", "estimated": true, "uncertain": true})
			if err != nil {
				return err
			}
		}
		return nil
	}).Error
}
