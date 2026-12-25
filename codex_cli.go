package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/mod/semver"
)

// Paths can contain the Windows account name. Only expose the source and
// parsed version in the admin console.
type codexCandidate struct {
	path     string
	Source   string `json:"source"`
	Version  string `json:"version"`
	Selected bool   `json:"selected"`
}

type codexSelection struct {
	path         string
	probed       bool
	CheckedAt    time.Time        `json:"checked_at"`
	Candidates   []codexCandidate `json:"candidates"`
	GuideVersion string           `json:"guide_version"`
	BelowGuide   bool             `json:"below_guide"`
}

type codexResolver struct {
	find    func() []codexCandidate
	probe   func(string) string
	mu      sync.Mutex
	current atomic.Pointer[codexSelection]
}

var cliCache = &codexResolver{find: codexPaths, probe: codexVersion}

type codexLookup int

const (
	lookupExecutable codexLookup = iota
	lookupVersions
	refreshVersions
)

func codexExecutable() (string, error) {
	path := cliCache.resolve(lookupExecutable).path
	if path == "" {
		return "", errors.New("未找到 Codex CLI，请先安装后重启网关")
	}
	return path, nil
}

func (r *codexResolver) status(c *gin.Context) {
	mode := lookupVersions
	if c.Request.Method == http.MethodPost {
		mode = refreshVersions
	}
	c.JSON(http.StatusOK, r.resolve(mode))
}

func (s *codexSelection) usable(inspect bool) bool {
	return s != nil && (!inspect || s.probed) && time.Since(s.CheckedAt) < 5*time.Minute && codexFile(s.path)
}

// Publish immutable snapshots so a manual refresh cannot stall requests that
// already have a usable CLI. Concurrent refreshes share the same probes.
func (r *codexResolver) resolve(mode codexLookup) *codexSelection {
	inspect := mode != lookupExecutable
	previous := r.current.Load()
	if mode != refreshVersions && previous.usable(inspect) {
		return previous
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if s := r.current.Load(); s != previous && s.usable(inspect) {
		return s
	}
	s := newestCodex(r.find(), r.probe, inspect)
	r.current.Store(s)
	return s
}

func codexPaths() []codexCandidate {
	name := "codex"
	if runtime.GOOS == "windows" {
		name = "codex.exe"
	}
	var paths []codexCandidate
	if path, err := exec.LookPath(name); err == nil {
		paths = append(paths, codexCandidate{path: path, Source: "path"})
	}
	return append(paths, installedCodexPaths()...)
}

func codexFile(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func newestCodex(paths []codexCandidate, probe func(string) string, inspect bool) *codexSelection {
	files := make([]codexCandidate, 0, len(paths))
	for _, file := range paths {
		if codexFile(file.path) && !slices.ContainsFunc(files, func(p codexCandidate) bool { return strings.EqualFold(p.path, file.path) }) {
			files = append(files, file)
		}
	}
	// With just one installation, only the admin view needs --version.
	probed := inspect || len(files) > 1
	best := 0
	if probed {
		for i := range files {
			files[i].Version = probe(files[i].path)
			// Keep the original search order on ties or when all probes fail.
			if semver.Compare(files[i].Version, files[best].Version) > 0 {
				best = i
			}
		}
	}
	s := &codexSelection{Candidates: files, CheckedAt: time.Now(), probed: probed, GuideVersion: "v" + guideCodexVersion}
	if len(files) > 0 {
		files[best].Selected = true
		s.path = files[best].path
		v := files[best].Version
		s.BelowGuide = v != "" && semver.Compare(v, s.GuideVersion) < 0
	}
	return s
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
