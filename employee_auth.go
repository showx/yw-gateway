package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Employees never share attempts, credentials or channel access with admins.
type employeeOAuthManager struct {
	oauthManager
	nextStart       map[uint64]time.Time
	nextDeviceStart map[string]time.Time
}

type employeeIdentity struct {
	employee Employee
	keyID    uint64
}

func (p employeeIdentity) owner() string {
	return fmt.Sprintf("employee:%d:key:%d", p.employee.ID, p.keyID)
}

func (a *App) registerEmployeeAuthorization(portal *gin.RouterGroup) {
	// Keep the existing keyless API and audit identifiers. Both employee
	// flows exclusively start browser OAuth, regardless of the route name.
	device := portal.Group("/api/device")
	device.POST("/start", a.startDeviceLogin)
	device.POST("/callback", a.submitEmployeeCallback)
	device.POST("/status", a.deviceLoginStatus)
	device.POST("/cancel", a.cancelDeviceLogin)
	device.POST("/confirm", a.auditTrail, a.confirmDeviceLogin)

	api := portal.Group("/api", a.requireEmployeeKey)
	api.GET("/account", a.employeeAccount)
	api.POST("/start", a.startEmployeeLogin)
	api.POST("/callback", a.submitEmployeeCallback)
	api.GET("/status/:id", a.employeeLoginStatus)
	api.POST("/cancel", a.cancelEmployeeLogin)
	api.POST("/confirm", a.auditTrail, a.confirmEmployeeLogin)
	api.POST("/unbind", a.auditTrail, a.unbindEmployeeLogin)
}

func (a *App) requireEmployeeKey(c *gin.Context) {
	c.Header("Vary", "Authorization")
	r := c.Request
	if len(r.Header.Values("X-Api-Key")) != 0 || r.Method == "GET" && r.ContentLength != 0 {
		fail(c, 400, "请仅使用员工 Key 验证身份")
		return
	}
	key := relayKey(r)
	if key == "" {
		fail(c, 401, "请提供有效的员工 Key")
		return
	}
	e, k, err := employeeForKey(a.db.WithContext(r.Context()), key)
	if err != nil || k.ReplacedBy != nil {
		status, message := employeeKeyFailure(err)
		fail(c, status, message)
		return
	}
	c.Set("employee.identity", employeeIdentity{*e, k.ID})
	c.Next()
}

// No employee API accepts an employee/channel selector or provider credential.
func employeeRequest(c *gin.Context, out any) bool {
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	if decoder.Decode(out) != nil || decoder.Decode(new(any)) != io.EOF {
		fail(c, 400, "授权请求格式无效")
		return false
	}
	return true
}

type employeeChannelView struct {
	Employee    string   `json:"employee"`
	Revision    string   `json:"revision"`
	Bound       bool     `json:"bound"`
	Assigned    bool     `json:"assigned"`
	Enabled     bool     `json:"enabled"`
	Email       string   `json:"email,omitempty"`
	Plan        string   `json:"plan,omitempty"`
	NeedsReauth bool     `json:"needs_reauth,omitempty"`
	Models      []string `json:"models"`
}

func maskedAccount(email string) string {
	user, domain, ok := strings.Cut(email, "@")
	if !ok || user == "" || domain == "" {
		return ""
	}
	return string([]rune(user)[0]) + "***@" + domain
}

func employeeRevision(e Employee, ch Channel) string {
	return digest(fmt.Sprintf("%d:%t:%s", e.ID, slices.Contains(e.ChannelIDs, ch.ID), loginSnapshot(ch)))
}

func personalChannel(db *gorm.DB, id uint64) (Channel, error) {
	var ch Channel
	err := db.Where("owner_employee_id = ?", id).Limit(1).Find(&ch).Error
	if err == nil && ch.ID != 0 && ch.AuthType != "chatgpt" {
		return Channel{}, conflict
	}
	return ch, err
}

func describeEmployeeChannel(tx *gorm.DB, e Employee, ch Channel) (employeeChannelView, error) {
	view := employeeChannelView{Employee: e.Name, Revision: employeeRevision(e, ch), Models: []string{}}
	if ch.ID == 0 {
		return view, nil
	}
	view.Bound = ch.ChatProfile != ""
	view.Assigned = slices.Contains(e.ChannelIDs, ch.ID)
	view.Enabled = ch.Enabled
	if view.Bound {
		view.Email = maskedAccount(ch.Email)
		view.Plan = ch.Plan
		view.NeedsReauth = ch.windowView().NeedsReauth
	}
	if !view.Bound || !view.Assigned || !view.Enabled {
		return view, nil
	}
	err := tx.Model(&Model{}).Where("channel_id=? AND enabled", ch.ID).Order("name").Pluck("name", &view.Models).Error
	return view, err
}

func (a *App) employeeAccount(c *gin.Context) {
	p := c.MustGet("employee.identity").(employeeIdentity)
	db := a.db.WithContext(c.Request.Context())
	ch, err := personalChannel(db, p.employee.ID)
	if !checked(c, err) {
		return
	}
	v, err := describeEmployeeChannel(db, p.employee, ch)
	if checked(c, err) {
		c.JSON(200, v)
	}
}

// Caller holds employeeOAuth's lock. Only the Key-protected flow can
// target an existing employee channel.
func (a *App) newEmployeeLoginJob(owner, revision string, channelID, employeeID uint64) (*pendingLogin, error) {
	j, err := a.newLoginJob(&a.employeeOAuth.oauthManager, "browser", owner, revision, loginTarget{ChannelID: channelID})
	if err == nil {
		j.selfService = true
		j.employeeID = employeeID
	}
	return j, err
}

func (a *App) launchEmployeeLogin(c *gin.Context, j *pendingLogin, err error) {
	if errors.Is(err, errCallbackBusy) {
		fail(c, 409, "网关的浏览器授权端口正在使用，请稍后重试")
		return
	}
	if err != nil {
		fail(c, 500, "暂时无法创建授权，请联系管理员")
		return
	}
	a.employeeOAuth.launch(c, j)
}

func (a *App) startEmployeeLogin(c *gin.Context) {
	var body struct {
		Revision string `json:"revision"`
	}
	if !employeeRequest(c, &body) {
		return
	}
	p := c.MustGet("employee.identity").(employeeIdentity)
	ch, err := personalChannel(a.db.WithContext(c.Request.Context()), p.employee.ID)
	if !checked(c, err) {
		return
	}
	if body.Revision != employeeRevision(p.employee, ch) {
		fail(c, 409, "绑定状态已变，请刷新")
		return
	}
	m := &a.employeeOAuth
	m.Lock()
	now := time.Now()
	for employee, until := range m.nextStart {
		if !until.After(now) {
			delete(m.nextStart, employee)
		}
	}
	if m.nextStart[p.employee.ID].After(now) {
		m.Unlock()
		fail(c, 429, "请稍后再发起授权")
		return
	}
	// A reload can lose an attempt ID. Only the same key can replace
	// its own pending attempt; never return an earlier link to a new tab.
	var prior string
	for id, j := range m.jobs {
		if j.employeeID != p.employee.ID {
			continue
		}
		if j.owner != p.owner() {
			m.Unlock()
			fail(c, 409, "已有授权进行中，请先取消或等待过期")
			return
		}
		prior = id
	}
	if len(m.jobs) >= 6 && prior == "" {
		m.Unlock()
		fail(c, 429, "授权人数较多，请稍后再试")
		return
	}
	if m.nextStart == nil {
		m.nextStart = make(map[uint64]time.Time)
	}
	if prior != "" {
		// Stop the previous CLI before attempting to reuse its callback port.
		m.nextStart[p.employee.ID] = now.Add(10 * time.Second)
		m.Unlock()
		m.drop(prior, p.owner())
		m.Lock()
	}
	j, err := a.newEmployeeLoginJob(p.owner(), body.Revision, ch.ID, p.employee.ID)
	if err == nil {
		m.nextStart[p.employee.ID] = now.Add(10 * time.Second)
	}
	m.Unlock()
	a.launchEmployeeLogin(c, j, err)
}

func (a *App) employeeLoginStatus(c *gin.Context) {
	p := c.MustGet("employee.identity").(employeeIdentity)
	c.JSON(200, a.employeeOAuth.status(c.Param("id"), p.owner()))
}

func (m *employeeOAuthManager) status(id, owner string) loginState {
	m.Lock()
	defer m.Unlock()
	view := loginState{ID: id, Status: "expired"}
	if j := m.jobs[id]; j != nil && j.owner == owner && time.Now().Before(j.state.ExpiresAt) {
		view = j.view(false)
		view.Quota = nil
	}
	return view
}

type employeeAttempt struct {
	ID string `json:"id"`
}

func (a *App) cancelEmployeeLogin(c *gin.Context) {
	var body employeeAttempt
	if !employeeRequest(c, &body) {
		return
	}
	p := c.MustGet("employee.identity").(employeeIdentity)
	a.employeeOAuth.drop(body.ID, p.owner())
	ok(c)
}

func (a *App) confirmEmployeeLogin(c *gin.Context) {
	var body employeeAttempt
	if !employeeRequest(c, &body) {
		return
	}
	p := c.MustGet("employee.identity").(employeeIdentity)
	m := &a.employeeOAuth
	m.Lock()
	defer m.Unlock()
	j := m.jobs[body.ID]
	if j == nil || j.owner != p.owner() || j.state.Status != "authorized" || !time.Now().Before(j.state.ExpiresAt) {
		fail(c, 409, "授权未完成或已失效")
		return
	}
	if a.writeEmployeeBinding(c, p, j.original, j) {
		m.consume(j)
	}
}

func (a *App) unbindEmployeeLogin(c *gin.Context) {
	var body struct {
		Revision string `json:"revision"`
	}
	if !employeeRequest(c, &body) {
		return
	}
	p := c.MustGet("employee.identity").(employeeIdentity)
	a.writeEmployeeBinding(c, p, body.Revision, nil)
}

var errEmployeeKeyInactive = errors.New("员工 Key 已失效")

// A confirmed login can only change this employee's private profile. Neither
// login nor replacement can enable an existing channel or change its routes.
func (a *App) writeEmployeeBinding(c *gin.Context, p employeeIdentity, revision string, j *pendingLogin) bool {
	var oldProfile string
	var ch Channel
	var view employeeChannelView
	err := a.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		lock := clause.Locking{Strength: "UPDATE"}
		var e Employee
		var k EmployeeKey
		if err := tx.Clauses(lock).First(&e, p.employee.ID).Error; err != nil {
			return err
		}
		if err := tx.Clauses(lock).Where("employee_id=?", e.ID).First(&k, p.keyID).Error; err != nil {
			return err
		}
		if !e.Enabled || !k.Enabled || k.ReplacedBy != nil || k.expired(tx.NowFunc()) || k.Digest != digest(relayKey(c.Request)) {
			return errEmployeeKeyInactive
		}
		var err error
		ch, err = personalChannel(tx.Clauses(lock), e.ID)
		if err != nil {
			return err
		}
		if employeeRevision(e, ch) != revision {
			return conflict
		}
		oldProfile = ch.ChatProfile
		if j == nil {
			if oldProfile == "" {
				return conflict
			}
			ch.ChatProfile, ch.Email, ch.Plan, ch.WindowData, ch.Enabled = "", "", "", "", false
		} else {
			if !time.Now().Before(j.state.ExpiresAt) || j.target.ChannelID != ch.ID {
				return conflict
			}
			j.applyProfile(&ch)
		}
		if ch.ID == 0 {
			ch.OwnerEmployeeID = &e.ID
			ch.AuthType, ch.Protocol, ch.Enabled = "chatgpt", "openai", true
			ch.Name = fmt.Sprintf("个人 ChatGPT · #%d · %.55s", e.ID, e.Name)
			if err = tx.Create(&ch).Error; err != nil {
				return err
			}
			if e.ChannelIDs != nil {
				e.ChannelIDs = append(e.ChannelIDs, ch.ID)
				if err = tx.Model(&e).Select("ChannelIDs").Updates(&e).Error; err != nil {
					return err
				}
			}
		} else if err = tx.Model(&ch).Select("ChatProfile", "Email", "Plan", "WindowData", "Enabled").Updates(&ch).Error; err != nil {
			return err
		}
		view, err = describeEmployeeChannel(tx, e, ch)
		return err
	})
	if errors.Is(err, errEmployeeKeyInactive) || errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, 401, "员工 Key 已失效")
		return false
	}
	if !checked(c, err) {
		return false
	}
	if oldProfile != "" && oldProfile != ch.ChatProfile {
		discardProfile(oldProfile)
	}
	auditTarget(c, p.employee.ID)
	auditRelated(c, ch.ID)
	c.JSON(200, view)
	return true
}
