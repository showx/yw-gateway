package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/gin-gonic/gin"
)

// Only publish the operational fields the admin console needs. Do not expose
// the watchdog session, command lines, local file paths, or raw error strings.
type supervisorSummary struct {
	State     string    `json:"state"`
	Heartbeat time.Time `json:"heartbeat_at"`
	Restarts  int       `json:"restart_count"`
}
type backupSummary struct {
	Status  string    `json:"status"`
	Checked time.Time `json:"checked_at"`
	Last    time.Time `json:"last_success"`
	Size    int64     `json:"size_bytes"`
}

func loadStatus(path string, target any) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 16384 {
		return false
	}
	// Windows can briefly reject concurrent reads during an atomic rename.
	for i := 0; i < 3; i++ {
		raw, err := os.ReadFile(path)
		if err == nil {
			return json.Unmarshal(raw, target) == nil
		}
		if i < 2 {
			time.Sleep(15 * time.Millisecond)
		}
	}
	return false
}
func statusRecent(now, t time.Time, timeout time.Duration) bool {
	return !t.IsZero() && now.Sub(t) <= timeout && !t.After(now.Add(time.Minute))
}
func guardStatus(dir string, now time.Time) supervisorSummary {
	var s struct {
		supervisorSummary
		Worker int `json:"worker_pid"`
	}
	if !loadStatus(filepath.Join(dir, "watchdog.json"), &s) {
		return supervisorSummary{State: "unknown"}
	}
	if s.State != "running" || s.Worker != os.Getpid() || !statusRecent(now, s.Heartbeat, 2*time.Minute) {
		s.State = "inactive"
	}
	return s.supervisorSummary
}
func backupStatus(dir string, now time.Time) backupSummary {
	var raw struct {
		Status  string `json:"status"`
		Checked string `json:"checked_at"`
		Last    string `json:"last_success"`
		Size    int64  `json:"size_bytes"`
	}
	if !loadStatus(filepath.Join(dir, "auto-backup.json"), &raw) {
		return backupSummary{Status: "unknown"}
	}
	checked, _ := time.Parse(time.RFC3339Nano, raw.Checked)
	last, _ := time.Parse(time.RFC3339Nano, raw.Last)
	b := backupSummary{Status: raw.Status, Checked: checked, Last: last, Size: raw.Size}
	switch b.Status {
	case "ok":
		if !statusRecent(now, b.Last, 25*time.Hour) || !statusRecent(now, b.Checked, 35*time.Minute) || b.Size <= 0 {
			b.Status = "stale"
		}
	case "running":
		if !statusRecent(now, b.Checked, 35*time.Minute) {
			b.Status = "stale"
		}
	case "error":
	default:
		b.Status = "unknown"
	}
	return b
}
func (a *App) operations(c *gin.Context) {
	now := time.Now()
	var channels []Channel
	if !checked(c, a.db.WithContext(c.Request.Context()).Select("id, protocol, base_url, secret, enabled").Where("enabled=1 AND auth_type = ?", "api_key").Find(&channels).Error) {
		return
	}
	problems := make(map[uint64]*ChannelBreakerView)
	for _, ch := range channels {
		if v := a.breakers.view(ch); v != nil {
			problems[ch.ID] = v
		}
	}
	c.JSON(200, gin.H{
		"watchdog": guardStatus(".private", now), "backup": backupStatus(".private", now), "issues": problems,
		"lan_configured": a.cfg.LAN != "", "lan_enabled": a.lanBase != "", "lan_tls": a.cfg.LANTLS, "cert_expires": a.lanCertExpiry,
		"lan_http_compat": a.cfg.LANHTTPCompat && a.lanBase != "", "lan_http_last_seen": a.lanHTTPLastSeen.Load(),
		"usage_tls_required": a.cfg.usesUsageListener(), "usage_cert": a.usageCert,
		"usage_port_unavailable": a.cfg.usesUsageListener() && a.usageURL == "",
	})
}
