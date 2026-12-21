package main

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"gorm.io/gorm"
)

func TestPrivateChannelScopeMySQL(t *testing.T) {
	a := integrationApp(t)
	create := func(row any) {
		t.Helper()
		if err := a.db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	owner := Employee{Name: "owner", Enabled: true, ChannelIDs: []uint64{}}
	other := Employee{Name: "other", Enabled: true, ChannelIDs: []uint64{}}
	legacy := Employee{Name: "legacy", Enabled: true}
	for _, e := range []*Employee{&owner, &other, &legacy} {
		create(e)
	}
	ch := Channel{OwnerEmployeeID: &owner.ID, Name: "private-chat", AuthType: "chatgpt", ChatProfile: "old-profile", Enabled: true}
	create(&ch)
	create(&Model{Name: "private-model", ChannelID: ch.ID, UpstreamModel: "text", Enabled: true})
	if err := a.db.Create(&Channel{Name: "second-private", OwnerEmployeeID: &owner.ID}).Error; !errors.Is(err, gorm.ErrDuplicatedKey) {
		t.Fatalf("duplicate employee channel accepted: %v", err)
	}

	router := a.router()
	ticket := token()
	a.sessions[digest(ticket)] = time.Now().Add(time.Hour)
	admin := func(method, path, body string, status int) {
		t.Helper()
		loginRequest(t, router, ticket, method, path, body, status)
	}
	employeePath := func(e Employee) string { return fmt.Sprintf("employees/%d", e.ID) }
	grant := fmt.Sprintf(`{"name":"owner","enabled":true,"channel_ids":[%d]}`, ch.ID)
	admin("POST", "employees", grant, 400)
	admin("PUT", employeePath(other), grant, 400)
	admin("PUT", employeePath(owner), grant, 200)
	path := fmt.Sprintf("channels/%d", ch.ID)
	const shared = `{"auth_type":"api_key","name":"shared","base_url":"https://example.invalid/v1","api_key":"dummy"}`
	admin("POST", "channels", shared[:len(shared)-1]+`,"owner_employee_id":1}`, 400)
	admin("PUT", path, shared, 409)
	admin("PUT", path, `{"auth_type":"chatgpt","name":"replace","oauth_id":"other"}`, 409)
	admin("PUT", path, fmt.Sprintf(`{"auth_type":"chatgpt","name":"reassign","owner_employee_id":%d}`, other.ID), 400)
	const edit = `{"auth_type":"chatgpt","name":"renamed","owner_employee_id":null,"priority":42,"enabled":true}`
	admin("PUT", path, edit, 200)
	var current Channel
	if err := a.db.First(&current, ch.ID).Error; err != nil || current.OwnerEmployeeID == nil ||
		*current.OwnerEmployeeID != owner.ID || current.ChatProfile != ch.ChatProfile || current.Priority != 42 {
		t.Fatal("administrator edit did not preserve private binding")
	}

	// Simulate a stale or invalid assignment without using the admin API.
	if err := a.db.Model(&other).Select("ChannelIDs").Updates(&Employee{ChannelIDs: []uint64{ch.ID}}).Error; err != nil {
		t.Fatal(err)
	}
	principal := func(e Employee) *Principal {
		t.Helper()
		k, err := createKey(a.db, e.ID, "client")
		if err != nil {
			t.Fatal(err)
		}
		p, err := a.authorize(k)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	p, stranger, old := principal(owner), principal(other), principal(legacy)
	for _, user := range []*Principal{p, stranger, old, {EmployeeID: owner.ID}} {
		count, pricing := 0, "unavailable"
		if user == p {
			count, pricing = 1, "free"
		}
		for _, local := range []bool{false, true} {
			user.Local = local
			routes, err := a.routes(user, "")
			if err != nil || len(routes) != count {
				t.Fatalf("wrong private channel visibility: %v", err)
			}
			price, err := personalPricing(a.db, &Employee{ID: user.EmployeeID, ChannelIDs: user.ChannelIDs}, local)
			if err != nil || price != pricing {
				t.Fatalf("wrong pricing visibility: %s, %v", price, err)
			}
		}
	}
	routes, err := a.routes(p, "private-model")
	if err != nil || len(routes) != 1 {
		t.Fatal("missing private model")
	}
	finish, _, err := a.reserve(p, routes, 1, 1, token())
	if err != nil {
		t.Fatal(err)
	}
	finish(Usage{Route: routes[0], Status: 200})
	reject := func(user *Principal) {
		t.Helper()
		if done, status, err := a.reserve(user, routes, 1, 1, token()); err == nil || done != nil || status != 403 {
			t.Fatalf("stale or unauthorized route admitted: %d, %v", status, err)
		}
	}
	reject(stranger)
	reject(old)
	admin("PUT", path+"/enabled", `{"enabled":false}`, 200)
	reject(p)
	admin("PUT", path+"/enabled", `{"enabled":true}`, 200)
	if err := a.db.Model(&ch).Update("owner_employee_id", nil).Error; err != nil {
		t.Fatal(err)
	}
	reject(p)
	if err := a.db.Model(&ch).Update("owner_employee_id", owner.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := a.db.Model(&ch).Update("chat_profile", "new-profile").Error; err != nil {
		t.Fatal(err)
	}
	reject(p)
	if err := a.db.Model(&ch).Updates(map[string]any{"chat_profile": "", "enabled": false}).Error; err != nil {
		t.Fatal(err)
	}
	admin("PUT", path+"/enabled", `{"enabled":true}`, 409)
	admin("PUT", path, edit, 409)
	admin("PUT", path, `{"auth_type":"chatgpt","name":"renamed","enabled":false}`, 200)
	reject(p)
}

func TestEmployeePrivateGrantEditsMySQL(t *testing.T) {
	a := integrationApp(t)
	r := a.router()
	ticket := token()
	a.sessions[digest(ticket)] = time.Now().Add(time.Hour)
	create := func(t *testing.T, row any) {
		t.Helper()
		if err := a.db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	shared := Channel{Name: "shared"}
	create(t, &shared)
	for _, state := range []string{"only", "mixed", "legacy"} {
		t.Run(state, func(t *testing.T) {
			e := Employee{Name: state, Enabled: true}
			if state != "legacy" {
				e.ChannelIDs = []uint64{}
			}
			create(t, &e)
			ch := Channel{Name: state, AuthType: "chatgpt", OwnerEmployeeID: &e.ID}
			create(t, &ch)
			path := fmt.Sprintf("channels/%d", ch.ID)
			edit := func(body string, status int) {
				t.Helper()
				loginRequest(t, r, ticket, "PUT", fmt.Sprintf("employees/%d", e.ID), body, status)
			}
			check := func(want []uint64) {
				t.Helper()
				var current Employee
				if err := a.db.First(&current, e.ID).Error; err != nil {
					t.Fatal(err)
				}
				if current.Name != state || (current.ChannelIDs == nil) != (want == nil) || !slices.Equal(current.ChannelIDs, want) {
					t.Fatalf("unexpected employee or grants: %s %#v, want %s %#v", current.Name, current.ChannelIDs, state, want)
				}
			}
			var remaining []uint64
			switch state {
			case "only":
				remaining = []uint64{}
				// Simulate a first binding committed after the administrator opened the editor.
				grant := fmt.Sprintf(`{"name":"only","channel_ids":[%d],"expected_channel_ids":[]}`, ch.ID)
				edit(grant, 200)
				edit(`{"name":"stale","channel_ids":[],"expected_channel_ids":[]}`, 409)
				edit(`{"name":"stale","channel_ids":[]}`, 409)
				edit(`{"name":"stale","channel_ids":[],"expected_channel_ids":"bad"}`, 400)
				check([]uint64{ch.ID})
				model := Model{Name: "personal", UpstreamModel: "personal", ChannelID: ch.ID}
				create(t, &model)
				loginRequest(t, r, ticket, "DELETE", path, "", 409)
				check([]uint64{ch.ID})
				loginRequest(t, r, ticket, "DELETE", fmt.Sprintf("models/%d", model.ID), "", 200)
				edit(fmt.Sprintf(`{"name":"only","channel_ids":[],"expected_channel_ids":[%d]}`, ch.ID), 200)
				check(remaining)
				edit(grant, 200)
			case "mixed":
				remaining = []uint64{shared.ID}
				edit(fmt.Sprintf(`{"name":"mixed","channel_ids":[%d,%d],"expected_channel_ids":[]}`, shared.ID, ch.ID), 200)
			case "legacy":
				edit(`{"name":"stale","channel_ids":[],"expected_channel_ids":[]}`, 409)
				edit(`{"name":"legacy","expected_channel_ids":null}`, 200)
			}
			loginRequest(t, r, ticket, "DELETE", path, "", 200)
			check(remaining)
			if state == "only" {
				edit(`{"name":"stale","channel_ids":[],"expected_channel_ids":null}`, 409)
				edit(fmt.Sprintf(`{"name":"stale","channel_ids":[],"expected_channel_ids":[%d]}`, ch.ID), 409)
				check(remaining)
			}
		})
	}
}
