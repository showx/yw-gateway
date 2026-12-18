package main

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (k EmployeeKey) expired(now time.Time) bool {
	return k.ExpiresAt != nil && !k.ExpiresAt.After(now)
}

func (a *App) validExpiry(c *gin.Context, expiry *time.Time) bool {
	if expiry == nil {
		return true
	}
	*expiry = expiry.In(a.loc).Truncate(time.Millisecond)
	if expiry.Year() > 9999 || !expiry.After(a.db.NowFunc()) {
		fail(c, 400, "有效期必须晚于当前时间")
		return false
	}
	return true
}

// A missing field preserves the current deadline. Explicit null clears it.
func (a *App) expiryField(c *gin.Context, raw json.RawMessage) (*time.Time, bool) {
	var expiry *time.Time
	if raw != nil && json.Unmarshal(raw, &expiry) != nil {
		fail(c, 400, "请填写包含时区的有效期")
		return nil, false
	}
	return expiry, a.validExpiry(c, expiry)
}

func issueKey(tx *gorm.DB, id uint64, name string, expiry *time.Time) (string, uint64, error) {
	plain := "sk-yw-" + token()
	k := EmployeeKey{EmployeeID: id, Name: name, Prefix: plain[:14], Digest: digest(plain), Enabled: true, ExpiresAt: expiry}
	if err := tx.Create(&k).Error; err != nil {
		return "", 0, err
	}
	return plain, k.ID, nil
}

func createKey(tx *gorm.DB, id uint64, name string) (string, error) {
	key, _, err := issueKey(tx, id, name, nil)
	return key, err
}

func (a *App) addKey(c *gin.Context) {
	var v struct {
		Name      string
		ExpiresAt *time.Time `json:"expires_at"`
	}
	id := idParam(c)
	if id == 0 || !bind(c, &v) || !a.validExpiry(c, v.ExpiresAt) {
		return
	}
	v.Name = strings.TrimSpace(v.Name)
	if !label(v.Name) {
		fail(c, 400, "请填写 Key 名称，最多 96 字符")
		return
	}
	var e Employee
	if !checked(c, a.db.First(&e, id).Error) {
		return
	}
	key, kid, err := issueKey(a.db, id, v.Name, v.ExpiresAt)
	if checked(c, err) {
		auditTarget(c, kid)
		c.JSON(200, gin.H{"key": key})
	}
}

func (a *App) editKey(c *gin.Context) {
	id := idParam(c)
	if id == 0 {
		return
	}
	if c.Request.Method == "DELETE" {
		r := a.db.Delete(&EmployeeKey{}, id)
		if !checked(c, r.Error) {
			return
		}
		if r.RowsAffected == 0 {
			fail(c, 404, "记录不存在")
			return
		}
		ok(c)
		return
	}
	var v struct {
		Enabled   *bool
		ExpiresAt json.RawMessage `json:"expires_at"`
	}
	if !bind(c, &v) {
		return
	}
	if v.Enabled == nil && v.ExpiresAt == nil {
		fail(c, 400, "请指定启用状态或有效期")
		return
	}
	expiry, valid := a.expiryField(c, v.ExpiresAt)
	if !valid {
		return
	}
	err := a.db.Transaction(func(tx *gorm.DB) error {
		var k EmployeeKey
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&k, id).Error; err != nil {
			return err
		}
		if k.ReplacedBy != nil && (v.ExpiresAt != nil || (v.Enabled != nil && *v.Enabled)) {
			return conflict
		}
		updates := map[string]any{}
		if v.Enabled != nil {
			updates["enabled"] = *v.Enabled
		}
		if v.ExpiresAt != nil {
			updates["expires_at"] = expiry
		}
		return tx.Model(&k).Updates(updates).Error
	})
	if checked(c, err) {
		change := "expiry"
		if v.Enabled != nil {
			change = "disable"
			if *v.Enabled {
				change = "enable"
			}
			if v.ExpiresAt != nil {
				change += "_expiry"
			}
		}
		c.Set("audit.change", change)
		ok(c)
	}
}

func (a *App) rotateKey(c *gin.Context) {
	var v struct {
		Grace     *int            `json:"grace_hours"`
		ExpiresAt json.RawMessage `json:"expires_at"`
	}
	id := idParam(c)
	if id == 0 || !bind(c, &v) {
		return
	}
	if v.Grace == nil || (*v.Grace != 0 && *v.Grace != 24 && *v.Grace != 72) {
		fail(c, 400, "交接时间请选择立即停用、24 小时或 72 小时")
		return
	}
	expiry, valid := a.expiryField(c, v.ExpiresAt)
	if !valid {
		return
	}
	var key string
	var next uint64
	var source EmployeeKey
	if !checked(c, a.db.Select("employee_id").First(&source, id).Error) {
		return
	}
	err := a.db.Transaction(func(tx *gorm.DB) error {
		// Serialize with authorization and concurrent rotations in employee/key order.
		lock := clause.Locking{Strength: "UPDATE"}
		var e Employee
		var k EmployeeKey
		if err := tx.Clauses(lock).First(&e, source.EmployeeID).Error; err != nil {
			return err
		}
		if err := tx.Clauses(lock).Where("employee_id = ?", e.ID).First(&k, id).Error; err != nil {
			return err
		}
		now := tx.NowFunc().In(a.loc).Truncate(time.Millisecond)
		if !e.Enabled || !k.Enabled || k.ReplacedBy != nil || k.expired(now) {
			return conflict
		}
		if v.ExpiresAt == nil {
			expiry = k.ExpiresAt
		}
		if expiry != nil && !expiry.After(now) {
			return conflict
		}
		var err error
		key, next, err = issueKey(tx, k.EmployeeID, k.Name, expiry)
		if err != nil {
			return err
		}
		end := now.Add(time.Duration(*v.Grace) * time.Hour)
		if k.ExpiresAt != nil && k.ExpiresAt.Before(end) {
			end = *k.ExpiresAt
		}
		return tx.Model(&k).Updates(map[string]any{"enabled": *v.Grace > 0, "expires_at": end, "replaced_by": next}).Error
	})
	if checked(c, err) {
		c.Set("audit.change", map[int]string{0: "immediate", 24: "handover24", 72: "handover72"}[*v.Grace])
		auditTarget(c, next)
		c.JSON(200, gin.H{"key": key, "id": next})
	}
}
