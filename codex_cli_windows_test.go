package main

import (
	"path/filepath"
	"testing"
)

func TestCodexPackageRoot(t *testing.T) {
	const name = "OpenAI.Codex_1.2.3.4_x64__2p2nqsd0c76g0"
	t.Setenv("ProgramFiles", `C:\Program Files`)
	for _, dir := range []string{`C:\Program Files\WindowsApps`, `D:\WindowsApps`} {
		if !codexPackageRoot(filepath.Join(dir, name), name) {
			t.Errorf("rejected installed package in %s", dir)
		}
	}
	for _, root := range []string{
		name, `\\server\share\WindowsApps\` + name, `C:\temp\WindowsApps\` + name,
		`C:\Program Files\WindowsApps\another-package`, `C:\WindowsApps\..\` + name,
	} {
		if codexPackageRoot(root, name) {
			t.Errorf("accepted unexpected package root %q", root)
		}
	}
}
