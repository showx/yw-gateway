package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestEmployeeChannelRoutes(t *testing.T) {
	a := integrationApp(t)
	router := a.router()
	create := func(row any) {
		t.Helper()
		if err := a.db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	primary := Channel{Name: "primary", Priority: 10, Enabled: true, BaseURL: "https://primary.invalid/v1", Secret: a.seal("primary")}
	backup := Channel{Name: "backup", Enabled: true, BaseURL: "https://backup.invalid/v1", Secret: a.seal("backup")}
	chat := Channel{Name: "chat", AuthType: "chatgpt", ChatProfile: "test-profile", Enabled: true}
	create(&primary)
	create(&backup)
	create(&chat)
	create(&[]Model{
		{ChannelID: primary.ID, Name: "shared", UpstreamModel: "first", Enabled: true},
		{ChannelID: primary.ID, Name: "primary-only", Enabled: true},
		{ChannelID: backup.ID, Name: "shared", UpstreamModel: "second", Enabled: true},
		{ChannelID: backup.ID, Name: "disabled", Enabled: false},
		{ChannelID: chat.ID, Name: "personal", UpstreamModel: "text", Enabled: true},
		{ChannelID: chat.ID, Name: "shared", UpstreamModel: "text-two", Enabled: true},
	})
	employee := Employee{Name: "tester", Enabled: true, Models: []string{"shared", "personal"}}
	create(&employee)
	key, err := createKey(a.db, employee.ID, "client")
	if err != nil {
		t.Fatal(err)
	}
	ticket := token()
	a.sessions[digest(ticket)] = time.Now().Add(time.Minute)
	grant := func(ids ...uint64) {
		t.Helper()
		body, err := json.Marshal(integrationJSON{"name": employee.Name, "enabled": true, "channel_ids": append([]uint64{}, ids...)})
		if err != nil {
			t.Fatal(err)
		}
		loginRequest(t, router, ticket, "PUT", fmt.Sprintf("employees/%d", employee.ID), string(body), 200)
	}
	lan := net.IPv4(10, 1, 2, 3).String()
	const local = "127.0.0.1"
	request := func(ip, method, path, body string, status int) []byte {
		t.Helper()
		host := net.IPv4(10, 1, 2, 4).String()
		if ip == local {
			host = local
		}
		req := httptest.NewRequest(method, "http://"+host+":27831/v1/"+path, strings.NewReader(body))
		req.RemoteAddr = ip + ":43521"
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s from %s returned %d, want %d", path, ip, w.Code, status)
		}
		return w.Body.Bytes()
	}
	list := func(ip string, want ...string) {
		t.Helper()
		data := request(ip, "GET", "models", "", 200)
		result := readIntegration[struct{ Data []struct{ ID string } }](t, data)
		var got []string
		for _, row := range result.Data {
			got = append(got, row.ID)
		}
		slices.Sort(got)
		if result.Data == nil || !slices.Equal(got, want) {
			t.Fatalf("models from %s: got %v, want %v", ip, got, want)
		}
	}
	shared := func() (*Principal, []Route) {
		t.Helper()
		p, err := a.authorize(key)
		if err != nil {
			t.Fatal(err)
		}
		routes, err := a.routes(p, "shared")
		if err != nil {
			t.Fatal(err)
		}
		return p, routes
	}

	// A legacy model allowlist still restricts API channels and keeps ChatGPT local.
	list(lan, "shared")
	list(local, "personal", "shared")
	grant(chat.ID)
	list(lan, "personal", "shared")
	chatUser, routes := shared()
	if len(routes) != 1 || routes[0].ChannelID != chat.ID || !routes[0].ChatLAN {
		t.Fatal("explicit ChatGPT permission did not isolate the shared alias")
	}
	create(&Model{ChannelID: chat.ID, Name: "new", Enabled: true})
	list(lan, "new", "personal", "shared")
	grant()
	if finish, status, err := a.reserve(chatUser, routes, 10, 10, "revoked-chat"); finish != nil || err == nil || status != 403 {
		t.Fatalf("revoked ChatGPT channel was not rejected: status %d, error %v", status, err)
	}
	grant(chat.ID)
	if err := a.db.Model(&chat).Update("enabled", false).Error; err != nil {
		t.Fatal(err)
	}
	list(lan)

	// Revoke only the fallback between route lookup and the transaction.
	grant(primary.ID, backup.ID)
	list(lan, "primary-only", "shared")
	p, candidates := shared()
	if len(candidates) != 2 || candidates[0].ChannelID != primary.ID || candidates[1].ChannelID != backup.ID {
		t.Fatal("expected both authorized API channels in priority order")
	}
	grant(primary.ID)
	if finish, status, err := a.reserve(p, candidates, 10, 10, "revoked-fallback"); finish != nil || err == nil || status != 403 {
		t.Fatalf("revoked fallback was not rejected: status %d, error %v", status, err)
	}

	// A lower-priority channel must win when it is the only permitted route.
	grant(backup.ID)
	list(lan, "shared")
	calls := 0
	a.client.Transport = breakerTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		defer r.Body.Close()
		var body struct{ Model string }
		if r.URL.Host != "backup.invalid" || r.Header.Get("Authorization") != "Bearer backup" ||
			json.NewDecoder(r.Body).Decode(&body) != nil || body.Model != "second" {
			t.Error("request escaped the authorized channel")
		}
		w := httptest.NewRecorder()
		w.Header().Set("Content-Type", "application/json")
		w.WriteString(`{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
		return w.Result(), nil
	})
	const body = `{"model":"shared","messages":[{"role":"user","content":"hello"}]}`
	request(lan, "POST", "chat/completions", body, 200)
	grant()
	list(local)
	list(lan)
	request(lan, "POST", "chat/completions", body, 404)
	if calls != 1 {
		t.Fatalf("got %d upstream calls, want one", calls)
	}
}
