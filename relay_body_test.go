package main

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestResponsesBodyConfig(t *testing.T) {
	t.Chdir(t.TempDir())
	const base = "port: 27831\nconcurrency: 5\ntimeout: 300\ntimezone: Asia/Shanghai\n"
	for _, tc := range []struct {
		value string
		want  int64
	}{{"", 16}, {"1", 1}, {"512", 512}, {"0", 0}, {"-1", 0}, {"513", 0}} {
		raw := base
		if tc.value != "" {
			raw += "responses_max_body_mib: " + tc.value + "\n"
		}
		if err := os.WriteFile("config.yaml", []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := readConfig()
		if tc.want == 0 {
			if err == nil {
				t.Fatalf("accepted %q", tc.value)
			}
			continue
		}
		a := &App{cfg: cfg}
		if err != nil || a.relayBodyLimit("/v1/responses") != tc.want<<20 {
			t.Fatalf("limit %q: %v, %v", tc.value, cfg, err)
		}
		for _, path := range []string{"/v1/chat/completions", "/v1/messages", "/v1/embeddings"} {
			if a.relayBodyLimit(path) != 16<<20 {
				t.Fatal("changed limit for", path)
			}
		}
	}
}

func TestRelayBodyBoundaries(t *testing.T) {
	const limit = 1 << 20
	for _, tc := range []struct {
		size, declared int
		ok             bool
	}{
		{limit, limit, true}, {limit, -1, true},
		{limit + 1, limit + 1, false}, {limit + 1, -1, false}, {limit + 1, 1, false},
	} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		src := bytes.NewReader(bytes.Repeat([]byte{'a'}, tc.size))
		c.Request = httptest.NewRequest("POST", "/v1/responses", src)
		c.Request.ContentLength = int64(tc.declared)
		r := relayBodyReader{active: new(atomic.Int64)}
		body, ok := r.readBody(c, "test", limit)
		r.release()
		if ok != tc.ok || (ok && len(body) != tc.size) {
			t.Fatalf("case %+v: ok=%v size=%d", tc, ok, len(body))
		}
		if !ok && (w.Code != 413 || !strings.Contains(w.Body.String(), "1 MiB")) {
			t.Fatalf("unexpected error: %d %s", w.Code, w.Body)
		}
		if tc.declared > limit && (src.Len() != tc.size || !strings.Contains(w.Body.String(), "1048577")) {
			t.Fatal("should reject the declared length without reading")
		}
	}
}

func TestRelayBodyBudget(t *testing.T) {
	var active atomic.Int64
	first := relayBodyReader{active: &active}
	second := relayBodyReader{active: &active}
	if !first.reserve(480<<20) || !second.reserve(32<<20) || second.reserve(32<<20+1) {
		t.Fatal("wrong aggregate limit")
	}
	second.release()
	if !first.reserve(512<<20) || !second.reserve(16<<20) || active.Load() != 512<<20 {
		t.Fatal("ordinary requests must not compete with large ones")
	}
	// Simulate an unknown length stream crossing the large body threshold.
	second.received = 16 << 20
	second.src = strings.NewReader("a")
	if _, err := second.Read(make([]byte, 1)); err != errLargeBodyBusy {
		t.Fatal("missing backpressure for chunked request", err)
	}
	first.release()
	if active.Load() != 0 {
		t.Fatal("leaked reservation")
	}
}

func TestIntegrationResponsesBodyLimit(t *testing.T) {
	a := integrationApp(t)
	var received atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, err := io.Copy(io.Discard, r.Body)
		if err != nil {
			t.Error(err)
		}
		received.Store(n)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"output":[],"usage":{"input_tokens":17,"output_tokens":1}}`)
	}))
	defer upstream.Close()
	ch := Channel{Name: "test", Enabled: true, BaseURL: upstream.URL + "/v1", Secret: a.seal("mock")}
	e := Employee{Name: "tester", Enabled: true}
	for _, row := range []any{&ch, &e} {
		if err := a.db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := a.db.Create(&Model{Name: "example", ChannelID: ch.ID, Enabled: true}).Error; err != nil {
		t.Fatal(err)
	}
	key, err := createKey(a.db, e.ID, "test")
	if err != nil {
		t.Fatal(err)
	}
	router := a.router()
	body := `{"model":"example","input":"` + strings.Repeat("x", 16<<20) + `"}`
	send := func(status int) {
		t.Helper()
		before := a.largeBodyBytes.Load()
		req := httptest.NewRequest("POST", "http://127.0.0.1/v1/responses", strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:12345"
		req.Header.Set("Authorization", "Bearer "+key)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != status || w.Header().Get("X-Request-Id") == "" || a.largeBodyBytes.Load() != before {
			t.Fatalf("got %d, want %d: %s", w.Code, status, w.Body)
		}
	}
	send(413)
	ticket := token()
	a.sessions[digest(ticket)] = time.Now().Add(time.Minute)
	loginRequest(t, router, ticket, "PUT", "settings/responses", `{"max_mib":512}`, 200)
	a.largeBodyBytes.Store(512 << 20)
	// A full budget must reject before reservation or upstream I/O.
	send(429)
	a.largeBodyBytes.Store(0)
	var count int64
	if err := a.db.Model(&Call{}).Count(&count).Error; err != nil || count != 0 || received.Load() != 0 {
		t.Fatal("rejected body reached billing or upstream")
	}
	send(200)
	if received.Load() < int64(len(body)) {
		t.Fatal("body truncated")
	}
	loginRequest(t, router, ticket, "PUT", "settings/responses", `{"use_config":true}`, 200)
	send(413)
}
