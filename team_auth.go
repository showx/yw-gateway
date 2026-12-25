package main

import (
	"errors"
	"io/fs"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

const teamCookieName = "yw_team"

func portalIndex(root fs.FS, name string) gin.HandlerFunc {
	return func(c *gin.Context) {
		data, err := fs.ReadFile(root, name)
		if err != nil {
			fail(c, 503, "页面尚未构建")
			return
		}
		c.Data(200, "text/html; charset=utf-8", data)
	}
}

// Each UI serves only its own entry page and bundled assets. The home page
// and the console share the root build, including /#dashboard bookmarks.
func (a *App) portalPages(r *gin.Engine, root fs.FS, prefix string) *gin.RouterGroup {
	portal := r.Group(prefix, a.portalOrigin)
	if prefix != "" {
		portal.GET("", func(c *gin.Context) { c.Redirect(http.StatusFound, prefix+"/") })
	}
	page := http.FS(root)
	portal.GET("/", portalIndex(root, strings.TrimPrefix(prefix+"/index.html", "/")))
	portal.GET("/mark.svg", func(c *gin.Context) { c.FileFromFS("/mark.svg", page) })
	portal.GET("/assets/:file", func(c *gin.Context) {
		name := c.Param("file")
		allowed := strings.HasSuffix(name, ".js") || strings.HasSuffix(name, ".css") ||
			((prefix == "" || prefix == "/guide") && strings.HasSuffix(name, ".webp"))
		if !allowed || !fs.ValidPath(name) || strings.ContainsAny(name, "/\\") {
			fail(c, 404, "文件不存在")
			return
		}
		c.FileFromFS(prefix+"/assets/"+name, page)
	})
	return portal
}

func (a *App) registerTeamPortal(r *gin.Engine, root fs.FS) {
	portal := a.portalPages(r, root, "/team")
	api := portal.Group("/api")
	api.GET("/session", a.teamSession)
	api.POST("/login", a.teamLogin)
	api.POST("/logout", a.teamLogout)
	api.Use(a.requireTeamSession)
	api.POST("/password", a.auditTrail, a.changeTeamPassword)
	api.GET("/traffic", a.teamTraffic)
	api.GET("/logs", a.teamLogs)
}

func (a *App) portalOrigin(c *gin.Context) {
	r := c.Request
	c.Header("Cache-Control", "no-store")
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	base, _ := a.lanEndpoints(r)
	lan := base != "" && scheme+"://"+r.Host+"/v1" == base
	// A link from an intranet site can open a static portal page. All
	// data, session and mutation requests still require same-origin access.
	entry := strings.TrimSuffix(r.URL.Path, "/")
	if entry == "/authorize" || strings.HasPrefix(r.URL.Path, "/authorize/") {
		lan = r.TLS != nil && (lan || "https://"+r.Host+"/v1/usage/me" == a.usageURL)
		if r.URL.RawQuery != "" {
			fail(c, 400, "请使用不含参数的员工授权地址")
			return
		}
	}
	navigation := r.Method == "GET" && (r.URL.Path == "/" || entry == "/guide" || entry == "/team" || entry == "/usage" || entry == "/authorize") &&
		r.Header.Get("Sec-Fetch-Mode") == "navigate" && r.Header.Get("Sec-Fetch-Dest") == "document"
	if !directGatewayPeer(r, lan) || (!navigation && !sameOriginRequest(r)) {
		fail(c, 403, "请通过内网入口直连网关")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		if c.ContentType() != "application/json" {
			fail(c, 403, "仅接受同源 JSON 请求")
			return
		}
		limit := int64(8 << 10)
		switch c.FullPath() {
		case "/authorize/api/device/callback", "/authorize/api/callback":
			// Allow the 8 KiB callback plus its JSON envelope and attempt ID.
			limit = 16 << 10
		}
		if strings.HasPrefix(c.FullPath(), "/admin/api/") {
			limit = 128 << 10
		}
		r.Body = http.MaxBytesReader(c.Writer, r.Body, limit)
	}
	c.Header("Referrer-Policy", "no-referrer")
	c.Header("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; object-src 'none'; form-action 'self'")
	c.Next()
}

type teamSessionEntry struct {
	id, version uint64
	expires     time.Time
}
type teamSessions struct {
	mu        sync.Mutex
	sessions  map[string]teamSessionEntry
	attempts  map[string][]time.Time
	verifying int
}

// Call after a versioned account update, in the same transaction. A new
// login must successfully update this same account row before it can commit.
func revokeLeaderSessions(tx *gorm.DB, id uint64, update *gorm.DB) error {
	if update.Error != nil {
		return update.Error
	}
	if update.RowsAffected != 1 {
		return conflict
	}
	return tx.Where("leader_id = ? AND portal = ?", id, teamCookieName).Delete(&portalSession{}).Error
}

func (s *teamSessions) revoke(id, oldVersion uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, entry := range s.sessions {
		if entry.id == id && entry.version <= oldVersion {
			delete(s.sessions, key)
		}
	}
}

// Bound both the number of expensive password checks and the memory used by
// failed logins. Rate limiting is independent of the administrator's login.
func (s *teamSessions) verify(c *gin.Context, username, hash, password string) bool {
	host, _, _ := net.SplitHostPort(c.Request.RemoteAddr)
	keys := []string{"ip:" + host, "user:" + username}
	now := time.Now()
	s.mu.Lock()
	if s.attempts == nil {
		s.attempts = make(map[string][]time.Time)
	}
	for k, v := range s.attempts {
		for len(v) > 0 && now.Sub(v[0]) >= time.Minute {
			v = v[1:]
		}
		if len(v) == 0 {
			delete(s.attempts, k)
		} else {
			s.attempts[k] = v
		}
	}
	if s.verifying >= 4 || len(s.attempts) > 4096 || len(s.attempts[keys[0]]) >= 20 || len(s.attempts[keys[1]]) >= 8 {
		s.mu.Unlock()
		c.Header("Retry-After", "60")
		fail(c, 429, "登录尝试过多，请稍后再试")
		return false
	}
	s.verifying++
	s.mu.Unlock()
	if hash == "" {
		hash = teamDummyHash()
	}
	valid := len(password) <= 72 && bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
	s.mu.Lock()
	s.verifying--
	if valid {
		delete(s.attempts, keys[1])
	} else {
		for _, k := range keys {
			s.attempts[k] = append(s.attempts[k], time.Now())
		}
	}
	s.mu.Unlock()
	return valid
}

var teamDummyHash = sync.OnceValue(func() string {
	b, _ := bcrypt.GenerateFromPassword([]byte(token()), 12)
	return string(b)
})

func teamCookie(c *gin.Context, value string, seconds int) {
	c.SetSameSite(http.SameSiteStrictMode)
	c.SetCookie(portalCookieName(c, teamCookieName), value, seconds, "/team/api", "", c.Request.TLS != nil, true)
}

func (a *App) readTeamSession(c *gin.Context) bool {
	k := currentSessionID(c, teamCookieName)
	s := &a.teamAuth
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.sessions[k]
	if !ok || !entry.expires.After(time.Now()) {
		delete(s.sessions, k)
		return false
	}
	c.Set("teamLeaderID", entry.id)
	c.Set("teamLeaderVersion", entry.version)
	return true
}

func (a *App) requireTeamSession(c *gin.Context) {
	if !a.readTeamSession(c) {
		fail(c, 401, "团队工作台登录已失效，请重新登录")
		return
	}
	c.Next()
}

// Reload authorization inside the same database snapshot as the protected
// query. A cookie alone is never authority to view a group or an amount.
func loadTeamLeader(tx *gorm.DB, c *gin.Context, password bool) (*TeamLeader, error) {
	var l TeamLeader
	q := tx.Where("id=? AND version=? AND enabled=?", c.GetUint64("teamLeaderID"), c.GetUint64("teamLeaderVersion"), true)
	if !password {
		q = q.Omit("Password")
	}
	if err := q.First(&l).Error; err != nil {
		return nil, err
	}
	if !l.hasScope() || l.MustChange && (l.TemporaryUntil == nil || !l.TemporaryUntil.After(tx.NowFunc())) {
		return nil, gorm.ErrRecordNotFound
	}
	return &l, nil
}

func authorizedLeader(tx *gorm.DB, c *gin.Context) (*TeamLeader, error) {
	l, err := loadTeamLeader(tx, c, false)
	if err != nil {
		return nil, err
	}
	if l.MustChange {
		return nil, gorm.ErrRecordNotFound
	}
	return l, nil
}

func teamSessionView(db *gorm.DB, l *TeamLeader) (gin.H, error) {
	resp := gin.H{"authenticated": true, "portal": "team", "name": l.Name, "username": l.Username, "role": l.Role, "must_change": l.MustChange,
		"can_view_logs": false, "can_view_cost": false, "teams": []any{}}
	if !l.MustChange {
		groups := []struct {
			ID   uint64 `json:"id"`
			Name string `json:"name"`
		}{}
		q := l.scopeGroups(db.Table("teams AS t"))
		if err := q.Select("t.id", "t.name").Order("t.id").Scan(&groups).Error; err != nil {
			return nil, err
		}
		resp["teams"] = groups
		resp["can_view_cost"] = l.canReadCost()
		resp["can_view_logs"] = l.canReadLogs()
	}
	return resp, nil
}

func (a *App) teamSession(c *gin.Context) {
	if a.readTeamSession(c) {
		db := a.db.WithContext(c.Request.Context())
		l, err := loadTeamLeader(db, c, false)
		if err == nil {
			var view gin.H
			view, err = teamSessionView(db, l)
			if err == nil {
				c.JSON(200, view)
				return
			}
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			fail(c, 503, "团队身份验证暂时不可用，请稍后重试")
			return
		}
		teamCookie(c, "", -1)
	}
	c.JSON(200, gin.H{"authenticated": false})
}

func (a *App) teamLogin(c *gin.Context) {
	var b struct{ Username, Password string }
	if !bind(c, &b) {
		return
	}
	a.signInTeam(c, loginName(b.Username), b.Password)
}

func (a *App) signInTeam(c *gin.Context, username, password string) {
	if !leaderUsername.MatchString(username) || username == superAdminUsername || len(password) > 72 {
		fail(c, 401, "账号、密码有误或账号已失效")
		return
	}
	var l TeamLeader
	db := a.db.WithContext(c.Request.Context())
	err := db.Where("username=?", username).First(&l).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, 503, "团队身份验证暂时不可用，请稍后重试")
		return
	}
	s := &a.teamAuth
	if !s.verify(c, username, l.Password, password) || l.ID == 0 || !l.Enabled || !l.hasScope() {
		if !c.IsAborted() {
			fail(c, 401, "账号、密码有误或账号已失效")
		}
		return
	}
	now := db.NowFunc()
	if l.MustChange && (l.TemporaryUntil == nil || !l.TemporaryUntil.After(now)) {
		fail(c, 401, "临时密码已过期，请联系超管重置")
		return
	}
	old := currentSessionID(c, teamCookieName)
	v := token()
	lifetime := time.Duration(a.loginHours()) * time.Hour
	if l.MustChange {
		lifetime = min(lifetime, l.TemporaryUntil.Sub(now))
	}
	session := portalSession{ID: portalSessionID(c, v), Portal: teamCookieName, LeaderID: l.ID,
		Version: l.Version, ExpiresAt: now.Add(lifetime)}
	var view gin.H
	err = db.Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&TeamLeader{}).Where("id=? AND version=? AND enabled=?", l.ID, l.Version, true).Update("last_login_at", now)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return conflict
		}
		// The login response must be ready before rotating a working session.
		var err error
		view, err = teamSessionView(tx, &l)
		if err != nil {
			return err
		}
		return session.replace(tx, old)
	})
	if errors.Is(err, conflict) {
		fail(c, 401, "登录状态已改变，请重新登录")
		return
	}
	if !sessionSaved(c, err) {
		return
	}
	s.mu.Lock()
	if s.sessions == nil {
		s.sessions = make(map[string]teamSessionEntry)
	}
	delete(s.sessions, old)
	for key, entry := range s.sessions {
		if !entry.expires.After(now) {
			delete(s.sessions, key)
		}
	}
	s.sessions[session.ID] = teamSessionEntry{l.ID, l.Version, session.ExpiresAt}
	s.mu.Unlock()
	teamCookie(c, v, max(1, int(lifetime.Seconds())))
	c.JSON(200, view)
}

func (a *App) teamLogout(c *gin.Context) {
	id := currentSessionID(c, teamCookieName)
	if id != "" && !sessionSaved(c, deletePortalSession(a.db.WithContext(c.Request.Context()), teamCookieName, id)) {
		return
	}
	a.teamAuth.mu.Lock()
	delete(a.teamAuth.sessions, id)
	a.teamAuth.mu.Unlock()
	teamCookie(c, "", -1)
	ok(c)
}

func (a *App) changeTeamPassword(c *gin.Context) {
	var b struct {
		Old      string `json:"old_password"`
		Password string `json:"password"`
	}
	if !bind(c, &b) {
		return
	}
	if utf8.RuneCountInString(strings.TrimSpace(b.Password)) < 12 || len(b.Password) > 72 || b.Old == b.Password {
		fail(c, 400, "请输入不同的新密码，至少 12 个字符，最多 72 字节")
		return
	}
	db := a.db.WithContext(c.Request.Context())
	l, err := loadTeamLeader(db, c, true)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, 401, "登录已失效，请重新登录")
		return
	}
	if err != nil {
		fail(c, 503, "团队身份验证暂时不可用，请稍后重试")
		return
	}
	auditTarget(c, l.ID)
	if !a.teamAuth.verify(c, l.Username, l.Password, b.Old) {
		if !c.IsAborted() {
			fail(c, 400, "原密码错误")
		}
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(b.Password), 12)
	if !checked(c, err) {
		return
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&TeamLeader{}).Where("id=? AND version=? AND enabled=?", l.ID, l.Version, true).
			Where("must_change = ? OR temporary_until > ?", false, tx.NowFunc()).
			Updates(map[string]any{"password": string(hash), "must_change": false, "temporary_until": nil, "version": gorm.Expr("version+1")})
		return revokeLeaderSessions(tx, l.ID, result)
	})
	if errors.Is(err, conflict) {
		fail(c, 401, "登录已失效，请重新登录")
		return
	}
	if !sessionSaved(c, err) {
		return
	}
	a.teamAuth.revoke(l.ID, l.Version)
	teamCookie(c, "", -1)
	ok(c)
}
