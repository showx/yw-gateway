package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestImportValidation(t *testing.T) {
	for _, tc := range [][]modelChoice{nil, make([]modelChoice, 101), {{" ", "m"}}, {{"m", strings.Repeat("汉", 51)}}, {{"ok", "model 1"}}, {{"a", "m"}, {" a", "n"}}, {{"a", "m"}, {"b", "m"}}} {
		if _, err := prepareImport(4, tc); err == nil {
			t.Fatal("invalid choices accepted")
		}
	}
	if rows, err := prepareImport(4, []modelChoice{{" alias ", "upstream"}}); err != nil || len(rows) != 1 || rows[0].Name != "alias" || !rows[0].Enabled || rows[0].ChannelID != 4 {
		t.Fatal("valid choice rejected")
	}
}

func TestChannelActions(t *testing.T) {
	a := integrationApp(t)
	r := a.router()
	v := token()
	a.sessions[digest(v)] = time.Now().Add(time.Minute)
	ch := Channel{Name: "Personal", AuthType: "chatgpt", ChatProfile: "test-profile", Enabled: true, Priority: 6, WindowData: "snapshot"}
	if err := a.db.Create(&ch).Error; err != nil {
		t.Fatal(err)
	}
	endpoint := fmt.Sprintf("channels/%d/", ch.ID)
	call := func(method, path, body string, code int) []byte {
		return loginRequest(t, r, v, method, path, body, code)
	}
	create := call("POST", "channels", `{"name":"Team","base_url":"https://example.net/v1","api_key":"dummy","enabled":true}`, 200)
	team := readIntegration[struct{ ID uint64 }](t, create).ID
	if team == 0 {
		t.Fatal("missing channel id")
	}
	if err := a.db.Create(&Model{Name: "shared", UpstreamModel: "s", ChannelID: team, Enabled: true}).Error; err != nil {
		t.Fatal(err)
	}
	loginRequest(t, r, "missing", "PUT", endpoint+"enabled", `{"enabled":false}`, 401)
	call("PUT", endpoint+"enabled", "{}", 400)
	call("PUT", endpoint+"enabled", `{"enabled":false,"name":"wrong"}`, 200)
	call("PUT", endpoint+"enabled", `{"enabled":false}`, 200)
	var after Channel
	if e := a.db.First(&after, ch.ID).Error; e != nil || after.Enabled || after.ChatProfile != ch.ChatProfile || after.WindowData != ch.WindowData || after.Priority != ch.Priority || after.Name != ch.Name {
		t.Fatal("toggle changed unrelated data")
	}
	call("PUT", endpoint+"enabled", `{"enabled":true}`, 200)
	path := endpoint + "models/import"
	valid := `{"models":[{"name":"my-model","upstream_model":"alpha","input_price":88,"channel_id":99},{"name":"beta","upstream_model":"beta"}]}`
	loginRequest(t, r, "missing", "POST", path, valid, 401)
	call("POST", fmt.Sprintf("channels/%d/models/import", team), valid, 409)
	call("POST", path, `{"models":[]}`, 400)
	resp := call("POST", path, valid, 200)
	if readIntegration[struct{ Added int }](t, resp).Added != 2 {
		t.Fatal("unexpected response")
	}
	call("POST", path, valid, 409)
	call("POST", path, `{"models":[{"name":"new","upstream_model":"gamma"},{"name":"my-model","upstream_model":"another"}]}`, 409)
	call("POST", path, `{"models":[{"name":"new","upstream_model":"gamma"},{"name":"new2","upstream_model":"beta"}]}`, 409)
	var rows []Model
	if e := a.db.Order("id").Where("channel_id=?", ch.ID).Find(&rows).Error; e != nil || len(rows) != 2 || rows[0].Name != "my-model" || rows[0].InputPrice != 0 || !rows[1].Enabled {
		t.Fatal("expected two personal models only")
	}
	routes, err := a.routes(&Principal{Local: false}, "")
	if err != nil || len(routes) != 1 || routes[0].Name != "shared" {
		t.Fatal("wrong LAN visibility")
	}
	routes, err = a.routes(&Principal{Local: true}, "")
	if err != nil || len(routes) != 3 {
		t.Fatal("wrong local visibility")
	}
	call("POST", path, `{"models":[{"name":"shared","upstream_model":"gamma"}]}`, 200)
	routes, err = a.routes(&Principal{ChannelIDs: []uint64{ch.ID}}, "shared")
	if err != nil || len(routes) != 1 || routes[0].ChannelID != ch.ID || routes[0].UpstreamModel != "gamma" {
		t.Fatal("same alias on another channel changed the assigned route")
	}
}
