package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNewestCodex(t *testing.T) {
	dir := t.TempDir()
	standalone := filepath.Join(dir, "standalone.exe")
	desktop := filepath.Join(dir, "desktop.exe")
	for _, path := range []string{standalone, desktop} {
		if err := os.WriteFile(path, nil, 0700); err != nil {
			t.Fatal(err)
		}
	}
	paths := []codexCandidate{
		{path: "codex.exe"}, {path: dir}, {path: standalone, Source: "path"},
		{path: standalone, Source: "standalone"}, {path: desktop, Source: "desktop"},
	}
	for _, tc := range []struct{ name, standaloneVersion, desktopVersion, want string }{
		{"newer bundled prerelease", "v0.163.0", "v0.179.0-alpha.5.1", desktop},
		{"newer standalone", "v0.100.0", "v0.99.9", standalone},
		{"stable over same prerelease", "v0.179.0-alpha.5.1", "v0.179.0", desktop},
		{"equal keeps PATH", "v1.0.0", "v1.0.0", standalone},
		{"failed desktop probe", "v1.0.0", "", standalone},
		{"failed standalone probe", "", "v1.0.0", desktop},
		{"both probes failed", "", "", standalone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := map[string]int{}
			got := newestCodex(paths, func(p string) string {
				calls[p]++
				if p == standalone {
					return tc.standaloneVersion
				}
				return tc.desktopVersion
			}, false)
			if got.path != tc.want || len(calls) != 2 || calls[standalone] != 1 || calls[desktop] != 1 {
				t.Fatalf("got %q, want %q, probes %v", got.path, tc.want, calls)
			}
			files := got.Candidates
			if len(files) != 2 || files[0].Source != "path" || files[1].Source != "desktop" ||
				files[0].Version != tc.standaloneVersion || files[1].Version != tc.desktopVersion ||
				files[0].Selected != (tc.want == standalone) || files[1].Selected != (tc.want == desktop) {
				t.Fatalf("incorrect selection details: %+v", files)
			}
		})
	}
	if err := os.Remove(desktop); err != nil {
		t.Fatal(err)
	}
	noProbe := func(string) string { t.Fatal("unnecessary probe"); return "" }
	if got := newestCodex(paths, noProbe, false); got.path != standalone {
		t.Fatal("missing desktop CLI should fall back to standalone")
	}
	if got := newestCodex([]codexCandidate{{path: desktop}}, noProbe, false); got.path != "" {
		t.Fatal("missing CLI should not be selected")
	}
}

func TestCodexCLIAdminStatus(t *testing.T) {
	dir := t.TempDir()
	first, second := filepath.Join(dir, "private-name.exe"), filepath.Join(dir, "private-desktop.exe")
	install := func(path string) {
		t.Helper()
		if err := os.WriteFile(path, nil, 0700); err != nil {
			t.Fatal(err)
		}
	}
	versions := map[string]string{first: "v0.99.0", second: "v" + guideCodexVersion}
	probes := 0
	old := cliCache
	t.Cleanup(func() { cliCache = old })
	cliCache = &codexResolver{
		find: func() []codexCandidate {
			return []codexCandidate{{path: first, Source: "path"}, {path: second, Source: "desktop"}}
		},
		probe: func(path string) string { probes++; return versions[path] },
	}
	ticket := token()
	a := &App{sessions: map[string]time.Time{digest(ticket): time.Now().Add(time.Minute)}}
	r := a.router()
	const route = "settings/codex-cli"
	loginRequest(t, r, "unknown", "GET", route, "", 401)
	loginRequest(t, r, "unknown", "POST", route+"/refresh", "{}", 401)
	check := func(refresh bool) codexSelection {
		t.Helper()
		method, endpoint := "GET", route
		if refresh {
			method, endpoint = "POST", route+"/refresh"
		}
		body := loginRequest(t, r, ticket, method, endpoint, "{}", 200)
		if strings.Contains(string(body), "private-") {
			t.Fatal("exposed an executable path")
		}
		s := readIntegration[codexSelection](t, body)
		if s.CheckedAt.IsZero() || s.Candidates == nil || s.GuideVersion != "v"+guideCodexVersion {
			t.Fatalf("incomplete detection result: %s", body)
		}
		return s
	}
	if s := check(false); len(s.Candidates) != 0 || s.BelowGuide {
		t.Fatal("missing CLI must be distinct from an old version")
	}
	install(first)
	if path, err := codexExecutable(); err != nil || path != first || probes != 0 {
		t.Fatal("single installation should not trigger a probe during relay")
	}
	s := check(false)
	if len(s.Candidates) != 1 || !s.Candidates[0].Selected || !s.BelowGuide || probes != 1 {
		t.Fatal("expected single-install version warning")
	}
	install(second)
	if cached := check(false); !cached.CheckedAt.Equal(s.CheckedAt) || probes != 1 {
		t.Fatal("expected cached result")
	}
	s = check(true)
	if len(s.Candidates) != 2 || !s.Candidates[1].Selected || s.BelowGuide || probes != 3 {
		t.Fatal("manual refresh should select the newly installed guide version")
	}
	if path, err := codexExecutable(); err != nil || path != second || probes != 3 {
		t.Fatal("relay and admin must share the refreshed selection")
	}
	if err := os.Remove(second); err != nil {
		t.Fatal(err)
	}
	versions[first] = ""
	if s = check(false); len(s.Candidates) != 1 || !s.Candidates[0].Selected || s.Candidates[0].Version != "" || s.BelowGuide {
		t.Fatal("expected unreadable version after the selected executable disappeared")
	}
	check(false)
	if probes != 4 {
		t.Fatal("repeated status queries should cache a failed version probe")
	}
}

func TestCodexRefreshKeepsCachedRelayAvailable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "codex.exe")
	if err := os.WriteFile(path, nil, 0700); err != nil {
		t.Fatal(err)
	}
	started, resume := make(chan struct{}), make(chan struct{})
	r := codexResolver{
		find: func() []codexCandidate { return []codexCandidate{{path: path, Source: "path"}} },
		probe: func(string) string {
			close(started)
			<-resume
			return "v1.0.0"
		},
	}
	original := r.resolve(lookupExecutable)
	refreshed := make(chan *codexSelection, 1)
	go func() { refreshed <- r.resolve(refreshVersions) }()
	<-started
	relay := make(chan *codexSelection, 1)
	go func() { relay <- r.resolve(lookupExecutable) }()
	select {
	case got := <-relay:
		if got != original {
			t.Error("cached CLI changed while probing")
		}
	case <-time.After(time.Second):
		t.Error("refresh blocked the relay")
	}
	close(resume)
	s := <-refreshed
	if s == original || r.resolve(lookupVersions) != s || s.Candidates[0].Version != "v1.0.0" {
		t.Fatal("refresh did not publish the new result")
	}
	expired := *s
	expired.CheckedAt = time.Now().Add(-5 * time.Minute)
	if expired.usable(false) {
		t.Fatal("expired selection still usable")
	}
}
