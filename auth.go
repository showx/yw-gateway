package main

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

func fail(c *gin.Context, code int, s string) { c.AbortWithStatusJSON(code, gin.H{"error": s}) }
func ok(c *gin.Context)                       { c.JSON(200, gin.H{"ok": true}) }
func checked(c *gin.Context, err error) bool {
	if err == nil {
		return true
	}
	switch {
	case errors.Is(err, gorm.ErrDuplicatedKey):
		fail(c, 409, "名称重复，或同一渠道已有这个模型")
	case errors.Is(err, conflict):
		fail(c, 409, "记录已变更，请刷新后重试")
	case errors.Is(err, gorm.ErrRecordNotFound):
		fail(c, 404, "记录不存在")
	default:
		fail(c, 500, "数据库操作失败，请检查本机服务")
	}
	return false
}
func bind(c *gin.Context, v any) bool {
	if c.ShouldBindJSON(v) != nil {
		fail(c, 400, "请检查提交的字段和数值")
		return false
	}
	return true
}
func (a *App) apiBase() string { return fmt.Sprintf("http://127.0.0.1:%d/v1", a.cfg.Port) }

const (
	cookie             = "yw_admin"
	superAdminUsername = "admin"
)

func loginName(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// Browsers share cookies across HTTP and HTTPS on a host. Separate both
// cookie names and server-side session IDs, including for OAuth ownership.
func portalCookieName(c *gin.Context, name string) string {
	if c.Request.TLS != nil {
		return "__Secure-" + name
	}
	return name
}

func portalSessionID(c *gin.Context, value string) string {
	if c.Request.TLS != nil {
		return "tls:" + digest(value)
	}
	return digest(value)
}

func currentSessionID(c *gin.Context, name string) string {
	v, _ := c.Cookie(portalCookieName(c, name))
	if v == "" {
		return ""
	}
	return portalSessionID(c, v)
}

func (a *App) logged(c *gin.Context) bool {
	id := currentSessionID(c, cookie)
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sessions[id].After(time.Now())
}
func (a *App) requireAdmin(c *gin.Context) {
	if !a.logged(c) {
		fail(c, 401, "请先登录")
		return
	}
	c.Next()
}
func (a *App) session(c *gin.Context) {
	var n int64
	if err := a.db.WithContext(c.Request.Context()).Model(&Admin{}).Count(&n).Error; err != nil {
		fail(c, 503, "管理员身份验证暂时不可用，请稍后重试")
		return
	}
	c.JSON(200, gin.H{"setup": n == 0, "setup_blocked": n == 0 && !directGatewayPeer(c.Request, false),
		"authenticated": a.logged(c), "api_base": a.apiBase()})
}
func adminCookie(c *gin.Context, value string, seconds int) {
	c.SetSameSite(http.SameSiteStrictMode)
	c.SetCookie(portalCookieName(c, cookie), value, seconds, "/admin/api", "", c.Request.TLS != nil, true)
}
func (a *App) logout(c *gin.Context) {
	id := currentSessionID(c, cookie)
	if id != "" {
		if !sessionSaved(c, deletePortalSession(a.db.WithContext(c.Request.Context()), cookie, id)) {
			return
		}
		a.mu.Lock()
		delete(a.sessions, id)
		a.mu.Unlock()
		a.oauth.cancelAll(id)
	}
	adminCookie(c, "", -1)
	ok(c)
}
func (a *App) auth(c *gin.Context) {
	change, setup := strings.HasSuffix(c.FullPath(), "/password"), strings.HasSuffix(c.FullPath(), "/setup")
	// Bootstrap is the only operation that grants access without an existing password.
	if setup && !directGatewayPeer(c.Request, false) {
		fail(c, 403, "请先在网关电脑上设置超级管理员密码")
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Old      string `json:"old_password"`
	}
	// Older console clients sent only a password. An explicit account name
	// must match its own credential store, with no fallback on failure.
	body.Username = superAdminUsername
	if !bind(c, &body) {
		return
	}
	if !setup && !change {
		if name := loginName(body.Username); name != superAdminUsername {
			a.signInTeam(c, name, body.Password)
			return
		}
	}
	if (change || setup) && (utf8.RuneCountInString(strings.TrimSpace(body.Password)) < 12 || len(body.Password) > 72) {
		fail(c, 400, "密码至少 12 个字符，最多 72 字节")
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	for len(a.failures) > 0 && now.Sub(a.failures[0]) > time.Minute {
		a.failures = a.failures[1:]
	}
	if len(a.failures) >= 8 {
		fail(c, 429, "操作过于频繁，请一分钟后再试")
		return
	}
	db := a.db.WithContext(c.Request.Context())
	var row Admin
	if setup {
		var count int64
		if !checked(c, db.Model(&Admin{}).Count(&count).Error) {
			return
		}
		if count != 0 {
			fail(c, 409, "超级管理员已经初始化，请登录")
			return
		}
	} else {
		pass := body.Password
		if change {
			pass = body.Old
		}
		err := db.First(&row, 1).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			fail(c, 503, "管理员身份验证暂时不可用，请稍后重试")
			return
		}
		if err != nil || len(pass) > 72 || bcrypt.CompareHashAndPassword([]byte(row.Password), []byte(pass)) != nil {
			a.failures = append(a.failures, now)
			fail(c, 401, "密码错误")
			return
		}
	}
	if setup || change {
		b, err := bcrypt.GenerateFromPassword([]byte(body.Password), 12)
		if err != nil {
			fail(c, 400, "密码格式错误")
			return
		}
		row = Admin{ID: 1, Password: string(b)}
	}
	previous := currentSessionID(c, cookie)
	v := token()
	lifetime := time.Duration(a.loginHours()) * time.Hour
	session := portalSession{ID: portalSessionID(c, v), Portal: cookie, AdminTag: digest(row.Password), ExpiresAt: db.NowFunc().Add(lifetime)}
	err := db.Transaction(func(tx *gorm.DB) error {
		if setup {
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
		} else if change {
			if err := tx.Model(&row).Update("password", row.Password).Error; err != nil {
				return err
			}
		}
		if setup || change {
			if err := tx.Where("portal = ?", cookie).Delete(&portalSession{}).Error; err != nil {
				return err
			}
		}
		if change {
			return nil
		}
		return session.replace(tx, previous)
	})
	if !sessionSaved(c, err) {
		return
	}
	if setup || change {
		clear(a.sessions)
		a.oauth.cancelAll("")
	} else if previous != "" {
		delete(a.sessions, previous)
		a.oauth.cancelAll(previous)
	}
	a.failures = nil
	if change {
		adminCookie(c, "", -1)
		ok(c)
		return
	}
	for k, expiry := range a.sessions {
		if expiry.Before(now) {
			delete(a.sessions, k)
		}
	}
	a.sessions[session.ID] = session.ExpiresAt
	adminCookie(c, v, int(lifetime.Seconds()))
	c.JSON(200, gin.H{"setup": false, "authenticated": true, "portal": "console", "api_base": a.apiBase()})
}

// Packaging can identify a tested build without changing the local default.
var gatewayVersion = "1.7.5-local"

func (a *App) settings(c *gin.Context) {
	base, usage := a.lanEndpoints(c.Request)
	c.JSON(200, gin.H{"api_base": a.apiBase(), "lan_base": base, "lan_enabled": a.lanBase != "", "port": a.cfg.Port, "timezone": a.loc.String(), "version": gatewayVersion, "concurrency": a.cfg.Concurrency, "timeout": a.cfg.Timeout,
		"session_hours":   a.loginHours(),
		"timeout_policy":  a.cfg.TimeoutPolicy,
		"lan_http_compat": a.cfg.LANHTTPCompat && a.lanBase != "",
		"responses_body":  a.responsesBodyLimit(),
		"chatgpt_output":  a.chatGPTOutputLimit(),
		"traffic_policy":  a.currentTrafficPolicy(),
		// usageCA contains the re-encoded public CA only, as in the employee ZIP.
		"codex_usage_url": usage, "codex_usage_bundle": len(a.usageCA) > 0, "codex_usage_ca": string(a.usageCA),
		"usage_cert": a.usageCert})
}
