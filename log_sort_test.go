package main

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"math"
	"net/http"
	"os"
	"slices"
	"strconv"
	"testing"
	"time"
)

func logSortFixture(t *testing.T) (*App, http.Handler, string) {
	t.Helper()
	a := integrationApp(t)
	t.Chdir(t.TempDir())
	if err := os.Mkdir(".private", 0700); err != nil {
		t.Fatal(err)
	}
	h := a.router()
	ticket := token()
	a.sessions[digest(ticket)] = time.Now().Add(time.Minute)
	return a, h, ticket
}

type logSortItem struct {
	RequestID           string   `json:"request_id"`
	OutputTPS           *float64 `json:"output_tps"`
	CacheHitRate        *float64 `json:"cache_hit_rate"`
	CachedInputTokens   *int64   `json:"cached_input_tokens"`
	CacheWriteTokens    int64    `json:"cache_write_tokens"`
	UncachedInputTokens *int64   `json:"uncached_input_tokens"`
}

// Fetch two rows per page so equal values straddle page boundaries. CSV must
// return all matching rows in the same order, even with page parameters.
func checkLogOrder(t *testing.T, h http.Handler, ticket, sort string, want []string, summary UsageTotals) ([][]string, map[string]logSortItem) {
	t.Helper()
	query := "?key_id=1&size=2" + sort
	items := make(map[string]logSortItem)
	for offset := 0; offset < len(want); offset += 2 {
		path := fmt.Sprintf("logs%s&page=%d", query, offset/2+1)
		got := readIntegration[struct {
			Total   int
			Summary UsageTotals
			Items   []logSortItem
		}](t, loginRequest(t, h, ticket, "GET", path, "", 200))
		if got.Total != len(want) || got.Summary != summary {
			t.Fatalf("%s: unexpected total %d or summary %+v", path, got.Total, got.Summary)
		}
		var ids []string
		for _, item := range got.Items {
			ids = append(ids, item.RequestID)
			items[item.RequestID] = item
		}
		if page := want[offset:min(offset+2, len(want))]; !slices.Equal(ids, page) {
			t.Fatalf("%s: got %v, want %v", path, ids, page)
		}
	}

	data := loginRequest(t, h, ticket, "GET", "logs/export"+query+"&page=2", "", 200)
	rows, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
	if err != nil || len(rows) == 0 || len(rows[0]) < 2 {
		t.Fatalf("%s: invalid CSV: %v", query, err)
	}
	var ids []string
	for _, row := range rows[1:] {
		ids = append(ids, row[1])
	}
	if !slices.Equal(ids, want) {
		t.Fatalf("%s: exported %v, want %v", query, ids, want)
	}
	return rows, items
}

func checkLogRate(t *testing.T, sort, id string, value *float64, cell string, rates map[string]float64) {
	t.Helper()
	want, ok := rates[id]
	if !ok {
		if value != nil || cell != "" {
			t.Errorf("%s: %s should have no rate in either logs or CSV", sort, id)
		}
		return
	}
	if value == nil || math.Abs(*value-want) > 1e-9 {
		t.Errorf("%s: %s expected JSON rate %g", sort, id, want)
	}
	if n, err := strconv.ParseFloat(cell, 64); err != nil || math.IsNaN(n) || math.Abs(n-want) > 1e-9 {
		t.Errorf("%s: %s exported rate %q, want %g", sort, id, cell, want)
	}
}

func TestLogDurationSortMySQL(t *testing.T) {
	a, h, ticket := logSortFixture(t)
	start := time.Date(2026, 12, 18, 0, 0, 0, 0, a.loc)
	calls := []Call{
		{KeyID: 1, RequestID: "slow", CreatedAt: start, Status: 499, DurationMs: 8501},
		{KeyID: 1, RequestID: "tie-a", CreatedAt: start.Add(2 * time.Minute), Status: 200, DurationMs: 1000},
		{KeyID: 1, RequestID: "tie-b", CreatedAt: start.Add(2 * time.Minute), Status: 200, DurationMs: 1000},
		{KeyID: 1, RequestID: "tie-old", CreatedAt: start.Add(time.Minute), Status: 200, DurationMs: 1000},
		{KeyID: 1, RequestID: "zero", CreatedAt: start.Add(3 * time.Minute), Status: 200},
		{KeyID: 1, RequestID: "pending", CreatedAt: start.Add(4 * time.Minute)},
		{KeyID: 2, RequestID: "excluded", CreatedAt: start.Add(5 * time.Minute), Status: 200, DurationMs: 99000},
	}
	if err := a.db.Create(&calls).Error; err != nil {
		t.Fatal(err)
	}

	newest := []string{"pending", "zero", "tie-b", "tie-a", "tie-old", "slow"}
	wantSummary := UsageTotals{Requests: 6, Success: 4, Failed: 1, Pending: 1, AvgMs: 2300.2}
	for _, tc := range []struct {
		sort string
		want []string
	}{
		{"", newest},
		{"&sort=", newest},
		{"&sort=duration_desc", []string{"slow", "tie-b", "tie-a", "tie-old", "zero", "pending"}},
		{"&sort=duration_asc", []string{"zero", "tie-b", "tie-a", "tie-old", "slow", "pending"}},
	} {
		checkLogOrder(t, h, ticket, tc.sort, tc.want, wantSummary)
	}
	for _, path := range []string{"logs", "logs/export"} {
		loginRequest(t, h, ticket, "GET", path+"?sort=unknown", "", 400)
	}
}

func TestLogTokenSortMySQL(t *testing.T) {
	a, h, ticket := logSortFixture(t)
	start := time.Date(2026, 12, 18, 0, 0, 0, 0, a.loc)
	later := start.Add(time.Minute)
	// Nonzero placeholders must not affect the order of unknown counts. The
	// pending call has the highest matching ID but predates the partial calls.
	calls := []Call{
		{KeyID: 1, RequestID: "tie-a", CreatedAt: start, Status: 200, InputTokens: 20, OutputTokens: 200},
		{KeyID: 1, RequestID: "tie-b", CreatedAt: start, Status: 200, InputTokens: 20, OutputTokens: 200},
		{KeyID: 1, RequestID: "zero", CreatedAt: start, Status: 200},
		{KeyID: 1, RequestID: "legacy", CreatedAt: start, Status: 200, InputTokens: 9, OutputTokens: 999, Estimated: true},
		{KeyID: 1, RequestID: "output-unknown", CreatedAt: later, Status: 200, InputTokens: 100, OutputTokens: 7000, Estimated: true, OutputEstimated: true},
		{KeyID: 1, RequestID: "input-unknown", CreatedAt: later, Status: 499, InputTokens: 3000, OutputTokens: 9, Estimated: true, InputEstimated: true},
		{KeyID: 1, RequestID: "both-unknown", CreatedAt: later, Status: 200, Estimated: true, InputEstimated: true, OutputEstimated: true},
		{KeyID: 1, RequestID: "pending", CreatedAt: start, InputTokens: 5000, OutputTokens: 5000},
		{KeyID: 2, RequestID: "excluded", CreatedAt: later, Status: 200, InputTokens: 99999, OutputTokens: 99999},
	}
	if err := a.db.Create(&calls).Error; err != nil {
		t.Fatal(err)
	}
	summary := UsageTotals{Requests: 8, Success: 6, Failed: 1, Pending: 1, Estimated: 4, InputTokens: 8149, OutputTokens: 13408, Tokens: 21557}
	for _, tc := range []struct {
		sort string
		want []string
	}{
		{"input_tokens_desc", []string{"output-unknown", "tie-b", "tie-a", "legacy", "zero", "both-unknown", "input-unknown", "pending"}},
		{"input_tokens_asc", []string{"zero", "legacy", "tie-b", "tie-a", "output-unknown", "both-unknown", "input-unknown", "pending"}},
		{"output_tokens_desc", []string{"legacy", "tie-b", "tie-a", "input-unknown", "zero", "both-unknown", "output-unknown", "pending"}},
		{"output_tokens_asc", []string{"zero", "input-unknown", "tie-b", "tie-a", "legacy", "both-unknown", "output-unknown", "pending"}},
	} {
		checkLogOrder(t, h, ticket, "&sort="+tc.sort, tc.want, summary)
	}
}

func TestLogCostSortMySQL(t *testing.T) {
	a, h, ticket := logSortFixture(t)
	start := time.Date(2026, 12, 18, 0, 0, 0, 0, a.loc)
	later := start.Add(time.Minute)
	// Adjacent integer amounts that would tie if first converted to float64.
	const base = 1 << 53
	calls := []Call{
		{KeyID: 1, RequestID: "high", CreatedAt: start, Status: 200, Amount: base + 1},
		{KeyID: 1, RequestID: "next", CreatedAt: later, Status: 200, Amount: base},
		{KeyID: 1, RequestID: "tie-a", CreatedAt: later, Status: 200, Amount: 1},
		{KeyID: 1, RequestID: "tie-b", CreatedAt: later, Status: 200, Amount: 1},
		{KeyID: 1, RequestID: "tie-old", CreatedAt: start, Status: 499, Amount: 1},
		{KeyID: 1, RequestID: "zero", CreatedAt: later, Status: 200, Overage: scale},
		{KeyID: 1, RequestID: "pending", CreatedAt: later, Held: 2 * scale},
		{KeyID: 2, RequestID: "excluded", CreatedAt: later, Status: 200, Amount: base + 2},
	}
	if err := a.db.Create(&calls).Error; err != nil {
		t.Fatal(err)
	}
	const settled = 2*base + 4
	summary := UsageTotals{
		Requests: 7, Success: 5, Failed: 1, Pending: 1, Review: 1, Unreviewed: 1,
		Cost: dollars(settled), PricedCost: dollars(settled + scale), OverageCost: 1, HeldCost: 2,
	}
	for _, tc := range []struct {
		sort string
		want []string
	}{
		{"cost_desc", []string{"high", "next", "tie-b", "tie-a", "tie-old", "zero", "pending"}},
		{"cost_asc", []string{"zero", "tie-b", "tie-a", "tie-old", "next", "high", "pending"}},
	} {
		checkLogOrder(t, h, ticket, "&sort="+tc.sort, tc.want, summary)
	}
}

func TestLogStageSortMySQL(t *testing.T) {
	a, h, ticket := logSortFixture(t)
	start := time.Date(2026, 12, 18, 0, 0, 0, 0, a.loc)
	calls := []Call{
		{RequestID: "late", Status: 499, TimingData: `{"first_output_ms":9999,"output_ms":9}`},
		{RequestID: "long", Status: 200, TimingData: `{"first_output_ms":9,"output_ms":10456}`},
		{RequestID: "tie-a", Status: 200, TimingData: `{"first_output_ms":84,"output_ms":108}`},
		{RequestID: "tie-b", Status: 200, TimingData: `{"first_output_ms":84,"output_ms":108}`},
		{RequestID: "zero", Status: 200, TimingData: `{"first_output_ms":0,"output_ms":0}`},
		{RequestID: "first", Status: 200, TimingData: `{"first_output_ms":15,"output_ms":null}`},
		{RequestID: "output", Status: 200, TimingData: `{"output_ms":61}`},
		{RequestID: "bad", Status: 200, TimingData: `{`},
		{RequestID: "missing", Status: 200},
		{RequestID: "pending", TimingData: `{"first_output_ms":22,"output_ms":22}`},
	}
	for i := range calls {
		calls[i].KeyID = 1
		calls[i].CreatedAt = start.Add(time.Duration(i) * time.Minute)
		calls[i].DurationMs = 20000 // No stage can be inferred from this total.
	}
	calls[3].CreatedAt = calls[2].CreatedAt
	if err := a.db.Create(&calls).Error; err != nil {
		t.Fatal(err)
	}
	seconds := map[string][2]string{
		"late": {"9.999", "0.009"}, "long": {"0.009", "10.456"},
		"tie-a": {"0.084", "0.108"}, "tie-b": {"0.084", "0.108"},
		"zero": {"0.000", "0.000"}, "first": {"0.015", ""}, "output": {"", "0.061"},
	}
	summary := UsageTotals{Requests: 10, Success: 8, Failed: 1, Pending: 1, AvgMs: 20000}
	for _, tc := range []struct {
		sort string
		want []string
	}{
		{"first_output_desc", []string{"late", "tie-b", "tie-a", "first", "long", "zero", "pending", "missing", "bad", "output"}},
		{"first_output_asc", []string{"zero", "long", "first", "tie-b", "tie-a", "late", "pending", "missing", "bad", "output"}},
		{"output_desc", []string{"long", "tie-b", "tie-a", "output", "late", "zero", "pending", "missing", "bad", "first"}},
		{"output_asc", []string{"zero", "late", "output", "tie-b", "tie-a", "long", "pending", "missing", "bad", "first"}},
	} {
		rows, _ := checkLogOrder(t, h, ticket, "&sort="+tc.sort, tc.want, summary)
		const column = 35
		if len(rows[0]) < column+2 || !slices.Equal(rows[0][column:column+2], []string{"首次输出（秒）", "首次输出至结束（秒）"}) {
			t.Fatalf("missing stage columns: %v", rows[0])
		}
		for _, row := range rows[1:] {
			if got, want := [2]string(row[column:]), seconds[row[1]]; got != want {
				t.Errorf("%s: exported %s stages %q, want %q", tc.sort, row[1], got, want)
			}
		}
	}
}

func TestLogSpeedSortMySQL(t *testing.T) {
	a, h, ticket := logSortFixture(t)
	start := time.Date(2026, 12, 18, 0, 0, 0, 0, a.loc)
	calls := []Call{
		{RequestID: "interrupted", Status: 499, OutputTokens: 201, TimingData: `{"output_ms":1500}`},
		{RequestID: "input-unknown", Status: 200, OutputTokens: 25, TimingData: `{"output_ms":2000}`, Estimated: true, InputEstimated: true},
		{RequestID: "tie", Status: 200, OutputTokens: 20, TimingData: `{"output_ms":1600}`},
		// Both display as 1.00. Rounding before ordering would put the newer, slower call first.
		{RequestID: "near", Status: 200, OutputTokens: 100, TimingData: `{"output_ms":99999}`},
		{RequestID: "exact", Status: 200, OutputTokens: 100, TimingData: `{"output_ms":100000}`},
		{RequestID: "no-tokens", Status: 200, TimingData: `{"output_ms":500}`},
		{RequestID: "zero-ms", Status: 200, OutputTokens: 1, TimingData: `{"output_ms":0}`},
		{RequestID: "negative", Status: 200, OutputTokens: 1, TimingData: `{"output_ms":-1}`},
		{RequestID: "fraction", Status: 200, OutputTokens: 1, TimingData: `{"output_ms":1.5}`},
		{RequestID: "text", Status: 200, OutputTokens: 1, TimingData: `{"output_ms":"500"}`},
		{RequestID: "missing", Status: 200, OutputTokens: 1, TimingData: `{"first_output_ms":100}`},
		{RequestID: "invalid", Status: 200, OutputTokens: 1, TimingData: `{`},
		{RequestID: "legacy", Status: 200, OutputTokens: 1, TimingData: `{"output_ms":500}`, Estimated: true},
		{RequestID: "output-unknown", Status: 200, OutputTokens: 1, TimingData: `{"output_ms":500}`, Estimated: true, InputEstimated: true, OutputEstimated: true},
		{RequestID: "pending", OutputTokens: 1, TimingData: `{"output_ms":500}`},
	}
	summary := UsageTotals{Requests: 15, Success: 13, Failed: 1, Pending: 1, Estimated: 3, AvgMs: 110000}
	for i := range calls {
		calls[i].KeyID = 1
		calls[i].CreatedAt = start.Add(time.Duration(i) * time.Minute)
		calls[i].DurationMs = 110000
		summary.OutputTokens += calls[i].OutputTokens
	}
	summary.Tokens = summary.OutputTokens
	if err := a.db.Create(&calls).Error; err != nil {
		t.Fatal(err)
	}
	rates := map[string]float64{"interrupted": 134, "tie": 12.5, "input-unknown": 12.5, "near": 100000.0 / 99999, "exact": 1}
	missing := []string{"pending", "output-unknown", "legacy", "invalid", "missing", "text", "fraction", "negative", "zero-ms", "no-tokens"}
	for _, tc := range []struct {
		sort string
		want []string
	}{
		{"output_tps_desc", []string{"interrupted", "tie", "input-unknown", "near", "exact"}},
		{"output_tps_asc", []string{"exact", "near", "tie", "input-unknown", "interrupted"}},
	} {
		rows, items := checkLogOrder(t, h, ticket, "&sort="+tc.sort, append(tc.want, missing...), summary)
		const column = 37
		if len(rows[0]) <= column || rows[0][column] != "输出速度（Token/秒）" {
			t.Fatalf("missing speed column: %v", rows[0])
		}
		for _, row := range rows[1:] {
			checkLogRate(t, tc.sort, row[1], items[row[1]].OutputTPS, row[column], rates)
		}
	}
}

func logCacheSortFixture(t *testing.T) (http.Handler, string, UsageTotals) {
	t.Helper()
	a, h, ticket := logSortFixture(t)
	start := time.Date(2026, 12, 18, 0, 0, 0, 0, a.loc)
	price := 0.0 // Even a zero price snapshot distinguishes a measured zero from old logs.
	calls := []Call{
		{RequestID: "full", Status: 200, InputPrice: &price, InputTokens: 20, CacheReadTokens: 20},
		{RequestID: "mixed", Status: 200, InputPrice: &price, InputTokens: 80, CacheReadTokens: 60, CacheWriteTokens: 20},
		{RequestID: "partial", Status: 499, InputTokens: 40, CacheReadTokens: 30, Estimated: true, OutputEstimated: true},
		// Both round to 50.00%. The older call has the higher hit rate.
		{RequestID: "near", Status: 200, InputPrice: &price, InputTokens: 99999, CacheReadTokens: 50000},
		{RequestID: "exact", Status: 200, InputTokens: 80, CacheReadTokens: 40},
		{RequestID: "zero", Status: 200, InputPrice: &price, InputTokens: 20},
		{RequestID: "write-only", Status: 200, InputTokens: 200, CacheWriteTokens: 1},
		{RequestID: "partial-zero", Status: 200, InputTokens: 10, Estimated: true, OutputEstimated: true},
		{RequestID: "legacy", Status: 200, InputTokens: 10},
		{RequestID: "estimated", Status: 200, InputPrice: &price, InputTokens: 10, CacheReadTokens: 5, Estimated: true},
		{RequestID: "unknown-input", Status: 200, InputPrice: &price, InputTokens: 10, CacheReadTokens: 5, Estimated: true, InputEstimated: true, OutputEstimated: true},
		{RequestID: "empty", Status: 200, InputPrice: &price},
		{RequestID: "bad-read", Status: 200, InputPrice: &price, InputTokens: 10, CacheReadTokens: -1},
		{RequestID: "bad-write", Status: 200, InputPrice: &price, InputTokens: 10, CacheReadTokens: 5, CacheWriteTokens: -1},
		{RequestID: "overflow", Status: 200, InputPrice: &price, InputTokens: 10, CacheReadTokens: 8, CacheWriteTokens: 3},
		{RequestID: "pending", InputPrice: &price, InputTokens: 10, CacheReadTokens: 5},
	}
	summary := UsageTotals{Requests: 16, Success: 14, Failed: 1, Pending: 1, Estimated: 4}
	for i := range calls {
		calls[i].KeyID = 1
		calls[i].CreatedAt = start.Add(time.Duration(i) * time.Minute)
		summary.InputTokens += calls[i].InputTokens
		summary.CacheReadTokens += calls[i].CacheReadTokens
		summary.CacheWriteTokens += calls[i].CacheWriteTokens
	}
	summary.Tokens = summary.InputTokens
	calls = append(calls, Call{KeyID: 2, RequestID: "excluded", CreatedAt: start, Status: 200, InputPrice: &price, InputTokens: 10, CacheReadTokens: 9})
	if err := a.db.Create(&calls).Error; err != nil {
		t.Fatal(err)
	}
	return h, ticket, summary
}

func TestLogCacheHitRateSortMySQL(t *testing.T) {
	h, ticket, summary := logCacheSortFixture(t)
	rates := map[string]float64{
		"full": 100, "mixed": 75, "partial": 75, "near": 50000.0 * 100 / 99999, "exact": 50,
		"zero": 0, "write-only": 0, "partial-zero": 0,
	}
	missing := []string{"pending", "overflow", "bad-write", "bad-read", "empty", "unknown-input", "estimated", "legacy"}
	for _, tc := range []struct {
		sort string
		want []string
	}{
		{"cache_hit_rate_desc", []string{"full", "partial", "mixed", "near", "exact", "partial-zero", "write-only", "zero"}},
		{"cache_hit_rate_asc", []string{"partial-zero", "write-only", "zero", "exact", "near", "partial", "mixed", "full"}},
	} {
		rows, items := checkLogOrder(t, h, ticket, "&sort="+tc.sort, append(tc.want, missing...), summary)
		const column = 38
		if len(rows[0]) <= column || rows[0][column] != "缓存命中率（%）" {
			t.Fatalf("missing cache hit rate column: %v", rows[0])
		}
		for _, row := range rows[1:] {
			checkLogRate(t, tc.sort, row[1], items[row[1]].CacheHitRate, row[column], rates)
		}
	}
}

func checkLogCacheCount(t *testing.T, sort, id string, got *int64, cell string, counts map[string]int64) {
	t.Helper()
	want, ok := counts[id]
	if !ok {
		if got != nil || cell != "" {
			t.Errorf("%s: %s should have no count in logs or CSV", sort, id)
		}
	} else if got == nil || *got != want || cell != strconv.FormatInt(want, 10) {
		t.Errorf("%s: %s expected %d tokens in logs and CSV", sort, id, want)
	}
}

func TestLogCachedInputTokensSortMySQL(t *testing.T) {
	h, ticket, summary := logCacheSortFixture(t)
	// The highest hit rate belongs to "full", while "near" has the most
	// reads. Equal input totals for "mixed" and "exact" have different hits.
	counts := map[string]int64{
		"full": 20, "mixed": 60, "partial": 30, "near": 50000, "exact": 40,
		"zero": 0, "write-only": 0, "partial-zero": 0, "empty": 0,
	}
	missing := []string{"pending", "overflow", "bad-write", "bad-read", "unknown-input", "estimated", "legacy"}
	for _, tc := range []struct {
		sort string
		want []string
	}{
		{"cached_input_tokens_desc", []string{"near", "mixed", "exact", "partial", "full", "empty", "partial-zero", "write-only", "zero"}},
		{"cached_input_tokens_asc", []string{"empty", "partial-zero", "write-only", "zero", "full", "partial", "exact", "mixed", "near"}},
	} {
		rows, items := checkLogOrder(t, h, ticket, "&sort="+tc.sort, append(tc.want, missing...), summary)
		const column = 27
		if len(rows[0]) != 40 || rows[0][column] != "其中缓存读取 Token" {
			t.Fatalf("expected existing cache read column: %v", rows[0])
		}
		for _, row := range rows[1:] {
			checkLogCacheCount(t, tc.sort, row[1], items[row[1]].CachedInputTokens, row[column], counts)
		}
	}
}

func TestLogCacheWriteTokensSortMySQL(t *testing.T) {
	h, ticket, summary := logCacheSortFixture(t)
	// "write-only" has 200 uncached input tokens but just one cache write.
	counts := map[string]int64{
		"mixed": 20, "write-only": 1, "full": 0, "partial": 0, "near": 0,
		"exact": 0, "zero": 0, "partial-zero": 0, "empty": 0,
	}
	missing := []string{"pending", "overflow", "bad-write", "bad-read", "unknown-input", "estimated", "legacy"}
	for _, tc := range []struct {
		sort string
		want []string
	}{
		{"cache_write_tokens_desc", []string{"mixed", "write-only", "empty", "partial-zero", "zero", "exact", "near", "partial", "full"}},
		{"cache_write_tokens_asc", []string{"empty", "partial-zero", "zero", "exact", "near", "partial", "full", "write-only", "mixed"}},
	} {
		rows, items := checkLogOrder(t, h, ticket, "&sort="+tc.sort, append(tc.want, missing...), summary)
		const column = 28
		if len(rows[0]) != 40 || rows[0][column] != "其中缓存写入 Token" {
			t.Fatalf("expected existing cache write column: %v", rows[0])
		}
		for _, row := range rows[1:] {
			item := items[row[1]]
			var writes *int64
			if item.CachedInputTokens != nil {
				writes = &item.CacheWriteTokens
			}
			checkLogCacheCount(t, tc.sort, row[1], writes, row[column], counts)
		}
	}
}

func TestLogUncachedInputTokensSortMySQL(t *testing.T) {
	h, ticket, summary := logCacheSortFixture(t)
	// Writes count as uncached input. A measured empty input has a known
	// uncached count of zero even though its hit rate is undefined.
	counts := map[string]int64{
		"full": 0, "mixed": 20, "partial": 10, "near": 49999, "exact": 40,
		"zero": 20, "write-only": 200, "partial-zero": 10, "empty": 0,
	}
	missing := []string{"pending", "overflow", "bad-write", "bad-read", "unknown-input", "estimated", "legacy"}
	for _, tc := range []struct {
		sort string
		want []string
	}{
		{"uncached_input_tokens_desc", []string{"near", "write-only", "exact", "zero", "mixed", "partial-zero", "partial", "empty", "full"}},
		{"uncached_input_tokens_asc", []string{"empty", "full", "partial-zero", "partial", "zero", "mixed", "exact", "write-only", "near"}},
	} {
		rows, items := checkLogOrder(t, h, ticket, "&sort="+tc.sort, append(tc.want, missing...), summary)
		column := len(rows[0]) - 1
		if rows[0][column] != "未命中输入 Token" {
			t.Fatalf("missing uncached input column: %v", rows[0])
		}
		for _, row := range rows[1:] {
			checkLogCacheCount(t, tc.sort, row[1], items[row[1]].UncachedInputTokens, row[column], counts)
		}
	}
}
