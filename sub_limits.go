package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type subPeriod struct {
	Used     *float64 `json:"used_percent"`
	Duration int64    `json:"limit_window_seconds"`
	Reset    int64    `json:"reset_at"`
	After    *int64   `json:"reset_after_seconds"`
}
type subQuota struct {
	Fetched int64  `json:"fetched_at"`
	Plan    string `json:"plan_type"`
	Rate    struct {
		Primary   *subPeriod `json:"primary_window"`
		Secondary *subPeriod `json:"secondary_window"`
	} `json:"rate_limit"`
	Resets struct {
		Count *int `json:"available_count"`
	} `json:"rate_limit_reset_credits"`
	Credits struct {
		Balance   json.RawMessage
		Unlimited bool
	}
}

func sampled(unix int64) time.Time {
	if unix > 0 && unix < 253402300800 {
		return time.Unix(unix, 0).UTC()
	}
	return time.Now().UTC()
}
func (d subQuota) limits() (Limits, error) {
	stamp := sampled(d.Fetched)
	s := Limits{Plan: d.Plan, UpdatedAt: &stamp, Resets: d.Resets.Count, Credits: creditText(d.Credits.Unlimited, d.Credits.Balance)}
	for _, p := range []*subPeriod{d.Rate.Primary, d.Rate.Secondary} {
		if p == nil {
			continue
		}
		reset := p.Reset
		if reset <= 0 && p.After != nil && *p.After >= 0 && *p.After <= 604800 {
			reset = stamp.Unix() + *p.After
		}
		s.add(p.Duration, p.Used, reset)
	}
	if !s.valid() {
		return Limits{}, errors.New("上游未提供 5 小时或 7 天窗口，请确认这是 OpenAI 订阅账号")
	}
	return s, nil
}

func validSubBase(base string, port int) bool {
	if !validBase(base, port) {
		return false
	}
	u, err := url.Parse(base)
	if err != nil || u.ForceQuery || u.RawPath != "" || u.Path != "" && strings.Contains(u.Path, "..") {
		return false
	}
	return u.Scheme == "https" || net.ParseIP(u.Hostname()).IsLoopback() || strings.EqualFold(u.Hostname(), "localhost")
}

// Keep this an explicit allowlist. There is deliberately no reset, send or
// generation endpoint, and the admin credential is never a relay credential.
func (a *App) readSub(ctx context.Context, m WindowMonitor, invites bool, dest any) error {
	if !validSubBase(m.BaseURL, a.cfg.Port) || m.AccountID == 0 {
		return errors.New("账号或 Sub2API 地址无效")
	}
	key, err := a.unseal(m.Secret)
	if err != nil {
		return errors.New("无法解密监测凭据，请重新绑定")
	}
	endpoint := m.BaseURL + "/api/v1/admin/openai/accounts/" + strconv.FormatUint(m.AccountID, 10)
	method, suffix := "GET", "/quota"
	if invites {
		method, suffix = "POST", "/referrals/refresh"
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint+suffix, nil)
	if err != nil {
		return errors.New("请检查 Sub2API 地址")
	}
	req.Header.Set("x-api-key", key)
	req.Header.Set("Accept", "application/json")
	r, err := a.client.Do(req)
	if err != nil {
		return errors.New("Sub2API 连接失败，请检查服务地址和网络")
	}
	defer r.Body.Close()
	switch r.StatusCode {
	case 200:
	case 401:
		return errors.New("Sub2API 管理 Key 无效，请核对后重新绑定")
	case 403:
		if invites {
			return errors.New("请检查目标账号范围及 openai.referrals.read 权限")
		}
		return errors.New("请检查目标账号范围及 openai.quota.read 权限")
	case 404:
		return errors.New("未找到账号或接口，请核对站点地址、版本和账号 ID")
	case 429:
		return errors.New("上游查询频繁，请稍后重试")
	default:
		return fmt.Errorf("Sub2API 查询失败 (HTTP %d)", r.StatusCode)
	}
	var envelope struct {
		Code *int
		Data json.RawMessage
	}
	const size = 1 << 20
	body, err := io.ReadAll(io.LimitReader(r.Body, size+1))
	if err != nil || len(body) > size || json.Unmarshal(body, &envelope) != nil || envelope.Code == nil || *envelope.Code != 0 || json.Unmarshal(envelope.Data, dest) != nil {
		return errors.New("上游响应不兼容，请核对 Sub2API 站点地址和接口版本")
	}
	return nil
}
func (a *App) querySub(ctx context.Context, m WindowMonitor) (Limits, error) {
	var q subQuota
	if err := a.readSub(ctx, m, false, &q); err != nil {
		return Limits{}, err
	}
	return q.limits()
}
func (a *App) queryInvites(ctx context.Context, m WindowMonitor, s *Limits) error {
	var q struct {
		Eligibility struct {
			Available *int  `json:"available_invites"`
			Fetched   int64 `json:"fetched_at"`
		}
	}
	if err := a.readSub(ctx, m, true, &q); err != nil {
		return err
	}
	n := q.Eligibility.Available
	if n == nil || *n < 0 {
		return errors.New("此账号未提供可邀请人数")
	}
	stamp := sampled(q.Eligibility.Fetched)
	s.Invites = n
	s.InvitesAt = &stamp
	return nil
}
