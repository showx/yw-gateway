package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestTranscriptChatGPT(t *testing.T) {
	tool := isolatedFixture()
	tool.events = callEvents("yw_client_0_exec", `{"input":"inspect()"}`)
	for _, tc := range []struct {
		session          *textSessionFixture
		body, role, text string
	}{
		{textFixture(), simpleChatGPT, "assistant", "你好世界"},
		{textFixture(), `{"model":"public","input":"prompt","stream":true}`, "assistant", "你好世界"},
		{tool, `{"model":"public","input":[` + desktopHistory + `]}`, "tool_call", "functions.exec\ninspect()"},
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "http://127.0.0.1:27831/v1/responses", nil)
		c.Request.RemoteAddr = "127.0.0.1:40000"
		r := relayRequest{transcript: &callTranscript{}}
		if err := r.parse(c.Request.URL.Path, []byte(tc.body)); err != nil {
			t.Fatal(err)
		}
		var u Usage
		r.runChatGPT(c, Route{ChatProfile: "fixture", UpstreamModel: "model-private"}, "test", &u, func(context.Context, string) (chatGPTSession, error) { return tc.session, nil })
		r.transcript.finalize()
		got := r.transcript.Output
		if u.Status != 200 || len(got) != 1 || got[0].Role != tc.role || got[0].Text != tc.text {
			t.Errorf("incorrect public output for %s: %d %#v", tc.role, u.Status, got)
		}
	}
}

func TestTranscriptAuth(t *testing.T) {
	a := &App{sessions: map[string]time.Time{digest("admin-session"): time.Now().Add(time.Minute)}}
	r := a.router()
	for _, path := range []string{"GET /transcripts/settings", "PUT /transcripts/settings", "GET /logs/1/transcript"} {
		method, endpoint, _ := strings.Cut(path, " ")
		for _, remote := range []bool{false, true} {
			req := httptest.NewRequest(method, "http://127.0.0.1:27831/admin/api"+endpoint, strings.NewReader(`{"enabled":true}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer employee-ticket")
			req.AddCookie(&http.Cookie{Name: teamCookieName, Value: "group-ticket"})
			want := 401
			req.RemoteAddr = "127.0.0.1:1080"
			if remote {
				want = 403
				req.RemoteAddr = "192.0.2.9:5000"
				req.AddCookie(&http.Cookie{Name: cookie, Value: "admin-session"})
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != want {
				t.Errorf("%s: got %d want %d", path, w.Code, want)
			}
		}
	}
}

func TestTranscriptStorage(t *testing.T) {
	box, err := secretBox(random(32))
	if err != nil {
		t.Fatal(err)
	}
	a := &App{box: box}
	entry := transcriptRecord{RequestID: "request-12", ExpiresAt: time.Now().Add(time.Hour)}
	data := callTranscript{
		Input:  []transcriptMessage{{"user", "secret-phrase password=hidden token sk-proj-" + token()}},
		Output: []transcriptMessage{{"assistant", "Bearer test-token secret-phrase"}},
	}
	redactTranscript(data.Input, []string{"secret-phrase"})
	redactTranscript(data.Output, []string{"secret-phrase"})
	if strings.Contains(data.Input[0].Text, "hidden") || strings.Contains(data.Input[0].Text, "sk-proj-") || strings.Contains(data.Input[0].Text, "secret-phrase") || strings.Contains(data.Output[0].Text, "test-token") || strings.Contains(data.Output[0].Text, "secret-phrase") {
		t.Fatal("secret not masked")
	}
	if err := a.encodeTranscript(&entry, &data); err != nil {
		t.Fatal(err)
	}
	var got callTranscript
	if err := a.decodeTranscript(&entry, &got); err != nil || len(got.Output) != 1 || got.Output[0] != data.Output[0] {
		t.Fatal("roundtrip failed")
	}
	swapped := entry
	swapped.RequestID = "request-13"
	if a.decodeTranscript(&swapped, &got) == nil {
		t.Fatal("accepted swapped ciphertext")
	}
	swapped = entry
	swapped.ExpiresAt = entry.ExpiresAt.Add(time.Hour)
	if a.decodeTranscript(&swapped, &got) == nil {
		t.Fatal("accepted extended expiry")
	}
	entry.Payload[0] ^= 1
	if a.decodeTranscript(&entry, &got) == nil {
		t.Fatal("accepted corrupt ciphertext")
	}
}

func TestTranscriptSettingsMigrationMySQL(t *testing.T) {
	db := testDatabase(t)
	if err := db.Migrator().DropColumn(&transcriptSetting{}, "Types"); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO transcript_settings (id, enabled) VALUES (1, 1)").Error; err != nil {
		t.Fatal(err)
	}
	if err := migrate(db); err != nil {
		t.Fatal(err)
	}
	a := &App{db: db}
	if err := a.loadTranscriptSetting(); err != nil {
		t.Fatal(err)
	}
	if generation, types := a.transcripts.snapshot(); generation == 0 || !slices.Equal(types, allTranscriptTypes) {
		t.Fatal("migration changed existing recording scope")
	}
}

func TestTranscriptsMySQL(t *testing.T) {
	a := integrationApp(t)
	if err := a.loadTranscriptSetting(); err != nil || a.transcripts.current() != 0 {
		t.Fatal("fresh installation must not capture")
	}
	const toolResult = "private-tool-result data:image/png;base64,iVBORw0KGgo= end"
	const streamReply = "private-reply data:video/mp4;base64,AAAAIGZ0eXBpc29t end"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/responses" {
			body, err := io.ReadAll(r.Body)
			if err != nil || !bytes.Contains(body, []byte(toolResult)) {
				t.Error("inline image changed on the way to the upstream")
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":%q}\n\n", streamReply)
			fmt.Fprint(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":5,\"output_tokens\":2}}}\n\n")
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"content":"private-reply"}}],"usage":{"prompt_tokens":5,"completion_tokens":2}}`)
	}))
	defer server.Close()
	r := a.router()
	admin, key, secret := token(), "sk-yw-"+token(), token()
	a.sessions[digest(admin)] = time.Now().Add(time.Hour)
	create := func(v any) {
		t.Helper()
		if err := a.db.Create(v).Error; err != nil {
			t.Fatal(err)
		}
	}
	ch := Channel{Name: "fixture", BaseURL: server.URL + "/v1", Secret: a.seal(secret), Enabled: true}
	create(&ch)
	create(&Model{Name: "demo", ChannelID: ch.ID, Enabled: true})
	group := Team{Name: "example"}
	create(&group)
	joined := a.db.NowFunc().Add(-time.Minute)
	emp := Employee{Name: "fixture", Enabled: true, TeamID: group.ID, TeamJoinedAt: &joined, ChannelIDs: []uint64{ch.ID}}
	create(&emp)
	create(&EmployeeKey{EmployeeID: emp.ID, Enabled: true, Digest: digest(key)})
	leader := TeamLeader{Username: "fixture", TeamIDs: []uint64{group.ID}, Enabled: true, Version: 1, CanViewLogs: true, CanViewCost: true}
	create(&leader)
	a.teamAuth.sessions = map[string]teamSessionEntry{digest("leader-session"): {leader.ID, 1, time.Now().Add(time.Hour)}}
	req := func(method, path, body string, want int) []byte {
		t.Helper()
		rq := httptest.NewRequest(method, "http://127.0.0.1:27831"+path, strings.NewReader(body))
		rq.RemoteAddr = "127.0.0.1:4488"
		rq.Header.Set("Content-Type", "application/json")
		rq.Header.Set("Authorization", "Bearer "+key)
		rq.AddCookie(&http.Cookie{Name: teamCookieName, Value: "leader-session"})
		out := httptest.NewRecorder()
		r.ServeHTTP(out, rq)
		if out.Code != want {
			t.Fatalf("%s status %d, want %d", path, out.Code, want)
		}
		return out.Body.Bytes()
	}
	get := func(path string) []byte { t.Helper(); return loginRequest(t, r, admin, "GET", path, "", 200) }
	const settings = "transcripts/settings"
	checkSettings := func(h http.Handler, enabled bool, types ...string) {
		t.Helper()
		state := readIntegration[struct {
			Enabled bool
			Types   []string
			Days    int `json:"retention_days"`
		}](t, loginRequest(t, h, admin, "GET", settings, "", 200))
		slices.Sort(types)
		slices.Sort(state.Types)
		if state.Enabled != enabled || state.Days != transcriptDays || !slices.Equal(state.Types, types) {
			t.Fatalf("unexpected transcript settings: %+v", state)
		}
	}
	toggle := func(enable bool) {
		t.Helper()
		body := fmt.Sprintf(`{"enabled":%t}`, enable)
		loginRequest(t, r, admin, "PUT", settings, body, 200)
		if readIntegration[struct{ Enabled bool }](t, get(settings)).Enabled != enable {
			t.Fatal("setting not reflected")
		}
	}
	call := func(stream bool) Call {
		t.Helper()
		path, body := "/v1/chat/completions", `{"model":"demo","messages":[{"role":"user","content":"private-prompt"}]}`
		wantReply := "private-reply"
		if stream {
			path = "/v1/responses"
			body = fmt.Sprintf(`{"model":"demo","stream":true,"input":[{"role":"user","content":"private-prompt %s %s"},{"type":"function_call","name":"check","arguments":"{}"},{"type":"function_call_output","output":%q}],"metadata":{"trace":"not-public"}}`, key, secret, toolResult)
			wantReply = streamReply
		}
		if !bytes.Contains(req("POST", path, body, 200), []byte(wantReply)) {
			t.Fatal("response changed")
		}
		var rec Call
		if a.db.Last(&rec).Error != nil || rec.Status != 200 || rec.InputTokens != 5 || rec.OutputTokens != 2 {
			t.Fatal("metering changed")
		}
		return rec
	}
	view := func(c Call) string { return fmt.Sprintf("logs/%d/transcript", c.ID) }
	available := func(c Call) bool { return readIntegration[struct{ Available bool }](t, get(view(c))).Available }
	orig := call(false)
	if available(orig) {
		t.Fatal("captured before opt in")
	}
	checkSettings(r, false, "user", "assistant", "history", "instructions", "tool_call", "tool", "code", "image", "video")
	for _, body := range []string{`{}`, `{"types":[]}`, `{"types":["code","image","video"]}`, `{"types":["user","unknown"]}`, `{"types":["user","user"]}`} {
		loginRequest(t, r, admin, "PUT", settings, body, 400)
	}
	req("PUT", "/admin/api/"+settings, `{"enabled":true}`, 401)
	loginRequest(t, r, admin, "PUT", settings, `{"types":["user","assistant","tool_call","tool"]}`, 200)
	checkSettings(r, false, "user", "assistant", "tool_call", "tool")
	toggle(true)
	restart := &App{db: a.db, sessions: a.sessions}
	if err := restart.loadTranscriptSetting(); err != nil || restart.transcripts.current() == 0 {
		t.Fatal("opt in not persisted")
	}
	checkSettings(restart.router(), true, "user", "assistant", "tool_call", "tool")
	plain, stream := call(false), call(true)
	if available(orig) || !available(plain) || !available(stream) {
		t.Fatal("incorrect opted-in history")
	}
	data := get(view(stream))
	for _, forbidden := range []string{key, secret, "not-public"} {
		if bytes.Contains(data, []byte(forbidden)) {
			t.Fatal("disclosed credentials or metadata")
		}
	}
	m := readIntegration[callTranscript](t, data)
	if len(m.Input) != 3 || m.Input[2].Text != "private-tool-result [图片已省略] end" ||
		len(m.Output) != 1 || m.Output[0].Text != "private-reply [视频已省略] end" {
		t.Fatal("wrong text or media in transcript")
	}
	var stored transcriptRecord
	if a.db.Where("request_id=?", stream.RequestID).First(&stored).Error != nil || len(stored.Payload) == 0 || bytes.Contains(stored.Payload, []byte("private-")) {
		t.Fatal("missing or unencrypted transcript")
	}
	var saved callTranscript
	if a.decodeTranscript(&stored, &saved) != nil || !slices.Equal(saved.Input, m.Input) || !slices.Equal(saved.Output, m.Output) {
		t.Fatal("stored media filtering differs from transcript view")
	}
	req("GET", "/admin/api/"+view(stream), "", 401)
	team := req("GET", fmt.Sprintf("/team/api/logs?employee_id=%d&period=total", emp.ID), "", 200)
	if !bytes.Contains(team, []byte("demo")) {
		t.Fatal("fixture leader cannot view permitted rows")
	}
	for _, b := range [][]byte{team, req("GET", "/v1/usage/personal", "", 200), get("logs"), get("logs/export"), get("audit")} {
		if bytes.Contains(b, []byte("private-")) || bytes.Contains(b, []byte("transcript_records")) {
			t.Fatal("conversation escaped into metadata")
		}
	}
	audit := get(fmt.Sprintf("audit?resource=transcript&action=view&target_id=%d", stream.ID))
	if readIntegration[struct{ Total int }](t, audit).Total != 2 {
		t.Fatal("missing authorized read audit")
	}
	epoch := a.transcripts.current()
	loginRequest(t, r, admin, "PUT", settings, `{"types":["user","assistant"]}`, 200)
	checkSettings(r, true, "user", "assistant")
	changes := readIntegration[struct{ Items []AuditEvent }](t, get("audit?resource=transcript&action=configure&result=success"))
	if len(changes.Items) == 0 || changes.Items[0].Change != "types" {
		t.Fatal("missing recording type change audit")
	}
	a.saveTranscript(orig.RequestID, epoch, &m)
	if available(orig) {
		t.Fatal("in-flight call crossed recording type change")
	}
	filtered := readIntegration[callTranscript](t, get(view(call(true))))
	if len(filtered.Input) != 1 || filtered.Input[0] != m.Input[0] || !slices.Equal(filtered.Output, m.Output) {
		t.Fatal("disabling tools should retain just the question and reply")
	}
	prior := readIntegration[callTranscript](t, get(view(stream)))
	if !slices.Equal(prior.Input, m.Input) || !slices.Equal(prior.Output, m.Output) {
		t.Fatal("recording type change altered history")
	}
	epoch = a.transcripts.current()
	toggle(false)
	if available(call(false)) || !available(plain) {
		t.Fatal("incorrect disabled state")
	}
	toggle(true)
	a.saveTranscript(orig.RequestID, epoch, &m)
	if available(orig) {
		t.Fatal("in-flight call crossed opt-in sessions")
	}
	toggle(false)
	restart = &App{db: a.db}
	if err := restart.loadTranscriptSetting(); err != nil || restart.transcripts.current() != 0 {
		t.Fatal("opt out not persisted")
	}
	now := stored.ExpiresAt
	a.db.NowFunc = func() time.Time { return now }
	if available(stream) {
		t.Fatal("expired still readable")
	}
	now = now.Add(time.Hour) // Include the later call made with tools disabled.
	if err := a.deleteExpiredTranscripts(context.Background()); err != nil {
		t.Fatal(err)
	}
	var count int64
	if a.db.Model(&transcriptRecord{}).Count(&count).Error != nil || count != 0 {
		t.Fatal("expired rows still stored")
	}
	if a.db.Model(&Call{}).Count(&count).Error != nil || count != 5 {
		t.Fatal("cleanup affected usage")
	}
}
