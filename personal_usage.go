package main

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// Codex accepts exact USD strings with two to nine fractional digits.
// Avoid floating point rounding at the nanodollar billing boundary.
func monthlyUSD(amount int64) gin.H {
	text := fmt.Sprintf("%d.%09d", amount/scale, amount%scale)
	text = strings.TrimRight(text, "0")
	for len(text)-strings.IndexByte(text, '.') < 3 {
		text += "0"
	}
	return gin.H{"unit": "usd", "amount": text}
}

type personalStats struct {
	Spent, Held, Requests, InputTokens, OutputTokens int64
}

func periodStats(tx *gorm.DB, id uint64, start, end time.Time) (personalStats, error) {
	var stats personalStats
	q := tx.Model(&Call{}).Where("employee_id=?", id)
	if !start.IsZero() {
		q = q.Where("created_at >= ? AND created_at < ?", start, end)
	}
	err := q.Select("COALESCE(SUM(amount),0) AS spent, COALESCE(SUM(held),0) AS held, COUNT(*) AS requests, COALESCE(SUM(input_tokens),0) AS input_tokens, COALESCE(SUM(output_tokens),0) AS output_tokens").Scan(&stats).Error
	return stats, err
}

func monthlyUsage(tx *gorm.DB, e *Employee, now time.Time) (gin.H, error) {
	_, _, start := periods(now)
	end := start.AddDate(0, 1, 0)
	stats, err := periodStats(tx, e.ID, start, end)
	if err != nil {
		return nil, err
	}
	used := stats.Spent + stats.Held
	var cap gin.H
	if e.Monthly > 0 {
		cap = monthlyUSD(e.Monthly)
	}
	// A null effective limit is explicitly unlimited. The provider protocol
	// interprets an amount of zero as exhausted, unlike this gateway's admin UI.
	return gin.H{"reached": e.Monthly > 0 && used >= e.Monthly, "usage_periods": []gin.H{{
		"period": "month", "period_start": start.Unix(), "period_end": end.Unix(),
		"current_usage_amount": monthlyUSD(used), "effective_usage_limit": cap,
	}}}, nil
}

// Return only a pricing warning, without disclosing the channels or unit prices.
func personalPricing(tx *gorm.DB, e *Employee, local bool) (string, error) {
	q := tx.Table("models AS m").Joins("JOIN channels AS ch ON ch.id=m.channel_id").
		Where("m.enabled AND ch.enabled AND (ch.auth_type <> 'chatgpt' OR ch.chat_profile <> '')")
	if e.ChannelIDs != nil {
		if len(e.ChannelIDs) == 0 {
			return "unavailable", nil
		}
		q = q.Where("m.channel_id IN ?", e.ChannelIDs).
			Where("(ch.owner_employee_id IS NULL OR (ch.owner_employee_id = ? AND ch.auth_type = 'chatgpt'))", e.ID)
	} else {
		q = q.Where("ch.owner_employee_id IS NULL")
		if !local {
			q = q.Where("ch.auth_type <> 'chatgpt'")
		}
		if len(e.Models) > 0 {
			q = q.Where("m.name IN ?", e.Models)
		}
	}
	var rates struct{ Total, WithPrice, FullPrice int64 }
	if err := q.Select("COUNT(*) AS total, COUNT(IF(m.input_price>0 OR m.output_price>0,1,NULL)) AS with_price, COUNT(IF(m.input_price>0 AND m.output_price>0,1,NULL)) AS full_price").Scan(&rates).Error; err != nil {
		return "", err
	}
	switch {
	case rates.Total == 0:
		return "unavailable", nil
	case rates.WithPrice == 0:
		return "free", nil
	case rates.FullPrice < rates.Total:
		return "partial", nil
	default:
		return "priced", nil
	}
}

func personalReport(tx *gorm.DB, e *Employee, now time.Time, local bool) (gin.H, error) {
	price, err := personalPricing(tx, e, local)
	if err != nil {
		return nil, err
	}
	day, week, month := periods(now)
	buckets := []struct {
		name       string
		start, end time.Time
		limit      int64
	}{
		{"day", day, day.AddDate(0, 0, 1), e.Daily},
		{"week", week, week.AddDate(0, 0, 7), e.Weekly},
		{"month", month, month.AddDate(0, 1, 0), e.Monthly},
		{"total", time.Time{}, time.Time{}, e.Lifetime},
	}
	rows := make([]gin.H, 0, len(buckets))
	for _, b := range buckets {
		s, err := periodStats(tx, e.ID, b.start, b.end)
		if err != nil {
			return nil, err
		}
		row := gin.H{"period": b.name, "requests": s.Requests, "input_tokens": s.InputTokens, "output_tokens": s.OutputTokens,
			"spent": dollars(s.Spent), "held": dollars(s.Held), "limit": nil, "remaining": nil, "reset_at": nil}
		if !b.end.IsZero() {
			row["reset_at"] = b.end
		}
		if b.limit > 0 {
			row["limit"] = dollars(b.limit)
			row["remaining"] = dollars(max(0, b.limit-s.Spent-s.Held))
		}
		rows = append(rows, row)
	}
	return gin.H{"as_of": now, "pricing": price, "periods": rows}, nil
}

// Employee identity is derived solely from the bearer key, in the same
// snapshot as the limits and usage. Reads neither reserve funds nor log calls.
func (a *App) selfUsage(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	c.Header("Vary", "Authorization")
	c.Header("Referrer-Policy", "no-referrer")
	r := c.Request
	if !chatGPTDirect(r, true) {
		relayError(c, 403, "请直连网关查询个人用量")
		return
	}
	if r.URL.RawQuery != "" || r.ContentLength != 0 || len(r.Header.Values("X-Api-Key")) > 0 {
		relayError(c, 400, "请仅使用员工密钥查询本人用量")
		return
	}
	key := relayKey(r)
	unauthorized := errors.New("请提供有效的员工密钥")
	if key == "" {
		relayError(c, 401, unauthorized.Error())
		return
	}
	var result gin.H
	err := a.db.WithContext(r.Context()).Transaction(func(tx *gorm.DB) error {
		e, _, err := employeeForKey(tx, key)
		if err != nil {
			return unauthorized
		}
		now := tx.NowFunc().In(a.loc)
		if r.URL.Path == "/v1/usage/me" {
			result, err = monthlyUsage(tx, e, now)
		} else {
			result, err = personalReport(tx, e, now, chatGPTDirect(r, false))
		}
		return err
	}, readSnapshot)
	if err == unauthorized {
		relayError(c, 401, err.Error())
		return
	}
	if checked(c, err) {
		c.JSON(200, result)
	}
}
