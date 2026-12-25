package main

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type importedEmployee struct {
	ID   uint64 `json:"id"`
	Name string `json:"name"`
	Key  string `json:"key"`
}

func (a *App) importEmployees(c *gin.Context) {
	var body struct {
		TeamID       uint64     `json:"team_id"`
		Version      uint64     `json:"version"`
		Names        []string   `json:"names"`
		KeyExpiresAt *time.Time `json:"key_expires_at"`
		budgets
	}
	if !bind(c, &body) {
		return
	}
	if body.TeamID == 0 || body.Version == 0 {
		fail(c, 400, "请选择分组并提供当前分组版本")
		return
	}
	if len(body.Names) == 0 || len(body.Names) > 200 {
		fail(c, 400, "每次可导入 1 至 200 名员工")
		return
	}
	for i, name := range body.Names {
		body.Names[i] = strings.TrimSpace(name)
		if !label(body.Names[i]) {
			fail(c, 400, fmt.Sprintf("请检查第 %d 个姓名，限 1 至 96 个字符", i+1))
			return
		}
	}
	// [] means group inheritance without personal grants. NULL is legacy access.
	base := Employee{TeamID: body.TeamID, Enabled: true, ChannelIDs: []uint64{}}
	if !body.budgets.apply(c, &base) || !a.validExpiry(c, body.KeyExpiresAt) {
		return
	}
	created := []importedEmployee{}
	skipped := []string{}
	var ids []importAuditIDs
	err := a.employeeTransaction(c, func(tx *gorm.DB) error {
		var team Team
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").
			Where("id = ? AND version = ?", body.TeamID, body.Version).First(&team).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errMissingTeams
		}
		if err != nil {
			return err
		}
		// Check every group, including disabled and unassigned employees.
		// An existing name never authorizes moving a person or issuing another key.
		var existing []string
		if err := tx.Model(&Employee{}).Pluck("name", &existing).Error; err != nil {
			return err
		}
		seen := make(map[string]bool, len(existing)+len(body.Names))
		for _, name := range existing {
			seen[strings.ToLower(strings.TrimSpace(name))] = true
		}
		joined := teamJoinTime(tx)
		base.TeamJoinedAt = &joined
		for _, name := range body.Names {
			normalized := strings.ToLower(name)
			if seen[normalized] {
				skipped = append(skipped, name)
				continue
			}
			seen[normalized] = true
			e := base
			e.Name = name
			key, kid, err := createEmployeeWithKey(tx, &e, body.KeyExpiresAt)
			if err != nil {
				return err
			}
			created = append(created, importedEmployee{ID: e.ID, Name: name, Key: key})
			ids = append(ids, importAuditIDs{employee: e.ID, key: kid})
		}
		if len(created) > 0 {
			return touchEmployeeTeams(tx, 0, body.TeamID)
		}
		return nil
	})
	if !teamChecked(c, err) {
		return
	}
	auditTarget(c, body.TeamID)
	c.Set("audit.imported", ids)
	c.JSON(200, gin.H{"created": created, "skipped": skipped})
}
