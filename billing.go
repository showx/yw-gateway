package main

import (
	"errors"
	"fmt"
	"log"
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
	return &Principal{EmployeeID: e.ID, EmployeeName: e.Name, KeyID: k.ID, TeamID: e.TeamID, ChannelIDs: e.ChannelIDs, Models: e.Models}, nil
}

var (
	errInvalidEmployeeKey   = errors.New("Key 无效、已过期、已停用或已撤销")
	errKeyLookupUnavailable = errors.New("员工密钥验证服务暂时不可用，请稍后重试")
)

// Only a confirmed miss or an expired credential should make clients
// discard their key. Never include a database error in the response.
func employeeKeyFailure(err error) (int, string) {
	if errors.Is(err, errKeyLookupUnavailable) {
		return 503, errKeyLookupUnavailable.Error()
	}
	return 401, errInvalidEmployeeKey.Error()
}

func employeeForKey(db *gorm.DB, key string) (*Employee, *EmployeeKey, error) {
	var k EmployeeKey
	var e Employee
	if !strings.HasPrefix(key, "sk-yw-") || len(key) != 49 {
		return nil, nil, errInvalidEmployeeKey
	}
	err := db.Where("digest = ? AND enabled = ?", digest(key), true).First(&k).Error
	if err == nil && !k.expired(db.NowFunc()) {
		err = db.Where("enabled = ?", true).First(&e, k.EmployeeID).Error
		if err == nil {
			return &e, &k, nil
		}
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, errKeyLookupUnavailable
	}
	return nil, nil, errInvalidEmployeeKey
}

func (a *App) routes(p *Principal, model string) ([]Route, error) {
	q, err := p.visibleModels(a.db)
	if err != nil {
		return nil, err
	}
	if model != "" {
		q = q.Where("m.name = ?", model)
	}
	var rows []struct {
		Route
		AuthType        string
		Email           string
		OwnerEmployeeID *uint64
	}
	columns := `m.channel_id, m.name, m.upstream_model, m.input_price, m.output_price, m.cache_read_price, m.cache_write_price,
		ch.name AS channel, ch.auth_type, ch.owner_employee_id, ch.chat_profile, ch.protocol, ch.base_url`
	if model != "" {
		columns += ", ch.secret AS config_tag, ch.email"
	}
	if err := q.Select(columns).Order("ch.priority DESC, ch.id, m.id").Scan(&rows).Error; err != nil {
		return nil, err
	}
	// Personal routes win even when an inherited alias has higher priority.
	var direct, inherited []Route
	for _, row := range rows {
		r := row.Route
		r.ChatLAN = row.AuthType == "chatgpt" && p.ChannelIDs != nil
		r.privateChannel = row.OwnerEmployeeID != nil
		if model != "" && row.AuthType == "chatgpt" {
			r.chatAccount = chatGPTAccountKey(row.Email, r.ChatProfile)
		} else if model != "" {
			r.APIKey, err = a.unseal(r.ConfigTag)
			if err != nil {
				return nil, errors.New("渠道密钥无法解密，请检查本地密钥文件")
			}
		}
		if r.ChatLAN && !slices.Contains(p.ChannelIDs, r.ChannelID) {
			inherited = append(inherited, r)
		} else {
			direct = append(direct, r)
		}
	}
	return append(direct, inherited...), nil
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

func (a *App) reserve(p *Principal, routes []Route, maxInput, maxOutput int64, requestID string) (finish func(Usage), status int, err error) {
	if len(routes) == 0 {
		return nil, 404, errors.New("没有可用渠道")
	}
	var hold int64
	for _, r := range routes {
		hold = max(hold, charge(r, maxInput, maxOutput))
	}
	var record Call
	var limitErr error
	var releaseAccount func()
	// Hand ownership to finish only after commit. A rollback or panic during
	// admission must not strand a slot in the running gateway.
	defer func() {
		if finish == nil && releaseAccount != nil {
			releaseAccount()
		}
	}()
	denied := errors.New("rejected")
	err = a.db.Transaction(func(tx *gorm.DB) error {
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
			if e.ChannelIDs == nil {
				if route.privateChannel || (route.ChatProfile != "" && !p.Local) || (len(e.Models) > 0 && !slices.Contains(e.Models, route.Name)) {
					return denied
				}
				continue
			}
			if !slices.Contains(e.ChannelIDs, route.ChannelID) {
				if route.ChatProfile == "" || route.privateChannel || e.TeamID == 0 || e.TeamID != p.TeamID ||
					p.ChannelIDs == nil || !slices.Equal(e.ChannelIDs, p.ChannelIDs) {
					return denied
				}
				// saveTeam locks every current member before committing. Read
				// the team under the employee lock, without reversing lock order.
				q, err := p.visibleModels(tx)
				if err != nil {
					return err
				}
				var current struct{ ChatProfile string }
				if err := q.Clauses(clause.Locking{Strength: "SHARE"}).Select("ch.chat_profile").
					Where("m.channel_id=? AND m.name=? AND m.upstream_model=?", route.ChannelID, route.Name, route.UpstreamModel).
					Take(&current).Error; err != nil {
					return err
				}
				if current.ChatProfile != route.ChatProfile {
					return denied
				}
				continue
			}
			// A personal profile can be replaced or disconnected after route
			// selection. Every explicitly assigned ChatGPT route (even local)
			// must still refer to the same enabled account at admission.
			if route.ChatProfile != "" {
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
		record = Call{RequestID: requestID, CreatedAt: now, EmployeeID: e.ID, Employee: e.Name, KeyID: k.ID, KeyName: k.Name, Model: routes[0].Name, Held: hold}
		var t totals
		if rpmDenied, err := a.checkEmployeeRPM(tx, e, now); err != nil {
			return err
		} else if rpmDenied != nil {
			limitErr = rpmDenied
			record.Status, record.Error = 429, rpmDenied.Error()
		} else if err := spending(tx, now, true).Where("employee_id = ?", e.ID).Scan(&t).Error; err != nil {
			return err
		} else if t.Active >= int64(a.cfg.Concurrency) {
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
		// ChatGPT requests are pinned to one account, including MCP images.
		// Record a full account as a local 429 before committing any hold.
		if account := routes[0].chatAccount; record.Status == 0 && account != "" {
			releaseAccount = a.chatGPTSlots.acquire(account, a.currentTrafficPolicy().ChatGPTConcurrency)
			if releaseAccount == nil {
				limitErr = errChatGPTBusy
				record.Status, record.Error = 429, limitErr.Error()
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
	if limitErr != nil {
		return nil, record.Status, limitErr
	}
	if record.Status != 0 {
		return nil, record.Status, errors.New(record.Error)
	}
	var once sync.Once
	return func(u Usage) {
		once.Do(func() {
			if releaseAccount != nil {
				releaseAccount()
			}
			if u.Status == 0 {
				u.Status = 502
			}
			if len([]rune(u.Error)) > 250 {
				u.Error = string([]rune(u.Error)[:250])
			}
			u.excludeEstimates()
			prices := u.Route.prices()
			amount := prices.charge(u)
			auth := ""
			if u.Route.ChatProfile != "" {
				auth = "chatgpt"
			} else if u.Route.ChannelID != 0 {
				auth = "api_key"
			}
			// Save only the final route's public identity, never its credentials.
			updates := map[string]any{
				"input_tokens": u.Input, "output_tokens": u.Output,
				"cache_read_tokens": u.CacheRead, "cache_write_tokens": u.CacheWrite,
				"input_estimated": u.InputEstimated, "output_estimated": u.OutputEstimated,
				"input_price": prices.input, "output_price": prices.output,
				"cache_read_price": prices.read, "cache_write_price": prices.write,
				"uncertain":  u.Uncertain || u.Route.ChatProfile != "" && (u.Status == 499 || u.Status >= 500),
				"channel_id": u.Route.ChannelID, "channel": u.Route.Channel, "auth_type": auth, "upstream_model": u.Route.UpstreamModel,
				"duration_ms": time.Since(record.CreatedAt).Milliseconds(), "status": u.Status, "error": u.Error, "estimated": u.Estimated,
			}
			// Write diagnostics alongside the final status, without an extra DB round trip.
			if u.timing != nil {
				updates["timing_data"] = u.timing.encode()
			}
			for i := 0; i < 4; i++ {
				updates["settled_at"] = a.db.NowFunc().Truncate(time.Millisecond)
				if settleCall(a.db, record, amount, updates) == nil {
					if u.Input > 0 || u.Output > 0 || amount > 0 {
						a.checkUsageAlert(record)
					}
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
			err := settleCall(db, record, 0, map[string]any{
				"status": 503, "error": "上次运行中断，已释放预留，未扣费，请核对上游账单",
				"estimated": true, "input_estimated": true, "output_estimated": true, "uncertain": true,
			})
			if err != nil {
				return err
			}
		}
		return nil
	}).Error
}
