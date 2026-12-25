package main

import (
	"encoding/base64"
	"fmt"
	"time"

	"github.com/gin-gonic/gin"
)

// The random job ID is a single-use capability, sent only in JSON. Bind it
// to the direct peer as well. The peer never identifies an employee.
func deviceOwner(c *gin.Context) string { return "device:" + c.RemoteIP() }

func (a *App) startDeviceLogin(c *gin.Context) {
	var body *struct{}
	if !employeeRequest(c, &body) {
		return
	}
	if body == nil {
		fail(c, 400, "授权请求格式无效")
		return
	}
	m := &a.employeeOAuth
	owner := deviceOwner(c)
	m.Lock()
	now := time.Now()
	for peer, until := range m.nextDeviceStart {
		if !until.After(now) {
			delete(m.nextDeviceStart, peer)
		}
	}
	// Reserve room for authenticated employees and cap CLI processes per peer.
	var devices, local int
	for _, j := range m.jobs {
		if j.employeeID == 0 {
			devices++
		}
		if j.owner == owner {
			local++
		}
	}
	if m.nextDeviceStart[owner].After(now) || local >= 2 || devices >= 4 || len(m.jobs) >= 6 {
		m.Unlock()
		fail(c, 429, "请稍后再发起授权")
		return
	}
	j, err := a.newEmployeeLoginJob(owner, "", 0, 0)
	if err == nil {
		if m.nextDeviceStart == nil {
			m.nextDeviceStart = make(map[string]time.Time)
		}
		m.nextDeviceStart[owner] = now.Add(10 * time.Second)
	}
	m.Unlock()
	a.launchEmployeeLogin(c, j, err)
}

func validEmployeeAttemptID(id string) bool {
	if len(id) != 43 {
		return false
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(id)
	return err == nil && len(raw) == 32
}

func deviceAttemptID(c *gin.Context) string {
	var body employeeAttempt
	if !employeeRequest(c, &body) {
		return ""
	}
	if !validEmployeeAttemptID(body.ID) {
		fail(c, 400, "授权标识无效")
		return ""
	}
	return body.ID
}

func (a *App) deviceLoginStatus(c *gin.Context) {
	if id := deviceAttemptID(c); id != "" {
		c.JSON(200, a.employeeOAuth.status(id, deviceOwner(c)))
	}
}

func (a *App) cancelDeviceLogin(c *gin.Context) {
	if id := deviceAttemptID(c); id != "" {
		a.employeeOAuth.drop(id, deviceOwner(c))
		ok(c)
	}
}

func (a *App) confirmDeviceLogin(c *gin.Context) {
	id := deviceAttemptID(c)
	if id == "" {
		return
	}
	m := &a.employeeOAuth
	m.Lock()
	defer m.Unlock()
	j := m.jobs[id]
	if j == nil || j.owner != deviceOwner(c) || j.employeeID != 0 || j.target.ChannelID != 0 ||
		j.state.Status != "authorized" || !time.Now().Before(j.state.ExpiresAt) {
		fail(c, 409, "授权未完成或已失效")
		return
	}
	// Even a repeat login for the same email is a fresh, disabled channel.
	// Do not put the email in the name, which can appear in usage reports.
	db := a.db.WithContext(c.Request.Context())
	ch := Channel{
		Name:     fmt.Sprintf("自助授权 · %s · %x", db.NowFunc().Format("01-02 15:04"), random(4)),
		AuthType: "chatgpt", Protocol: "openai", Enabled: false,
	}
	j.applyProfile(&ch)
	if !checked(c, db.Create(&ch).Error) {
		return
	}
	m.consume(j)
	auditTarget(c, ch.ID)
	ok(c)
}
