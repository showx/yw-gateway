package main

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// Explorer typically only sees the standalone CLI on PATH. WindowsApps may
// deny directory listings, so use the current user's registered package names.
func installedCodexPaths() []codexCandidate {
	paths := []codexCandidate{{
		path:   filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "OpenAI", "Codex", "bin", "codex.exe"),
		Source: "standalone",
	}}
	const packages = `Software\Classes\Local Settings\Software\Microsoft\Windows\CurrentVersion\AppModel\Repository\Packages`
	key, err := registry.OpenKey(registry.CURRENT_USER, packages, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return paths
	}
	defer key.Close()
	names, err := key.ReadSubKeyNames(-1)
	if err != nil {
		return paths
	}
	for _, name := range names {
		if ok, _ := filepath.Match("OpenAI.Codex_*__2p2nqsd0c76g0", name); !ok {
			continue
		}
		pkg, err := registry.OpenKey(key, name, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		root, _, err := pkg.GetStringValue("PackageRootFolder")
		pkg.Close()
		if err == nil && codexPackageRoot(root, name) {
			paths = append(paths, codexCandidate{path: filepath.Join(root, "app", "resources", "codex.exe"), Source: "desktop"})
		}
	}
	return paths
}

// Never run a registry-supplied command or accept a network share.
func codexPackageRoot(root, name string) bool {
	volume := filepath.VolumeName(root)
	if len(volume) != 2 || !filepath.IsAbs(root) || filepath.Base(name) != name {
		return false
	}
	return strings.EqualFold(root, filepath.Join(os.Getenv("ProgramFiles"), "WindowsApps", name)) ||
		strings.EqualFold(root, filepath.Join(volume+`\`, "WindowsApps", name))
}
