package main

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestEmployeeAuthorizationTransport(t *testing.T) {
	plain := "http://" + testPrivateIP(1) + ":27831"
	secure := "https://" + testPrivateIP(1) + ":27833"
	a := &App{lanBase: plain + "/v1", usageURL: secure + "/v1/usage/me"}
	router := a.router()
	for _, tc := range []struct {
		url, origin string
		want        int
	}{
		{plain + "/authorize/", "", 403},
		{plain + "/authorize/api/account", "", 403},
		{secure + "/authorize/api/account", "", 401},
		{secure + "/authorize/api/account", "https://other.invalid", 403},
		{secure + "/authorize/api/account?foo=bar", "", 400},
		{secure + "/admin/api/session", "", 404},
		{secure + "/team/", "", 404},
		{secure + "/v1/models", "", 404},
		{"https://" + testPrivateIP(2) + ":27833/authorize/api/account", "", 403},
	} {
		r := httptest.NewRequest("GET", tc.url, nil)
		r.RemoteAddr = testPrivateIP(3) + ":4092"
		r.Header.Set("Origin", tc.origin)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("%s from %s got %d want %d", tc.url, tc.origin, w.Code, tc.want)
		}
	}
}

type employeeDeviceStub struct{ loginStub }

func (s *employeeDeviceStub) Call(method string, arg, out any) error {
	if method == "account/login/start" {
		if arg.(map[string]string)["type"] != "chatgptDeviceCode" {
			return errors.New("expected device flow")
		}
		*out.(*loginStart) = loginStart{Type: "chatgptDeviceCode", LoginID: "expected", VerificationURL: "https://auth.openai.com/codex/device", UserCode: "DEMO-1234"}
		return nil
	}
	return s.loginStub.Call(method, arg, out)
}

func TestEmployeeAuthorizationMySQL(t *testing.T) {
	a := integrationApp(t)
	t.Chdir(t.TempDir())
	m := &a.employeeOAuth
	t.Cleanup(func() { m.cancelAll("") })
	m.openLogin = func(context.Context, string) (loginRPC, error) { return &employeeDeviceStub{}, nil }
	router := a.router()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	e := Employee{Enabled: true, Name: "owner", ChannelIDs: []uint64{}}
	other := Employee{Enabled: true, Name: "other", ChannelIDs: []uint64{}}
	check(a.db.Create(&e).Error)
	check(a.db.Create(&other).Error)
	key, kid, err := issueKey(a.db, e.ID, "employee", nil)
	check(err)
	spare, sid, err := issueKey(a.db, e.ID, "spare", nil)
	check(err)
	foreign, err := createKey(a.db, other.ID, "foreign")
	check(err)
	call := func(k, path, body string, want int) []byte {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		r := httptest.NewRequest(method, "http://127.0.0.1:27831/authorize/api/"+path, strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:4102"
		r.Header.Set("Content-Type", "application/json")
		if k != "" {
			r.Header.Set("Authorization", "Bearer "+k)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s got %d, expected %d without cache", path, w.Code, want)
		}
		if k != "" && strings.Contains(w.Body.String(), k) {
			t.Fatal("key in response")
		}
		return w.Body.Bytes()
	}
	account := func(k string) employeeChannelView {
		return readIntegration[employeeChannelView](t, call(k, "account", "", 200))
	}
	rev := func(v employeeChannelView) string { return fmt.Sprintf("{\"revision\":%q}", v.Revision) }
	begin := func(v employeeChannelView) (string, string, string) {
		t.Helper()
		m.Lock()
		delete(m.nextStart, e.ID)
		m.Unlock()
		s := readIntegration[loginState](t, call(key, "start", rev(v), 200))
		if s.Status != "waiting" || s.Method != "device" || !validDeviceLogin(s.AuthURL, s.UserCode) {
			t.Fatal("missing challenge")
		}
		m.Lock()
		j := m.jobs[s.ID]
		m.Unlock()
		if j == nil {
			t.Fatal("missing attempt")
		}
		select {
		case <-j.done:
		case <-time.After(2 * time.Second):
			t.Fatal("test device did not finish")
		}
		dir, err := profileDir(j.profile)
		check(err)
		return fmt.Sprintf("{\"id\":%q}", s.ID), "status/" + s.ID, dir
	}
	gone := func(dir string) {
		t.Helper()
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("profile not removed")
		}
	}
	call("", "account", "", 401)
	call("bad", "account", "", 401)
	call(key, "account?key=invalid", "", 400)
	call(key, "start", "{\"channel_id\":1}", 400)
	call(key, "start", "{\"revision\":\"stale\"}", 409)
	initial := account(key)
	if initial.Bound || initial.Employee != e.Name || initial.Revision == "" || initial.Models == nil {
		t.Fatal("bad initial state")
	}
	id, status, dir := begin(initial)
	call(key, "start", rev(initial), 429)
	for _, k := range []string{foreign, spare} {
		s := readIntegration[loginState](t, call(k, status, "", 200))
		if s.Status != "expired" || s.Email != "" || s.UserCode != "" {
			t.Fatal("unrelated key saw attempt")
		}
		call(k, "confirm", id, 409)
		call(k, "cancel", id, 200)
	}
	s := readIntegration[loginState](t, call(key, status, "", 200))
	if s.Status != "authorized" || s.Email != "demo@example.invalid" || s.UserCode != "" || s.AuthURL != "" || s.Quota != nil || account(key).Bound {
		t.Fatal("invalid pending account")
	}
	call(key, "cancel", id, 200)
	gone(dir)
	call(key, "confirm", id, 409)
	id, _, dir = begin(initial)
	raw := call(key, "confirm", id, 200)
	bound := readIntegration[employeeChannelView](t, raw)
	if !bound.Bound || !bound.Enabled || !bound.Assigned || bound.Email != "d***@example.invalid" || len(bound.Models) != 0 ||
		strings.Contains(string(raw), s.Email) || account(foreign).Bound {
		t.Fatal("invalid confirmed account")
	}
	if _, err = os.Stat(dir); err != nil {
		t.Fatal("bound profile missing")
	}
	call(key, "confirm", id, 409)
	call(key, "unbind", rev(initial), 409)
	ch, err := personalChannel(a.db, e.ID)
	check(err)
	check(a.db.Create(&Model{ChannelID: ch.ID, Name: "personal", UpstreamModel: "test", Enabled: true}).Error)
	if !slices.Equal(account(key).Models, []string{"personal"}) {
		t.Fatal("missing assigned model")
	}
	id, _, next := begin(bound)
	swapped := readIntegration[employeeChannelView](t, call(key, "confirm", id, 200))
	gone(dir)
	if swapped.Revision == bound.Revision || !swapped.Enabled || !slices.Equal(swapped.Models, []string{"personal"}) {
		t.Fatal("replacement lost permissions")
	}
	call(key, "unbind", rev(bound), 409)
	id, _, pending := begin(swapped)
	unbound := readIntegration[employeeChannelView](t, call(spare, "unbind", rev(swapped), 200))
	gone(next)
	if unbound.Bound || unbound.Enabled || unbound.Email != "" || len(unbound.Models) != 0 {
		t.Fatal("unbinding did not clear account")
	}
	call(key, "confirm", id, 409)
	call(key, "cancel", id, 200)
	gone(pending)
	id, _, _ = begin(unbound)
	rebound := readIntegration[employeeChannelView](t, call(key, "confirm", id, 200))
	if rebound.Enabled || !rebound.Bound || !rebound.Assigned {
		t.Fatal("rebinding improperly enabled channel")
	}
	id, status, _ = begin(rebound)
	check(a.db.Model(&EmployeeKey{}).Where("id=?", kid).Update("replaced_by", sid).Error)
	if _, err = a.authorize(key); err != nil {
		t.Fatal("handover unexpectedly disabled relay")
	}
	call(key, status, "", 401)
	call(key, "confirm", id, 401)
	call(key, "unbind", rev(rebound), 401)
	check(a.db.Model(&EmployeeKey{}).Where("id=?", sid).Update("enabled", false).Error)
	call(spare, "account", "", 401)
	var n int64
	check(a.db.Model(&AuditEvent{}).Where("target_id=? AND related_id=? AND status=200 AND action IN ?", e.ID, ch.ID, []string{"self_bind", "self_unbind"}).Count(&n).Error)
	if n != 4 {
		t.Fatalf("incorrect audit count %d", n)
	}
}
