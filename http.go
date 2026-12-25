package main

import (
	"embed"
	"io/fs"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

//go:embed frontend/dist
var dist embed.FS

// Classify by the receiving socket. Host is controlled by the client, and
// both LAN listeners may now use the same certificate and TLS configuration.
func (a *App) allowTransport(c *gin.Context) bool {
	r := c.Request
	local, _ := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
	path := c.FullPath()
	authorization := path == "/authorize" || strings.HasPrefix(path, "/authorize/")
	if r.TLS != nil {
		dedicated := !a.cfg.LANTLS || (a.cfg.usesUsageListener() && (local == nil || local.Port == a.cfg.UsagePort))
		if dedicated && ((local != nil && r.Host != local.String()) ||
			!(r.Method == http.MethodGet && path == "/v1/usage/me") && !authorization) {
			fail(c, 404, "此端口仅提供个人月度余量和员工自助授权")
			return false
		}
		if authorization && local != nil && local.String() != r.Host {
			fail(c, 403, "请直连授权入口")
			return false
		}
		return true
	}
	if !a.cfg.LANTLS || (local != nil && local.IP.IsLoopback()) {
		return true
	}
	if !a.cfg.LANHTTPCompat {
		fail(c, 403, "请使用 HTTPS 地址访问网关")
		return false
	}
	// Serve ordinary pages and API calls on the caller's chosen protocol.
	// The employee OAuth flow has always required TLS outside loopback.
	if authorization {
		fail(c, 403, "内网员工自助授权需使用 HTTPS")
		return false
	}
	if strings.HasPrefix(path, "/v1/") {
		now := time.Now()
		a.lanHTTPLastSeen.Store(&now)
	}
	return true
}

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
		c.Header("Referrer-Policy", "no-referrer")
		if !a.allowTransport(c) {
			return
		}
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
	r.POST("/v1/mcp", a.imageMCP)
	r.GET("/v1/generated/:ticket", a.generated.serve)
	for _, path := range []string{"/v1/chat/completions", "/v1/responses", "/v1/responses/compact", "/v1/alpha/search",
		"/v1/images/generations", "/v1/images/edits", "/v1/embeddings", "/v1/messages"} {
		r.POST(path, a.relay)
	}
	api := r.Group("/admin/api", a.portalOrigin)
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
	api.GET("/active-requests", a.activeRequestsView)
	api.POST("/oauth/chatgpt/start", a.beginLogin)
	api.POST("/oauth/chatgpt/resume", a.resumeLogin)
	api.GET("/oauth/chatgpt/pending", a.pendingSignIn)
	api.POST("/oauth/chatgpt/:id/callback", a.submitCallback)
	api.GET("/oauth/chatgpt/:id", a.loginStatus)
	api.DELETE("/oauth/chatgpt/:id", a.cancelLogin)
	api.POST("/password", a.auth)
	api.GET("/settings", a.settings)
	api.PUT("/settings/session", a.configureSession)
	api.GET("/settings/codex-cli", cliCache.status)
	api.POST("/settings/codex-cli/refresh", cliCache.status)
	api.PUT("/settings/responses", a.configureResponses)
	api.PUT("/settings/chatgpt-output", a.configureChatGPTOutput)
	api.PUT("/settings/traffic", a.configureTraffic)
	api.GET("/settings/channel-quota", a.channelQuotaSettings)
	api.PUT("/settings/channel-quota", a.configureChannelQuota)
	api.GET("/usage-package", a.usagePackage)
	api.GET("/operations", a.operations)
	api.GET("/network", a.networkStatus)
	api.POST("/network/probe", a.probeNetwork)
	api.GET("/employee-traffic", a.employeeTraffic)
	api.GET("/employees", a.employees)
	api.POST("/employees", a.saveEmployee)
	api.POST("/employees/import", a.importEmployees)
	api.POST("/employees/batch", a.batchEmployees)
	api.PUT("/employees/:id", a.saveEmployee)
	api.PUT("/employees/:id/quotas", a.saveEmployeeQuotas)
	api.POST("/employees/:id/keys", a.addKey)
	api.PUT("/keys/:id", a.editKey)
	api.POST("/keys/:id/rotate", a.rotateKey)
	api.DELETE("/keys/:id", a.editKey)
	api.GET("/channels", a.channels)
	api.GET("/channels/:id/models", a.channelModels)
	api.POST("/channels/:id/models/import", a.importModels)
	api.POST("/channels/:id/use-reset", a.useChannelReset)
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
	a.portalPages(r, root, "")
	a.registerGuide(r, root)
	a.registerTeamPortal(r, root)
	a.portalPages(r, root, "/usage")
	a.registerEmployeeAuthorization(a.portalPages(r, root, "/authorize"))
	r.NoRoute(func(c *gin.Context) { fail(c, 404, "找不到接口") })
	return r
}
