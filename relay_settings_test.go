package main

import (
	"testing"
	"time"
)

func TestAdminResponsesLimit(t *testing.T) {
	a := integrationApp(t)
	a.cfg.ResponsesMaxMiB = 512
	ticket := token()
	a.sessions[digest(ticket)] = time.Now().Add(time.Minute)
	r := a.router()
	const endpoint = "settings/responses"
	loginRequest(t, r, "invalid", "GET", "settings", "", 401)
	loginRequest(t, r, "invalid", "PUT", endpoint, `{"max_mib":1}`, 401)

	check := func(want responsesLimitView) {
		t.Helper()
		type settings struct {
			Body responsesLimitView `json:"responses_body"`
		}
		got := readIntegration[settings](t, loginRequest(t, r, ticket, "GET", "settings", "", 200))
		if got.Body != want || a.relayBodyLimit("/v1/responses") != int64(want.MaxMiB)<<20 {
			t.Fatalf("settings %+v, relay %d bytes, want %+v", got.Body, a.relayBodyLimit("/v1/responses"), want)
		}
		if a.relayBodyLimit("/v1/messages") != 16<<20 {
			t.Fatal("Responses override affected Messages")
		}
	}
	save := func(body string, want responsesLimitView) {
		t.Helper()
		data := loginRequest(t, r, ticket, "PUT", endpoint, body, 200)
		if got := readIntegration[responsesLimitView](t, data); got != want {
			t.Fatalf("save returned %+v, want %+v", got, want)
		}
		check(want)
	}
	// A different startup value distinguishes a cleared override from a
	// persisted copy of the old configuration.
	restart := func(want responsesLimitView) {
		t.Helper()
		next := &App{db: a.db, cfg: Config{ResponsesMaxMiB: 32}}
		if err := next.loadRelaySetting(); err != nil {
			t.Fatal(err)
		}
		if got := next.responsesBodyLimit(); got != want {
			t.Fatalf("reload returned %+v, want %+v", got, want)
		}
	}
	config := responsesLimitView{MaxMiB: 512, ConfigMiB: 512}
	check(config)
	save(`{"max_mib":512}`, responsesLimitView{MaxMiB: 512, ConfigMiB: 512, Overridden: true})
	minimum := responsesLimitView{MaxMiB: 1, ConfigMiB: 512, Overridden: true}
	save(`{"max_mib":1}`, minimum)
	invalid := []string{
		`{}`, `{"max_mib":null}`, `{"max_mib":0}`, `{"max_mib":-1}`,
		`{"max_mib":513}`, `{"max_mib":1.5}`, `{"max_mib":"32"}`,
		`{"use_config":false}`, `{"max_mib":32,"use_config":true}`,
	}
	for _, body := range invalid {
		loginRequest(t, r, ticket, "PUT", endpoint, body, 400)
	}
	check(minimum)
	restart(responsesLimitView{MaxMiB: 1, ConfigMiB: 32, Overridden: true})
	save(`{"use_config":true}`, config)
	restart(responsesLimitView{MaxMiB: 32, ConfigMiB: 32})

	type audit struct{ Total, Success, Failed int }
	result := readIntegration[audit](t, loginRequest(t, r, ticket, "GET", "audit?resource=settings&action=body_limit", "", 200))
	if result.Success != 3 || result.Failed != len(invalid) || result.Total != 3+len(invalid) {
		t.Fatalf("unexpected settings audit: %+v", result)
	}

	// Losing the settings table in the isolated test DB must not publish a
	// change that could not be persisted.
	if err := a.db.Migrator().DropTable(&relaySetting{}); err != nil {
		t.Fatal(err)
	}
	loginRequest(t, r, ticket, "PUT", endpoint, `{"max_mib":64}`, 500)
	check(config)
}
