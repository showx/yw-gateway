package main

import (
	"bytes"
	"encoding/csv"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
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
	for _, value := range []string{`张三,"财务"`, "李四@部门", "gpt-4.1-mini", "研发", ""} {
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
	r := Call{CreatedAt: time.Date(2026, 12, 17, 16, 1, 2, 123000000, time.UTC), RequestID: "abc",
		EmployeeID: 4, Employee: "李四", Department: "研发", KeyID: 8, KeyName: "工作",
		Model: "m", ChannelID: 17, Channel: "我的账号", AuthType: "chatgpt", UpstreamModel: "up",
		InputTokens: 101, OutputTokens: 9, Amount: 9_007_199_254_740_993, DurationMs: 38,
		Status: 502, Estimated: true, Error: "上游中断", Overage: 7, Uncertain: true}
	loc := time.FixedZone("Asia/Shanghai", 8*3600)
	row := logCSVRow(r, loc)
	want := []string{"2026-12-18 00:01:02.123", "abc", "4", "李四", "研发", "8", "工作", "m", "17", "我的账号", "ChatGPT", "up", "失败", "502", "101", "9", "110", "9007199.254740993", "0.000000000", "是", "38", "上游中断"}
	want = append(want, "0.000000007", "9007199.254741000", "是", "待核对", "")
	if len(row) != len(logCSVHeader) || len(row) != len(want) {
		t.Fatal("unexpected column count")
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
	pending := logCSVRow(Call{CreatedAt: r.CreatedAt, Held: 1}, loc)
	if pending[8] != "" || pending[10] != "" || pending[11] != "" || pending[12] != "处理中" || pending[13] != "" || pending[18] != "0.000000001" || pending[20] != "" {
		t.Error("incorrect pending or legacy channel information")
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
	fixture := []Call{
		{RequestID: "new-a", CreatedAt: start.Add(12 * time.Hour), KeyID: 1, Status: 200},
		{RequestID: "old", CreatedAt: start, KeyID: 1, Status: 201, Employee: `张三,"财务"`, Channel: "历史渠道", KeyName: "=1+1", Amount: 17},
		{RequestID: "new-b", CreatedAt: start.Add(12 * time.Hour), KeyID: 1, Status: 200, ChannelID: 2, AuthType: "api_key", UpstreamModel: "up"},
		{RequestID: "wrong-key", CreatedAt: start, KeyID: 2, Status: 200},
		{RequestID: "wrong-day", CreatedAt: start.Add(24 * time.Hour), KeyID: 1, Status: 200},
		{RequestID: "denied", CreatedAt: start, KeyID: 1, Status: 429},
	}
	if err := a.db.Create(&fixture).Error; err != nil {
		t.Fatal(err)
	}
	loginRequest(t, h, "unauthorized", "GET", "logs/export", "", 401)
	loginRequest(t, h, ticket, "GET", "logs/export?from=2026-12-19&to=2026-12-18", "", 400)
	path := "http://127.0.0.1:27831/admin/api/logs/export?from=2026-12-18&to=2026-12-18&key_id=1&status=success&size=1&page=2"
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
	if rows[3][3] != fixture[1].Employee || rows[3][6] != "'=1+1" || rows[3][9] != "历史渠道" || rows[3][17] != "0.000000017" || rows[1][10] != "API Key" {
		t.Fatal("historical labels, quoting or precision lost")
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
