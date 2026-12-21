package main

import (
	"os"
	"path/filepath"
	"testing"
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
			got := newestCodex([]string{"codex.exe", dir, standalone, standalone, desktop}, func(p string) string {
				calls[p]++
				if p == standalone {
					return tc.standaloneVersion
				}
				return tc.desktopVersion
			})
			if got != tc.want || len(calls) != 2 || calls[standalone] != 1 || calls[desktop] != 1 {
				t.Fatalf("got %q, want %q, probes %v", got, tc.want, calls)
			}
		})
	}
	if err := os.Remove(desktop); err != nil {
		t.Fatal(err)
	}
	noProbe := func(string) string { t.Fatal("unnecessary probe"); return "" }
	if got := newestCodex([]string{desktop, standalone, standalone}, noProbe); got != standalone {
		t.Fatal("missing desktop CLI should fall back to standalone")
	}
	if got := newestCodex([]string{desktop}, noProbe); got != "" {
		t.Fatal("missing CLI should not be selected")
	}
}
