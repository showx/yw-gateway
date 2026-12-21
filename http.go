package main

import (
	"embed"
	"github.com/gin-gonic/gin"
	"io/fs"
	"net"
	"net/http"
	"strings"
)

//go:embed frontend/dist
var dist embed.FS

func (a *App) router() *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.SetTrustedProxies(nil)
	r.RedirectTrailingSlash = false
	// A panic must never cause upstream or employee credentials to be dumped.
	r.Use(func(c *gin.Context) {
		defer func() {
			if recover() != nil {
				c.Abort()
				if !c.Writer.Written() {
					fail(c, 500, "请求处理异常")
				}
			}
		}()
		host, _, _ := net.SplitHostPort(c.Request.RemoteAddr)
		ip := net.ParseIP(host)
		if !ip.IsLoopback() && !ip.IsPrivate() {
			fail(c, 403, "仅允许本机与内网访问")
			return
		}
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("X-Frame-Options", "DENY")
		// The dedicated TLS listener only serves monthly usage and the
		// employee authorization portal. Check transport and matched routes.
		if c.Request.TLS != nil && !a.cfg.LANTLS && !(c.Request.Method == "GET" && c.FullPath() == "/v1/usage/me") &&
			c.FullPath() != "/authorize" && !strings.HasPrefix(c.FullPath(), "/authorize/") {
			fail(c, 404, "此端口仅提供个人月度余量和员工自助授权")
			return
		}
		c.Header("Referrer-Policy", "no-referrer")
		c.Next()
	})
	r.GET("/health", func(c *gin.Context) {
		db, err := a.db.DB()
		if err != nil || db.PingContext(c.Request.Context()) != nil {
			fail(c, 503, "数据库暂不可用")
			return
		}
		c.JSON(200, gin.H{"service": "yw-gateway", "status": "ok"})
	})
	r.GET("/v1/models", a.relay)
	r.GET("/v1/usage/me", a.selfUsage)
	r.GET("/v1/usage/personal", a.selfUsage)
	for _, path := range []string{"/v1/chat/completions", "/v1/responses", "/v1/embeddings", "/v1/messages"} {
		r.POST(path, a.relay)
	}
	api := r.Group("/admin/api", a.localOnly)
	api.GET("/session", a.session)
	api.POST("/login", a.auth)
	api.POST("/setup", a.auth)
	api.POST("/logout", a.logout)
	api.Use(a.requireAdmin, a.auditTrail)
	api.GET("/teams", a.teams)
	api.POST("/teams", a.saveTeam)
	api.PUT("/teams/:id", a.saveTeam)
	api.DELETE("/teams/:id", a.deleteTeam)
	api.POST("/leaders", a.saveLeader)
	api.PUT("/leaders/:id", a.saveLeader)
	api.POST("/leaders/:id/reset-password", a.resetLeader)
	api.GET("/audit", a.auditLog)
	api.GET("/attention", a.attention)
	api.POST("/oauth/chatgpt/start", a.beginLogin)
	api.POST("/oauth/chatgpt/resume", a.resumeLogin)
	api.GET("/oauth/chatgpt/pending", a.pendingSignIn)
	api.POST("/oauth/chatgpt/:id/callback", a.submitCallback)
	api.GET("/oauth/chatgpt/:id", a.loginStatus)
	api.DELETE("/oauth/chatgpt/:id", a.cancelLogin)
	api.POST("/password", a.auth)
	api.GET("/settings", a.settings)
	api.GET("/usage-package", a.usagePackage)
	api.GET("/operations", a.operations)
	api.GET("/employee-traffic", a.employeeTraffic)
	api.GET("/employees", a.employees)
	api.POST("/employees", a.saveEmployee)
	api.PUT("/employees/:id", a.saveEmployee)
	api.PUT("/employees/:id/quotas", a.saveEmployeeQuotas)
	api.POST("/employees/:id/keys", a.addKey)
	api.PUT("/keys/:id", a.editKey)
	api.POST("/keys/:id/rotate", a.rotateKey)
	api.DELETE("/keys/:id", a.editKey)
	api.GET("/channels", a.channels)
	api.GET("/channels/:id/models", a.channelModels)
	api.POST("/channels/:id/models/import", a.importModels)
	api.PUT("/channels/:id/enabled", a.toggleChannel)
	api.POST("/channels", a.saveChannel)
	api.PUT("/channels/:id", a.saveChannel)
	api.DELETE("/channels/:id", a.deleteChannel)
	api.GET("/models", a.models)
	api.POST("/models", a.saveModel)
	api.PUT("/models/:id", a.saveModel)
	api.DELETE("/models/:id", a.deleteModel)
	api.GET("/dashboard", a.dashboard)
	api.GET("/report-options", a.reportOptions)
	api.GET("/windows", a.windows)
	api.POST("/windows", a.addMonitor)
	api.DELETE("/windows/:id", a.removeMonitor)
	api.POST("/windows/:id/refresh", a.refreshWindow)
	api.POST("/windows/:id/invites", a.refreshInvites)
	api.GET("/logs", a.logs)
	api.GET("/transcripts/settings", a.transcriptSettings)
	api.PUT("/transcripts/settings", a.configureTranscripts)
	api.GET("/logs/:id/transcript", a.viewTranscript)
	api.POST("/logs/:id/review", a.reviewLog)
	api.GET("/logs/export", a.exportLogs)
	root, _ := fs.Sub(dist, "frontend/dist")
	a.registerGuide(r, root)
	a.registerTeamPortal(r, root)
	a.portalPages(r, root, "/usage")
	a.registerEmployeeAuthorization(a.portalPages(r, root, "/authorize"))
	static := http.FileServer(http.FS(root))
	r.NoRoute(a.localOnly, func(c *gin.Context) {
		if c.Request.Method != "GET" || strings.HasPrefix(c.Request.URL.Path, "/admin/api/") || strings.HasPrefix(c.Request.URL.Path, "/v1/") {
			fail(c, 404, "找不到接口")
			return
		}
		static.ServeHTTP(c.Writer, c.Request)
	})
	return r
}
