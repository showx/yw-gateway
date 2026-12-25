package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type integrationJSON map[string]any

func integrationApp(t *testing.T) *App {
	t.Helper()
	if os.Getenv("YW_TEST_MYSQL") != "1" {
		t.Skip("requires isolated test MySQL")
	}
	db := testDatabase(t)
	box, err := secretBox(random(32))
	if err != nil {
		t.Fatal(err)
	}
	a := newApp(db, Config{Port: 27831, Timeout: 10, Concurrency: 2, Timezone: "Asia/Shanghai"}, db.NowFunc().Location(), box)
	t.Cleanup(a.client.CloseIdleConnections)
	return a
}

func readIntegration[T any](t *testing.T, data []byte) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatalf("invalid response: %v", err)
	}
	return v
}

// All external calls in these tests go to a loopback fixture. The admin
// cookie follows normal browser path rules, never sent to /v1 or the provider.
func TestIntegrationHTTP(t *testing.T) {
	a := integrationApp(t)
	var upstreamCalls atomic.Int32
	upstreamSecret := "provider-" + token()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/v1/models" {
			if r.Header.Get("Authorization") != "Bearer "+upstreamSecret || r.Header.Get("Cookie") != "" {
				t.Error("wrong model discovery credentials")
			}
			fmt.Fprint(w, `{"data":[{"id":"model-two"},{"id":"model-one"},{"id":"model-two"}]}`)
			return
		}
		upstreamCalls.Add(1)
		var req struct {
			Model  string
			Stream bool
		}
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer "+upstreamSecret || r.Header.Get("Cookie") != "" || r.Header.Get("X-Request-Id") == "" || json.NewDecoder(r.Body).Decode(&req) != nil || req.Model != "model-one" {
			t.Error("unsafe headers or incorrect model mapping")
			w.WriteHeader(400)
			return
		}
		switch {
		case r.URL.Path == "/v1/chat/completions" && !req.Stream:
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"choices":[{"message":{"content":"OK"}}],"usage":{"prompt_tokens":31,"completion_tokens":5}}`)
		case r.URL.Path == "/v1/responses" && req.Stream:
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\n")
			w.(http.Flusher).Flush()
			fmt.Fprint(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":65,\"output_tokens\":10}}}\n\n")
		default:
			t.Error("unexpected upstream route")
			w.WriteHeader(404)
		}
	}))
	defer upstream.Close()
	s := httptest.NewServer(a.router())
	defer s.Close()
	client := s.Client()
	client.Timeout = 10 * time.Second
	client.Jar, _ = cookiejar.New(nil)
	send := func(method, path, key string, body any, want int) []byte {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequest(method, s.URL+path, bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != want {
			var problem struct{ Error any }
			_ = json.Unmarshal(b, &problem)
			t.Fatalf("%s %s: got %d, want %d (%v)", method, path, res.StatusCode, want, problem.Error)
		}
		if bytes.Contains(b, []byte(upstreamSecret)) {
			t.Fatal("upstream credential exposed")
		}
		if strings.HasPrefix(path, "/v1/") && res.Header.Get("X-Request-Id") == "" {
			t.Fatal("missing request id")
		}
		return b
	}
	admin := func(method, path string, body any, want int) []byte {
		t.Helper()
		return send(method, "/admin/api/"+path, "", body, want)
	}

	send("GET", "/health", "", nil, 200)
	admin("GET", "employees", nil, 401)
	admin("GET", "network", nil, 401)
	admin("POST", "network/probe", nil, 401)
	if readIntegration[integrationJSON](t, admin("GET", "session", nil, 200))["setup"] != true {
		t.Fatal("not a fresh instance")
	}
	credentials := integrationJSON{"password": token()}
	admin("POST", "setup", integrationJSON{"password": "short"}, 400)
	admin("POST", "setup", credentials, 200)
	admin("POST", "setup", credentials, 409)
	admin("GET", "dashboard", nil, 200)
	admin("POST", "logout", nil, 200)
	admin("GET", "employees", nil, 401)
	admin("POST", "login", integrationJSON{"password": "wrong"}, 401)
	admin("POST", "login", credentials, 200)
	if readIntegration[integrationJSON](t, admin("GET", "session", nil, 200))["authenticated"] != true {
		t.Fatal("cookie session not active")
	}

	ch := integrationJSON{"name": "测试渠道", "base_url": upstream.URL + "/v1", "api_key": upstreamSecret, "enabled": true, "priority": 5}
	admin("POST", "channels", ch, 200)
	channels := readIntegration[[]Channel](t, admin("GET", "channels", nil, 200))
	if len(channels) != 1 || channels[0].ID == 0 || !channels[0].HasKey {
		t.Fatal("missing channel")
	}
	discovered := readIntegration[struct{ Models []string }](t, admin("GET", fmt.Sprintf("channels/%d/models", channels[0].ID), nil, 200))
	if strings.Join(discovered.Models, ",") != "model-one,model-two" {
		t.Fatal("model discovery failed")
	}
	var stored Channel
	if err := a.db.First(&stored, channels[0].ID).Error; err != nil || stored.Secret == "" || stored.Secret == upstreamSecret {
		t.Fatal("missing or unencrypted upstream key")
	}
	model := integrationJSON{"name": "team", "channel_id": channels[0].ID, "upstream_model": "model-one", "input_price": 2, "output_price": 6, "enabled": true}
	admin("POST", "models", model, 200)
	model["name"] = "private"
	admin("POST", "models", model, 200)
	admin("DELETE", fmt.Sprintf("channels/%d", channels[0].ID), nil, 409)

	employee := integrationJSON{"name": "测试员工", "enabled": true, "models": []string{"team"}, "quota": 1}
	created := readIntegration[struct {
		ID  uint64
		Key string
	}](t, admin("POST", "employees", employee, 200))
	if created.ID == 0 || !strings.HasPrefix(created.Key, "sk-yw-") {
		t.Fatal("employee or default key not created")
	}
	employeePath := fmt.Sprintf("employees/%d", created.ID)
	second := readIntegration[map[string]string](t, admin("POST", employeePath+"/keys", integrationJSON{"name": "IDE"}, 200))["key"]
	if second == created.Key || !strings.HasPrefix(second, "sk-yw-") {
		t.Fatal("extra key missing or duplicated")
	}
	send("GET", "/v1/models", "", nil, 401)
	list := readIntegration[struct{ Data []struct{ ID string } }](t, send("GET", "/v1/models", created.Key, nil, 200))
	if len(list.Data) != 1 || list.Data[0].ID != "team" {
		t.Fatal("model permissions ignored")
	}
	send("POST", "/v1/chat/completions", second, integrationJSON{"model": "private"}, 404)
	chat := integrationJSON{"model": "team", "messages": []integrationJSON{{"role": "user", "content": "private-prompt"}}}
	normal := send("POST", "/v1/chat/completions", created.Key, chat, 200)
	if !bytes.Contains(normal, []byte(`"content":"OK"`)) {
		t.Fatal("chat response missing")
	}
	stream := send("POST", "/v1/responses", second, integrationJSON{"model": "team", "input": "private-prompt", "stream": true}, 200)
	if !bytes.Contains(stream, []byte("event: response.completed")) || !bytes.Contains(stream, []byte(`"delta":"hi"`)) {
		t.Fatal("SSE stream broken")
	}

	// First call = (31*2 + 5*6) / 1e6. Second = (65*2 + 10*6) / 1e6.
	const expected = 0.000282
	logs := admin("GET", fmt.Sprintf("logs?employee_id=%d&model=team&status=success", created.ID), nil, 200)
	dashboard := admin("GET", "dashboard", nil, 200)
	employees := admin("GET", "employees", nil, 200)
	for _, b := range [][]byte{employees, dashboard, logs} {
		for _, s := range []string{created.Key, second, digest(created.Key), digest(second), "private-prompt"} {
			if bytes.Contains(b, []byte(s)) {
				t.Fatal("secret or request content in management response")
			}
		}
	}
	history := readIntegration[struct {
		Total int
		Items []logView
	}](t, logs)
	if history.Total != 2 || len(history.Items) != 2 || history.Items[0].Cost != 0.00019 || history.Items[1].Cost != 0.000092 || history.Items[0].KeyID == history.Items[1].KeyID || history.Items[0].RequestID == history.Items[1].RequestID {
		t.Fatal("incorrect per-key costs or request ids")
	}
	for _, call := range history.Items {
		if call.Estimated || call.Channel != "测试渠道" || call.Status != 200 ||
			call.ChannelID != channels[0].ID || call.AuthType != "api_key" || call.UpstreamModel != "model-one" {
			t.Fatal("wrong stored usage")
		}
		diag := call.Timing
		if diag == nil || diag.AttemptCount != 1 || len(diag.Attempts) != 1 || diag.Probe != nil ||
			diag.TotalMS != diag.AuthMS+diag.BodyMS+diag.RouteMS+diag.ReserveMS+diag.ForwardMS ||
			diag.Attempts[0].Status != 200 || diag.Attempts[0].FirstByteMS == nil || diag.Attempts[0].ChannelID != call.ChannelID {
			t.Fatalf("missing or inconsistent log timing: %+v", diag)
		}
	}
	if history.Items[0].Timing.FirstOutputMS == nil || history.Items[1].Timing.FirstOutputMS != nil {
		t.Fatal("distinguish streamed output from a buffered JSON response")
	}
	dash := readIntegration[integrationJSON](t, dashboard)
	for k, v := range map[string]float64{"today_tokens": 111, "today_requests": 2, "today_cost": expected, "month_cost": expected, "active_employees": 1, "active_keys": 2, "active_channels": 1, "active_models": 2} {
		if dash[k] != v {
			t.Errorf("dashboard %s: got %v, want %v", k, dash[k], v)
		}
	}
	for k, n := range map[string]int{"trend": 14, "employees": 1, "teams": 1, "models": 1, "keys": 2} {
		rows, ok := dash[k].([]any)
		if !ok || len(rows) != n {
			t.Errorf("dashboard %s expected %d rows", k, n)
		}
	}
	es := readIntegration[[]employeeView](t, employees)
	if len(es) != 1 || len(es[0].Keys) != 2 || es[0].MonthSpent != expected || es[0].DaySpent != expected || es[0].WeekSpent != expected || es[0].TotalSpent != expected {
		t.Fatal("employee usage not aggregated across both keys")
	}
	for _, capName := range []string{"quota", "weekly_quota", "daily_quota", "total_quota"} {
		employee[capName] = expected
		admin("PUT", employeePath, employee, 200)
		send("POST", "/v1/chat/completions", second, chat, 429)
		delete(employee, capName)
	}
	failures := readIntegration[struct {
		Total int
		Items []logView
	}](t, admin("GET", "logs?status=error&size=1", nil, 200))
	if failures.Total != 4 || len(failures.Items) != 1 || failures.Items[0].Cost != 0 || failures.Items[0].Status != 429 {
		t.Fatal("denied calls should be logged, uncharged and paginated")
	}
	keyPath := fmt.Sprintf("keys/%d", history.Items[1].KeyID)
	admin("PUT", keyPath, integrationJSON{"enabled": false}, 200)
	send("GET", "/v1/models", created.Key, nil, 401)
	send("GET", "/v1/models", second, nil, 200)
	admin("PUT", keyPath, integrationJSON{"enabled": true}, 200)
	send("GET", "/v1/models", created.Key, nil, 200)
	admin("DELETE", keyPath, nil, 200)
	send("GET", "/v1/models", created.Key, nil, 401)
	employee["enabled"] = false
	admin("PUT", employeePath, employee, 200)
	send("POST", "/v1/chat/completions", second, chat, 401)
	if upstreamCalls.Load() != 2 {
		t.Fatal("blocked request reached provider")
	}
	newPassword := token()
	admin("POST", "password", integrationJSON{"old_password": credentials["password"], "password": newPassword}, 200)
	admin("GET", "dashboard", nil, 401)
	admin("POST", "login", credentials, 401)
	admin("POST", "login", integrationJSON{"password": newPassword}, 200)
}

func TestIntegrationRestart(t *testing.T) {
	a := integrationApp(t)
	record := Call{RequestID: token(), Held: 1234}
	if err := a.db.Create(&record).Error; err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := migrate(a.db); err != nil {
			t.Fatal(err)
		}
		if err := recoverHolds(a.db); err != nil {
			t.Fatal(err)
		}
	}
	var actual Call
	if err := a.db.First(&actual, record.ID).Error; err != nil {
		t.Fatal(err)
	}
	if actual.Status != 503 || actual.Held != 0 || actual.Amount != 0 || !actual.Estimated || !actual.Uncertain || !actual.InputEstimated || !actual.OutputEstimated {
		t.Fatalf("bad recovery %+v", actual)
	}
}

// Keep every accepted request in flight until all competitors have tried to
// reserve. Two independent keys must respect the same employee's remaining
// quota even under simultaneous MySQL transactions.
func TestIntegrationReserve(t *testing.T) {
	a := integrationApp(t)
	const attempts = 12
	route := Route{Name: "team", Channel: "loopback", InputPrice: 1, OutputPrice: 1}
	for _, scenario := range []struct {
		name     string
		limit    int64
		accepted int
	}{
		{"one_budget", 150000, 1},
		{"two_concurrent", 0, 2},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			e := Employee{Name: scenario.name, Enabled: true, Monthly: scenario.limit, Models: []string{"team"}}
			if err := a.db.Create(&e).Error; err != nil {
				t.Fatal(err)
			}
			var keys [2]*Principal
			for i := range keys {
				secret, err := createKey(a.db, e.ID, fmt.Sprintf("client-%d", i))
				if err != nil {
					t.Fatal(err)
				}
				keys[i], err = a.authorize(secret)
				if err != nil {
					t.Fatal(err)
				}
			}
			type answer struct {
				finish func(Usage)
				status int
				err    error
			}
			start := make(chan struct{})
			results := make(chan answer, attempts)
			for i := 0; i < attempts; i++ {
				go func(i int) {
					<-start
					f, status, err := a.reserve(keys[i%2], []Route{route}, 100, 50, fmt.Sprintf("%s-%d", scenario.name, i))
					results <- answer{f, status, err}
				}(i)
			}
			close(start)
			var finishes []func(Usage)
			for i := 0; i < attempts; i++ {
				res := <-results
				if res.err == nil && res.finish != nil {
					finishes = append(finishes, res.finish)
				} else if res.err == nil || res.status != 429 || res.finish != nil {
					t.Errorf("unexpected reservation status %d, error %v", res.status, res.err)
				}
			}
			if len(finishes) != scenario.accepted {
				t.Fatalf("got %d accepted requests, want %d", len(finishes), scenario.accepted)
			}
			snapshot := func(wantActive, wantAmount int64) {
				t.Helper()
				var totals struct{ Active, Held, Spent int64 }
				err := a.db.Model(&Call{}).Where("employee_id = ?", e.ID).Select("SUM(status=0) AS active, SUM(held) AS held, SUM(amount) AS spent").Scan(&totals).Error
				if err != nil || totals.Active != wantActive || totals.Held != wantActive*150000 || totals.Spent != wantAmount {
					t.Fatalf("reservation mismatch %+v, error %v", totals, err)
				}
			}
			snapshot(int64(scenario.accepted), 0)
			for _, finish := range finishes {
				finish(Usage{Route: route, Status: 200, Input: 12, Output: 3})
				finish(Usage{Route: route, Status: 200, Input: 100, Output: 50})
			}
			cost := int64(scenario.accepted) * 15000
			snapshot(0, cost)
			// A smaller request should fit after replacing holds with actual usage.
			f, _, err := a.reserve(keys[0], []Route{route}, 50, 20, scenario.name+"-retry")
			if err != nil {
				t.Fatal(err)
			}
			f(Usage{Route: route, Status: 502, Error: "mock rejection"})
			snapshot(0, cost)
			if err := a.db.Model(&EmployeeKey{}).Where("id = ?", keys[0].KeyID).Update("enabled", false).Error; err != nil {
				t.Fatal(err)
			}
			if _, status, err := a.reserve(keys[0], []Route{route}, 50, 20, scenario.name+"-revoked"); err == nil || status != 403 {
				t.Fatal("revocation between authentication and reservation was ignored")
			}
		})
	}
}
