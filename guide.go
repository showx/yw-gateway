package main

import (
	"io/fs"
	"net"
	"net/http"
	"os"
	"slices"

	"github.com/gin-gonic/gin"
)

func (a *App) registerGuide(r *gin.Engine, root fs.FS) {
	// Keep loopback console links (including /#employees) intact. Choose
	// the page by the connection peer, never by an untrusted Host header.
	admin := portalIndex(root, "index.html")
	guide := portalIndex(root, "guide/index.html")
	r.GET("/", func(c *gin.Context) {
		guard, page := a.portalOrigin, guide
		if net.ParseIP(c.RemoteIP()).IsLoopback() {
			guard, page = a.localOnly, admin
		}
		guard(c)
		if !c.IsAborted() {
			page(c)
		}
	})
	portal := a.portalPages(r, root, "/guide")
	portal.GET("/info", a.guideInfo)
	portal.GET("/files/:file", guideDownload)
	portal.HEAD("/files/:file", guideDownload)
}

var guideDownloads = []string{
	"ChatGPT-Installer.exe",
	"CC-Switch-4.0.57.msi",
	"Codex-CLI-0.179.0.tar.gz",
	"Clash-Verge-2.6.0.exe",
}

// Optional installers live outside the embedded UI. Never expose a directory
// listing or follow links to other files, even for an approved filename.
func guideDirectory() *os.Root {
	info, err := os.Lstat("downloads")
	if err != nil || !info.IsDir() {
		return nil
	}
	dir, err := os.OpenRoot("downloads")
	if err != nil {
		return nil
	}
	return dir
}

func (a *App) guideInfo(c *gin.Context) {
	base := a.lanBase
	if base == "" {
		base = a.apiBase()
	}
	files := make(map[string]int64)
	if dir := guideDirectory(); dir != nil {
		defer dir.Close()
		for _, name := range guideDownloads {
			if info, err := dir.Lstat(name); err == nil && info.Mode().IsRegular() {
				files[name] = info.Size()
			}
		}
	}
	c.JSON(200, gin.H{"base": base, "usageURL": a.codexUsageURL(), "files": files})
}

func guideDownload(c *gin.Context) {
	name := c.Param("file")
	dir := guideDirectory()
	if dir == nil {
		fail(c, 404, "文件不存在")
		return
	}
	defer dir.Close()
	if !slices.Contains(guideDownloads, name) {
		fail(c, 404, "文件不存在")
		return
	}
	info, err := dir.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		fail(c, 404, "文件不存在")
		return
	}
	file, err := dir.Open(name)
	if err != nil {
		fail(c, 404, "文件不存在")
		return
	}
	defer file.Close()
	current, err := file.Stat()
	if err != nil || !os.SameFile(info, current) {
		fail(c, 404, "文件不存在")
		return
	}
	c.Header("Content-Type", "application/octet-stream")
	c.Header("Content-Disposition", `attachment; filename="`+name+`"`)
	http.ServeContent(c.Writer, c.Request, name, current.ModTime(), file)
}
