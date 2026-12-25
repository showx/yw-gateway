package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCacheBilling(t *testing.T) {
	r := Route{Name: "alias", UpstreamModel: "gpt-6.3-astra", InputPrice: 8, OutputPrice: 40}
	for _, tc := range []struct {
		name string
		u    Usage
		want int64
	}{
		{"no cache", Usage{Input: 100000, Output: 1000}, 840000000},
		{"90 percent read", Usage{Input: 100000, CacheRead: 90000, Output: 1000}, 156000000},
		{"read and write", Usage{Input: 100000, CacheRead: 80000, CacheWrite: 10000, Output: 1000}, 252000000},
		{"all written", Usage{Input: 100000, CacheWrite: 100000}, 1000000000},
		{"partial", Usage{Input: 23197323, InputEstimated: true, Output: 3}, 120000},
		{"known cached input", Usage{Input: 20, CacheRead: 10, Output: 42, OutputEstimated: true}, 84000},
		{"unknown counters", Usage{Input: 23197323, Output: 10, Estimated: true}, 0},
		{"overlap", Usage{Input: 42, CacheRead: 41, CacheWrite: 2, Output: 1}, 40000},
		{"negative read", Usage{Input: 42, CacheRead: -1}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.u.excludeEstimates()
			if got := r.prices().charge(tc.u); got != tc.want {
				t.Fatalf("charge %d, want %d", got, tc.want)
			}
			if tc.u.Estimated && !tc.u.Uncertain {
				t.Fatal("missing counters must be reviewable")
			}
		})
	}
	free, manual := 0.0, 0.75
	r.CacheReadPrice, r.CacheWritePrice = &free, &manual
	if got := r.prices().charge(Usage{Input: 900, CacheRead: 800, CacheWrite: 100}); got != 75000 {
		t.Fatal("manual prices ignored", got)
	}
	if read, write := cachePrices("unknown", 8, nil, nil); read != 8 || write != 8 {
		t.Fatal("unknown model should keep its input rate")
	}
	if read, write := cachePrices("gpt-6.2-sol", 0, nil, nil); read != 0 || write != 0 {
		t.Fatal("free route became paid")
	}
	if read, write := cachePrices("gpt-6.2-sol", 2, nil, nil); read != 0.1 || write != 2.5 {
		t.Fatal("incorrect Sol prices", read, write)
	}
	if read, write := cachePrices("gpt-6-astra", 10, nil, nil); read != 1 || write != 12.5 {
		t.Fatal("incorrect Astra prices", read, write)
	}
	if read, write := cachePrices("gpt-6.3-astra", 8, nil, &free); read != 0.4 || write != 0 {
		t.Fatal("an override changed the other rate", read, write)
	}
	p := tokenPrices{input: 0.00025, read: 0.00025}
	if got := p.charge(Usage{Input: 2, CacheRead: 1}); got != 1 {
		t.Fatal("round only once after adding both buckets", got)
	}
}

func TestCachePriceUpgradeMySQL(t *testing.T) {
	db := testDatabase(t)
	for _, column := range []string{"CacheReadPrice", "CacheWritePrice"} {
		if err := db.Migrator().DropColumn(&Model{}, column); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Exec(`INSERT INTO models (channel_id,name,upstream_model,enabled,input_price,output_price)
		VALUES (1,'alias','gpt-6.3-astra',true,8,40),(2,'alias','gpt-6.3-astra',true,0,0)`).Error; err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := migrate(db); err != nil {
			t.Fatal(err)
		}
		var rows []Model
		if err := db.Order("channel_id").Find(&rows).Error; err != nil || len(rows) != 2 {
			t.Fatalf("missing routes: %+v %v", rows, err)
		}
		for i, m := range rows {
			read, write := cachePrices(m.UpstreamModel, m.InputPrice, m.CacheReadPrice, m.CacheWritePrice)
			if m.CacheReadPrice != nil || m.CacheWritePrice != nil || read != []float64{0.4, 0}[i] ||
				write != []float64{10, 0}[i] || m.OutputPrice != []float64{40, 0}[i] {
				t.Fatalf("legacy route changed: %+v", m)
			}
		}
	}
}

// Use the real model configuration, routing, SSE, settlement and log paths.
// No network calls or upstream credentials are needed.
func TestCacheSettlementMySQL(t *testing.T) {
	a := integrationApp(t)
	a.network.running = true
	ch := Channel{Name: "test", Protocol: "openai", AuthType: "chatgpt", ChatProfile: "test", Enabled: true}
	if err := a.db.Create(&ch).Error; err != nil {
		t.Fatal(err)
	}
	e := Employee{Name: "test", Enabled: true, ChannelIDs: []uint64{ch.ID}}
	if err := a.db.Create(&e).Error; err != nil {
		t.Fatal(err)
	}
	key, err := createKey(a.db, e.ID, "test")
	if err != nil {
		t.Fatal(err)
	}
	h := a.router()
	ticket := token()
	a.sessions[digest(ticket)] = time.Now().Add(time.Minute)
	admin := func(method, path, body string, status int) []byte {
		t.Helper()
		return loginRequest(t, h, ticket, method, path, body, status)
	}
	model := func(extra string) string {
		return fmt.Sprintf(`{"channel_id":%d,"enabled":true,"name":"alias","upstream_model":"gpt-6.3-astra","input_price":8,"output_price":40%s}`, ch.ID, extra)
	}
	admin("POST", "models", model(`,"cache_read_price":-1`), 400)
	admin("POST", "models", model(`,"cache_write_price":1.0000001`), 400)
	admin("POST", "models", model(""), 200)
	list := readIntegration[[]struct {
		Model
		Read  float64 `json:"effective_cache_read_price"`
		Write float64 `json:"effective_cache_write_price"`
	}](t, admin("GET", "models", "", 200))
	if len(list) != 1 || list[0].Read != 0.4 || list[0].Write != 10 || list[0].CacheReadPrice != nil {
		t.Fatalf("incorrect default prices %+v", list)
	}
	path := fmt.Sprintf("models/%d", list[0].ID)
	send := func(input, events string) Call {
		t.Helper()
		a.codexRequest = func(context.Context, string, string, []byte, http.Header) (*http.Response, error) {
			return nativeResponse(200, "text/event-stream", events), nil
		}
		body := `{"model":"alias","stream":true,"input":[{"role":"user","content":"` + input + `"}]}`
		req := httptest.NewRequest("POST", "http://127.0.0.1:27831/v1/responses", strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:5010"
		req.Header.Set("Authorization", "Bearer "+key)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var c Call
		if err := a.db.First(&c, "request_id=?", rec.Header().Get("X-Request-Id")).Error; err != nil || c.Held != 0 {
			t.Fatalf("not settled: %+v %v", c, err)
		}
		return c
	}
	const completed = "data: " + `{"type":"response.completed","response":{"usage":{"input_tokens":100000,"input_tokens_details":{"cached_tokens":90000},"output_tokens":1000}}}` + "\n\n"
	first := send("hi", completed)
	if first.Status != 200 || first.Amount != 156000000 || first.InputTokens != 100000 || first.CacheReadTokens != 90000 ||
		first.CacheReadPrice == nil || *first.CacheReadPrice != 0.4 || first.CacheWritePrice == nil || *first.CacheWritePrice != 10 || first.Estimated {
		t.Fatalf("incorrect cache settlement %+v", first)
	}
	admin("PUT", path, model(`,"cache_read_price":0,"cache_write_price":1.2`), 200)
	admin("PUT", path, model(""), 200) // An older client must not wipe the overrides.
	if c := send("hi", completed); c.Amount != 120000000 || c.CacheReadPrice == nil || *c.CacheReadPrice != 0 || c.CacheWritePrice == nil || *c.CacheWritePrice != 1.2 {
		t.Fatalf("override lost %+v", c)
	}
	admin("PUT", path, model(`,"cache_read_price":null,"cache_write_price":null`), 200)
	if c := send("hi", completed); c.Amount != first.Amount {
		t.Fatalf("could not reset automatic prices %+v", c)
	}
	const started = "data: " + `{"type":"response.created","response":{"usage":null}}` + "\n\n"
	failed := send("data:image/png;base64,"+strings.Repeat("A", 1<<20), started)
	if failed.Status != 502 || failed.Amount != 0 || failed.Overage != 0 || failed.InputTokens != 0 || failed.OutputTokens != 0 ||
		!failed.InputEstimated || !failed.OutputEstimated || !failed.Uncertain || !failed.Estimated {
		t.Fatalf("large truncated stream billed %+v", failed)
	}
	partial := send("hi", "data: "+`{"type":"response.completed","response":{"usage":{"output_tokens":3}}}`+"\n\n")
	if partial.Amount != 120000 || partial.InputTokens != 0 || !partial.InputEstimated || partial.OutputEstimated || !partial.Uncertain {
		t.Fatalf("partial charge %+v", partial)
	}
	logs := readIntegration[struct {
		Items   []logView
		Summary UsageTotals
	}](t, admin("GET", "logs", "", 200))
	if len(logs.Items) != 5 || logs.Summary.Cost != 0.43212 || logs.Summary.Tokens != 303003 ||
		logs.Summary.Review != 2 || logs.Summary.EstimatedCost != 0 || logs.Summary.CacheReadTokens != 270000 {
		t.Fatalf("bad billing report %+v", logs.Summary)
	}
}
