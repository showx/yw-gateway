package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestWindowAccessAndCache(t *testing.T) {
	a := integrationApp(t)
	r := a.router()
	ticket := token()
	a.sessions[digest(ticket)] = time.Now().Add(time.Hour)
	secret := "adm_sc_" + token()
	var hits atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		hits.Add(1)
		if q.Header.Get("X-Api-Key") != secret || q.Header.Get("Authorization") != "" || q.Header.Get("Cookie") != "" {
			t.Error("wrong credential scope")
		}
		switch q.Method + " " + q.URL.Path {
		case "GET /api/v1/admin/openai/accounts/7/quota":
			if hits.Load() > 2 {
				http.Error(w, secret, 403)
				return
			}
			fmt.Fprint(w, `{"code":0,"data":{"email":"hidden@example.net","fetched_at":1812345610,"credits":{"balance":"2.50"},"rate_limit_reset_credits":{"available_count":0},"rate_limit":{"primary_window":{"used_percent":14,"limit_window_seconds":604800,"reset_at":1812345620},"secondary_window":{"used_percent":0,"limit_window_seconds":18000,"reset_after_seconds":60}}}}`)
		case "POST /api/v1/admin/openai/accounts/7/referrals/refresh":
			fmt.Fprint(w, `{"code":0,"data":{"eligibility":{"available_invites":10,"fetched_at":1812345615}}}`)
		default:
			t.Error("unexpected upstream action")
			w.WriteHeader(404)
		}
	}))
	defer mock.Close()
	do := func(method, path, body string, status int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, "http://127.0.0.1:27831/admin/api/windows"+path, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:3456"
		req.Header.Set("Content-Type", "application/json")
		if status != 401 {
			req.AddCookie(&http.Cookie{Name: cookie, Value: ticket})
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s got %d expected %d", method, path, w.Code, status)
		}
		if strings.Contains(w.Body.String(), secret) || strings.Contains(w.Body.String(), "hidden@example") {
			t.Fatal("sensitive monitor data disclosed")
		}
		return w.Body.Bytes()
	}
	do("GET", "", "", 401)
	do("DELETE", "/local", "{}", 400)
	spec := fmt.Sprintf(`{"name":"mock","base_url":%q,"account_id":7,"admin_key":%q}`, mock.URL, secret)
	do("POST", "", strings.Replace(spec, secret, "employee-secret", 1), 400)
	do("POST", "", strings.Replace(spec, mock.URL, "http://192.0.2.6", 1), 400)
	view := readIntegration[WindowView](t, do("POST", "", spec, 200))
	do("POST", "", spec, 409)
	var stored WindowMonitor
	if e := a.db.First(&stored).Error; e != nil || stored.Secret == secret {
		t.Fatal("key not stored encrypted")
	}
	rows := readIntegration[[]WindowView](t, do("GET", "", "", 200))
	if len(rows) != 2 || rows[0].ID != "local" || rows[1].ID != view.ID || hits.Load() != 0 {
		t.Fatal("unexpected initial state")
	}
	path := "/" + view.ID
	snapshot := readIntegration[WindowView](t, do("POST", path+"/refresh", "{}", 200))
	if snapshot.Five == nil || snapshot.Seven == nil || snapshot.Five.Percent != 0 || snapshot.Seven.Percent != 14 || snapshot.Resets == nil || *snapshot.Resets != 0 || snapshot.Five.ResetAt.Unix() != 1812345670 || snapshot.Credits != "2.50" {
		t.Fatal("window normalization failed")
	}
	invite := readIntegration[WindowView](t, do("POST", path+"/invites", "{}", 200))
	if invite.Invites == nil || *invite.Invites != 10 || invite.Seven == nil || invite.InvitesAt.Unix() != 1812345615 {
		t.Fatal("missing invitation metrics")
	}
	last := readIntegration[WindowView](t, do("POST", path+"/refresh", "{}", 200))
	if last.Error == "" || last.Five == nil || last.Seven == nil || last.Invites == nil || *last.Invites != 10 || !last.UpdatedAt.Equal(*snapshot.UpdatedAt) {
		t.Fatal("failed refresh must retain sample")
	}
	do("DELETE", path, "{}", 200)
	do("POST", path+"/refresh", "{}", 404)
	if hits.Load() != 3 {
		t.Fatal("extra upstream requests")
	}
}
func TestChannelLimitCache(t *testing.T) {
	a := integrationApp(t)
	ch := Channel{Name: "original", Secret: a.seal("abc"), BaseURL: "https://example.net/v1", Enabled: true}
	if e := a.db.Create(&ch).Error; e != nil {
		t.Fatal(e)
	}
	old := Route{ChannelID: ch.ID, ConfigTag: ch.Secret}
	h := http.Header{}
	h.Set("x-codex-primary-window-minutes", "300")
	h.Set("x-codex-primary-used-percent", "31")
	a.observeLimits(old, h)
	if err := a.db.First(&ch, ch.ID).Error; err != nil {
		t.Fatal(err)
	}
	v := ch.windowView()
	if v.Five == nil || v.Five.Percent != 31 || v.Seven != nil {
		t.Fatal("partial usage not preserved")
	}
	body, _ := json.Marshal(ch)
	if strings.Contains(string(body), "percent") {
		t.Fatal("sample leaked into channel form")
	}
	if err := a.db.Model(&ch).Updates(map[string]any{"secret": a.seal("changed"), "window_data": ""}).Error; err != nil {
		t.Fatal(err)
	}
	a.observeLimits(old, h)
	if err := a.db.First(&ch, ch.ID).Error; err != nil || ch.WindowData != "" {
		t.Fatal("sample from previous credential applied")
	}
}
