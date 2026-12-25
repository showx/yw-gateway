package main

import (
	"bytes"
	"encoding/csv"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestLogCSVText(t *testing.T) {
	for _, value := range []string{"=2+2", "@SUM(A1:A2)", "-cmd", "+1", " \t=cmd", "\r\n@1", "\ufeff \u200b＋1", "　＝5", "－9", "＠A1"} {
		if got := logCSVText(value); got != "'"+value {
			t.Errorf("unsafe cell not quoted: %q", value)
		}
	}
	for _, value := range []string{`张三,"财务"`, "李四@分组", "gpt-4.1-mini", "研发", ""} {
		if got := logCSVText(value); got != value {
			t.Errorf("ordinary label changed: %q", value)
		}
	}
	for _, credential := range []string{"sk-yw-" + token(), "sk-proj-" + token(), "adm_sc_" + token(), "Bearer " + token()} {
		if got := logCSVText("label " + credential); got != "label [已隐藏]" {
			t.Error("credential exposed in text field")
		}
	}
}

func TestLogCSVRow(t *testing.T) {
	r := logView{TeamID: 2, TeamName: "研发", Call: Call{
		CreatedAt: time.Date(2026, 12, 17, 16, 1, 2, 123000000, time.UTC), RequestID: "abc",
		EmployeeID: 4, Employee: "李四", Department: "legacy", KeyID: 8, KeyName: "工作",
		Model: "m", ChannelID: 17, Channel: "我的账号", AuthType: "chatgpt", UpstreamModel: "up",
		InputTokens: 101, OutputTokens: 9, Amount: 9_007_199_254_740_993, DurationMs: 38,
		Status: 502, Estimated: true, Error: "上游中断", Overage: 7, Uncertain: true,
	}}
	loc := time.FixedZone("Asia/Shanghai", 8*3600)
	row := logCSVRow(r, loc)
	want := []string{"2026-12-18 00:01:02.123", "abc", "4", "李四", "研发", "8", "工作", "m", "17", "我的账号", "ChatGPT", "up", "失败", "502", "101", "9", "110", "9007199.254740993", "0.000000000", "是", "0.038", "上游中断"}
	want = append(want, "0.000000007", "9007199.254741000", "是", "待核对", "")
	want = append(want, "", "", "", "", "", "", "", "") // No breakdown was recorded for this historical bill.
	want = append(want, "", "", "", "", "")             // No phase timings, speed or cache metrics either.
	if len(row) != len(logCSVHeader) || len(row) != len(want) {
		t.Fatal("unexpected column count")
	}
	if logCSVHeader[20] != "耗时（秒）" {
		t.Fatal("duration header must match the unit of the exported values")
	}
	for ms, seconds := range map[int64]string{0: "0.000", 1000: "1.000", 65432: "65.432"} {
		if got := logCSVRow(logView{Call: Call{Status: 200, DurationMs: ms}}, loc)[20]; got != seconds {
			t.Errorf("duration %d ms exported as %q, want %q", ms, got, seconds)
		}
	}
	for i, v := range want {
		if row[i] != v {
			t.Errorf("%s got %q want %q", logCSVHeader[i], row[i], v)
		}
	}
	r.ReviewedAt = &r.CreatedAt
	r.ReviewResult = "matched"
	if row := logCSVRow(r, loc); row[25] != "账单一致" || row[26] != "2026-12-18 00:01:02" {
		t.Fatal("missing review in CSV")
	}
	pending := logCSVRow(logView{Call: Call{CreatedAt: r.CreatedAt, Held: 1}}, loc)
	if pending[4] != "未分组" || pending[8] != "" || pending[10] != "" || pending[11] != "" || pending[12] != "处理中" || pending[13] != "" || pending[18] != "0.000000001" || pending[20] != "" {
		t.Error("incorrect pending or legacy channel information")
	}
}

func TestLogCSVCacheAndMissingUsage(t *testing.T) {
	in, out, read, write := 8.0, 40.0, 0.0, 0.00000005
	r := logView{Call: Call{
		Status: 502, InputTokens: 100, CacheReadTokens: 80, CacheWriteTokens: 5,
		InputPrice: &in, OutputPrice: &out, CacheReadPrice: &read, CacheWritePrice: &write,
		Estimated: true, Uncertain: true, OutputEstimated: true, Amount: 120000,
	}}
	r.CachedInputTokens = &r.CacheReadTokens
	row := logCSVRow(r, time.UTC)
	want := []string{"80", "5", "否", "是", "8.00000000", "40.00000000", "0.00000000", "0.00000005"}
	if row[16] != "100" || row[17] != "0.000120000" || row[19] != "是" || row[25] != "待核对" ||
		!slices.Equal(row[27:35], want) {
		t.Fatalf("incorrect partial usage or snapshot: %v", row)
	}
	r.InputEstimated, r.OutputEstimated = true, false
	r.CachedInputTokens = nil
	r.InputTokens, r.CacheReadTokens, r.CacheWriteTokens, r.OutputTokens = 0, 0, 0, 3
	row = logCSVRow(r, time.UTC)
	if row[16] != "3" || !slices.Equal(row[27:31], []string{"", "", "是", "否"}) {
		t.Fatalf("missing input reported as a cache miss: %v", row)
	}
}

func TestLogCSVExportMySQL(t *testing.T) {
	a := integrationApp(t)
	t.Chdir(t.TempDir())
	if err := os.Mkdir(".private", 0700); err != nil {
		t.Fatal(err)
	}
	h := a.router()
	ticket := token()
	a.sessions[digest(ticket)] = time.Now().Add(time.Minute)
	start := time.Date(2026, 12, 18, 0, 0, 0, 0, a.loc)
	employee := Employee{Name: "张三"}
	if err := a.db.Create(&employee).Error; err != nil {
		t.Fatal(err)
	}
	in, out, read, write := 8.0, 40.0, 0.4, 10.0
	fixture := []Call{
		{RequestID: "new-a", CreatedAt: start.Add(12 * time.Hour), EmployeeID: employee.ID, KeyID: 1, Status: 200},
		{RequestID: "old", CreatedAt: start, EmployeeID: employee.ID, Department: "legacy", KeyID: 1, Status: 201, Employee: `张三,"财务"`, Channel: "历史渠道", KeyName: "=1+1", Amount: 17},
		{RequestID: "new-b", CreatedAt: start.Add(12 * time.Hour), KeyID: 1, Status: 200, ChannelID: 2, AuthType: "api_key", UpstreamModel: "up",
			InputTokens: 100, OutputTokens: 4, CacheReadTokens: 80, CacheWriteTokens: 5,
			InputPrice: &in, OutputPrice: &out, CacheReadPrice: &read, CacheWritePrice: &write},
		{RequestID: "wrong-key", CreatedAt: start, KeyID: 2, Status: 200},
		{RequestID: "wrong-day", CreatedAt: start.Add(24 * time.Hour), KeyID: 1, Status: 200},
		{RequestID: "denied", CreatedAt: start, KeyID: 1, Status: 429},
	}
	if err := a.db.Create(&fixture).Error; err != nil {
		t.Fatal(err)
	}
	const filters = "?from=2026-12-18&to=2026-12-18&key_id=1&status=success&size=1&page=2"
	page := func(teamID uint64, teamName, requestID string, count int) {
		t.Helper()
		data := loginRequest(t, h, ticket, "GET", "logs"+filters+"&team_id="+strconv.FormatUint(teamID, 10), "", 200)
		got := readIntegration[struct {
			Total int
			Items []logView
		}](t, data)
		if got.Total != count || len(got.Items) != 1 || got.Items[0].RequestID != requestID ||
			got.Items[0].TeamID != teamID || got.Items[0].TeamName != teamName || bytes.Contains(data, []byte(`"department"`)) {
			t.Fatalf("incorrect current group or pagination for team %d", teamID)
		}
	}
	page(0, "", "new-a", 3)
	team := Team{Name: `=SUM(1,2)`}
	if err := a.db.Create(&team).Error; err != nil {
		t.Fatal(err)
	}
	if err := a.db.Model(&employee).Update("team_id", team.ID).Error; err != nil {
		t.Fatal(err)
	}
	page(team.ID, team.Name, "old", 2)
	loginRequest(t, h, "unauthorized", "GET", "logs/export", "", 401)
	loginRequest(t, h, ticket, "GET", "logs/export?from=2026-12-19&to=2026-12-18", "", 400)
	path := "http://127.0.0.1:27831/admin/api/logs/export" + filters
	req := httptest.NewRequest("GET", path, nil)
	req.RemoteAddr = "127.0.0.1:47212"
	req.AddCookie(&http.Cookie{Name: cookie, Value: ticket})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if entries, err := os.ReadDir(".private"); err != nil || len(entries) != 0 {
		t.Fatal("staged CSV was not removed after download")
	}
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/csv") ||
		!strings.HasPrefix(w.Header().Get("Content-Disposition"), `attachment; filename="yw-usage-`) ||
		w.Header().Get("Content-Length") != strconv.Itoa(w.Body.Len()) {
		t.Fatalf("invalid CSV attachment status or headers, status %d", w.Code)
	}
	if !bytes.HasPrefix(w.Body.Bytes(), []byte("\ufeff")) {
		t.Fatal("missing UTF-8 BOM")
	}
	rows, err := csv.NewReader(bytes.NewReader(w.Body.Bytes()[3:])).ReadAll()
	if err != nil || len(rows) != 4 || rows[1][1] != "new-b" || rows[2][1] != "new-a" || rows[3][1] != "old" {
		t.Fatalf("expected filtered rows in descending order: %v", err)
	}
	if rows[0][4] != "当前分组" || rows[1][4] != "未分组" || rows[2][4] != "'"+team.Name || rows[3][4] != "'"+team.Name {
		t.Fatal("expected current team labels with CSV formula escaping")
	}
	if rows[3][3] != fixture[1].Employee || rows[3][6] != "'=1+1" || rows[3][9] != "历史渠道" || rows[3][17] != "0.000000017" || rows[1][10] != "API Key" {
		t.Fatal("historical labels, quoting or precision lost")
	}
	if rows[1][16] != "104" || !slices.Equal(rows[1][27:35], []string{"80", "5", "否", "否", "8.00000000", "40.00000000", "0.40000000", "10.00000000"}) ||
		rows[3][27] != "" || rows[3][31] != "" {
		t.Fatal("incorrect cache details, price precision, or missing historical data")
	}
	if err := writeLogCSV(io.Discard, a.db.Model(&Call{}), a.loc, len(fixture)-1); !errors.Is(err, errExportOverflow) {
		t.Fatalf("expected over-limit rejection, got %v", err)
	}
	if err := writeLogCSV(io.Discard, a.db.Model(&Call{}), a.loc, len(fixture)); err != nil {
		t.Fatal(err)
	}
	var empty bytes.Buffer
	if err := writeLogCSV(&empty, a.db.Model(&Call{}).Where("key_id = ?", 999), a.loc, 2); err != nil || bytes.Count(empty.Bytes(), []byte("\r\n")) != 1 {
		t.Fatal("empty export should contain the header only")
	}
}
