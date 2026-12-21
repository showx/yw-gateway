package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/mod/semver"
)

// A model lookup, quota check and every chat all start separate CLI processes.
// Avoid starting additional version probes for each request.
var cliCache struct {
	sync.Mutex
	path  string
	until time.Time
}

func codexExecutable() (string, error) {
	cliCache.Lock()
	defer cliCache.Unlock()
	if time.Now().Before(cliCache.until) && codexFile(cliCache.path) {
		return cliCache.path, nil
	}
	name := "codex"
	if runtime.GOOS == "windows" {
		name = "codex.exe"
	}
	var paths []string
	if path, err := exec.LookPath(name); err == nil {
		paths = append(paths, path)
	}
	paths = append(paths, installedCodexPaths()...)
	path := newestCodex(paths, codexVersion)
	if path == "" {
		return "", errors.New("未找到 Codex CLI，请先安装后重启网关")
	}
	cliCache.path, cliCache.until = path, time.Now().Add(5*time.Minute)
	return path, nil
}

func codexFile(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func newestCodex(paths []string, probe func(string) string) string {
	var files []string
	for _, path := range paths {
		if codexFile(path) && !slices.ContainsFunc(files, func(p string) bool { return strings.EqualFold(p, path) }) {
			files = append(files, path)
		}
	}
	if len(files) == 0 {
		return ""
	}
	// Keep the original search order on ties or if no version can be read.
	best := files[0]
	if len(files) > 1 {
		version := probe(best)
		for _, path := range files[1:] {
			if v := probe(path); semver.Compare(v, version) > 0 {
				best, version = path, v
			}
		}
	}
	return best
}

func codexVersion(path string) string {
	scratch, err := os.MkdirTemp("", "yw-codex-version-")
	if err != nil {
		return ""
	}
	defer os.RemoveAll(scratch)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--version")
	cmd.Dir = scratch
	cmd.Env = codexEnv(scratch)
	cmd.WaitDelay = 250 * time.Millisecond
	hideConsole(cmd)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	version, ok := strings.CutPrefix(strings.TrimSpace(string(out)), "codex-cli ")
	if !ok {
		return ""
	}
	return semver.Canonical("v" + strings.TrimPrefix(version, "v"))
}
