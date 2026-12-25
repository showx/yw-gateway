package main

import (
	"errors"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const defaultSessionHours = 7 * 24

type sessionSetting struct {
	ID           uint64 `gorm:"primaryKey;autoIncrement:false" json:"-"`
	SessionHours int    `gorm:"not null" json:"session_hours"`
}

func (s sessionSetting) valid() bool {
	return s.SessionHours >= 1 && s.SessionHours <= 30*24
}

func (a *App) loginHours() int {
	if hours := a.sessionHours.Load(); hours != 0 {
		return int(hours)
	}
	return defaultSessionHours
}

func (a *App) configureSession(c *gin.Context) {
	row := sessionSetting{ID: 1}
	if !bind(c, &row) {
		return
	}
	if !row.valid() {
		fail(c, 400, "登录有效期应为 1 至 720 的整数小时")
		return
	}
	a.relayLimits.saveMu.Lock()
	defer a.relayLimits.saveMu.Unlock()
	if a.saveRelaySetting(c, &row, false) {
		a.sessionHours.Store(int32(row.SessionHours))
		c.JSON(200, row)
	}
}

// ID is the transport-specific digest, never the browser's bearer token.
// The portal is checked on deletion as well as on restore.
type portalSession struct {
	ID        string    `gorm:"size:68;primaryKey"`
	Portal    string    `gorm:"size:16;not null"`
	AdminTag  string    `gorm:"size:64;not null"`
	LeaderID  uint64    `gorm:"not null;index"`
	Version   uint64    `gorm:"not null"`
	ExpiresAt time.Time `gorm:"not null;index"`
}

// run holds the exclusive database instance lock. Rebuild the in-memory
// indexes once before serving, preserving each original absolute deadline.
func (a *App) loadPortalSessions() error {
	var setting sessionSetting
	if err := a.db.Limit(1).Find(&setting, 1).Error; err != nil {
		return err
	}
	if setting.ID != 0 && !setting.valid() {
		return errors.New("登录有效期超出范围")
	}
	var admin Admin
	if err := a.db.Limit(1).Find(&admin, 1).Error; err != nil {
		return err
	}
	var rows []portalSession
	if err := a.db.Where("expires_at > ?", a.db.NowFunc()).Find(&rows).Error; err != nil {
		return err
	}
	a.sessionHours.Store(int32(setting.SessionHours))
	a.sessions = make(map[string]time.Time)
	a.teamAuth.sessions = make(map[string]teamSessionEntry)
	tag := digest(admin.Password)
	for _, row := range rows {
		switch row.Portal {
		case cookie:
			// A password changed outside this build must also invalidate old logins.
			if admin.ID != 0 && row.AdminTag == tag {
				a.sessions[row.ID] = row.ExpiresAt
			}
		case teamCookieName:
			// loadTeamLeader checks this exact version and its grants on every use.
			a.teamAuth.sessions[row.ID] = teamSessionEntry{row.LeaderID, row.Version, row.ExpiresAt}
		}
	}
	return nil
}

func deletePortalSession(db *gorm.DB, portal, id string) error {
	if id == "" {
		return nil
	}
	return db.Where("id = ? AND portal = ?", id, portal).Delete(&portalSession{}).Error
}

func (s *portalSession) replace(tx *gorm.DB, previous string) error {
	if err := deletePortalSession(tx, s.Portal, previous); err != nil {
		return err
	}
	return tx.Create(s).Error
}

func sessionSaved(c *gin.Context, err error) bool {
	if err != nil {
		fail(c, 503, "登录状态暂时无法保存，请稍后重试")
		return false
	}
	return true
}
