package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func (a *App) observeLimits(r Route, h http.Header) {
	if r.ChannelID == 0 || r.ConfigTag == "" {
		return
	}
	now := time.Now().UTC()
	five, seven := headerWindows(h, now)
	if five == nil && seven == nil {
		return
	}
	data, err := json.Marshal(Limits{UpdatedAt: &now, Five: five, Seven: seven})
	if err != nil {
		return
	}
	// Ignore responses for a previous key after a channel was edited. Failure
	// to persist telemetry should not cause retries of a billable generation.
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	a.db.WithContext(ctx).Model(&Channel{}).Where("id = ? AND secret = ?", r.ChannelID, r.ConfigTag).Update("window_data", string(data))
}
func (a *App) windows(c *gin.Context) {
	var monitors []WindowMonitor
	var channels []Channel
	if !checked(c, a.db.Omit("Secret").Order("id").Find(&monitors).Error) || !checked(c, a.db.Select("id", "name", "window_data").Find(&channels).Error) {
		return
	}
	views := []WindowView{WindowMonitor{}.view()}
	for _, m := range monitors {
		if m.AccountID == 0 {
			views[0] = m.view()
		} else {
			views = append(views, m.view())
		}
	}
	for _, ch := range channels {
		views = append(views, ch.windowView())
	}
	c.JSON(200, views)
}
func (a *App) addMonitor(c *gin.Context) {
	var form struct {
		Name      string
		AccountID uint64 `json:"account_id"`
		BaseURL   string `json:"base_url"`
		Key       string `json:"admin_key"`
	}
	if !bind(c, &form) {
		return
	}
	m := WindowMonitor{Name: strings.TrimSpace(form.Name), AccountID: form.AccountID, BaseURL: strings.TrimRight(strings.TrimSpace(form.BaseURL), "/")}
	form.Key = strings.TrimSpace(form.Key)
	if !label(m.Name) || m.AccountID < 1 || m.AccountID > 9007199254740991 {
		fail(c, 400, "请填写监测名称和有效的 Sub2API 账号 ID")
		return
	}
	if !validSubBase(m.BaseURL, a.cfg.Port) {
		fail(c, 400, "请填写 Sub2API 站点地址，仅限本机 HTTP 或 HTTPS")
		return
	}
	// Sub2API's unrestricted quota route can notify its automatic reset job.
	// Scoped admin keys use the read-only handler and never trigger that job.
	if !strings.HasPrefix(form.Key, "adm_sc_") || len(form.Key) <= 7 || len(form.Key) > 4096 || strings.IndexFunc(form.Key, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) != -1 {
		fail(c, 400, "请使用 adm_sc_ 开头的 Sub2API 自定义只读管理密钥")
		return
	}
	m.Secret = a.seal(form.Key)
	err := a.db.Create(&m).Error
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		fail(c, 409, "该站点的这个账号已绑定")
		return
	}
	if checked(c, err) {
		auditTarget(c, m.ID)
		c.JSON(200, m.view())
	}
}
func windowID(s, prefix string) uint64 {
	if !strings.HasPrefix(s, prefix) {
		return 0
	}
	tail := strings.TrimPrefix(s, prefix)
	id, e := strconv.ParseUint(tail, 10, 64)
	if e != nil || strconv.FormatUint(id, 10) != tail {
		return 0
	}
	return id
}
func (a *App) removeMonitor(c *gin.Context) {
	id := windowID(c.Param("id"), "sub-")
	if id == 0 {
		fail(c, 400, "只能移除已绑定的 Sub2API 监测")
		return
	}
	result := a.db.Where("account_id > 0").Delete(&WindowMonitor{}, id)
	if !checked(c, result.Error) {
		return
	}
	if result.RowsAffected == 0 {
		fail(c, 404, "该绑定不存在")
		return
	}
	ok(c)
}

func (a *App) refreshWindow(c *gin.Context)  { a.updateWindow(c, false) }
func (a *App) refreshInvites(c *gin.Context) { a.updateWindow(c, true) }
func (a *App) updateWindow(c *gin.Context, invites bool) {
	id := c.Param("id")
	sub := windowID(id, "sub-")
	if !invites {
		if channel := windowID(id, "ch-"); channel != 0 {
			var ch Channel
			if checked(c, a.db.Select("id", "name", "window_data", "auth_type", "chat_profile").First(&ch, channel).Error) {
				if ch.AuthType == "chatgpt" {
					a.profileLimits(c, ch)
					return
				}
				c.JSON(200, ch.windowView())
			}
			return
		}
	}
	if sub == 0 && (invites || id != "local") {
		fail(c, 404, "此监测项不可用")
		return
	}
	if _, busy := a.windowJobs.LoadOrStore(id, true); busy {
		fail(c, 429, "当前账号正在查询，请稍后刷新")
		return
	}
	defer a.windowJobs.Delete(id)
	var m WindowMonitor
	if sub > 0 {
		if !checked(c, a.db.Where("account_id > 0").First(&m, sub).Error) {
			return
		}
	} else {
		if !checked(c, a.db.Where("account_id = 0 AND base_url = ''").FirstOrCreate(&m).Error) {
			return
		}
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 29*time.Second)
	defer cancel()
	snapshot := m.view().Limits
	if invites {
		if err := a.queryInvites(ctx, m, &snapshot); err != nil {
			fail(c, 502, err.Error())
			return
		}
	} else {
		var current Limits
		var err error
		if sub == 0 {
			current, err = queryCodex(ctx)
		} else {
			current, err = a.querySub(ctx, m)
		}
		if ctx.Err() != nil {
			err = errors.New("查询超时或已取消，请稍后再试")
		}
		if err != nil {
			m.LastError = err.Error()
		} else {
			current.Invites, current.InvitesAt = snapshot.Invites, snapshot.InvitesAt
			snapshot = current
			m.LastError = ""
		}
	}
	b, err := json.Marshal(snapshot)
	if !checked(c, err) {
		return
	}
	m.Snapshot = string(b)
	if !checked(c, a.db.Model(&m).Select("Snapshot", "LastError").Updates(&m).Error) {
		return
	}
	c.JSON(200, m.view())
}
