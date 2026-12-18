package main

import (
	"errors"
	"strings"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The list switch only writes the enabled flag. In particular, it must not
// replay an old copy of the credentials, priorities or current quota snapshot.
func (a *App) toggleChannel(c *gin.Context) {
	id := idParam(c)
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if id == 0 || !bind(c, &req) {
		return
	}
	if req.Enabled == nil {
		fail(c, 400, "请选择启用或停用")
		return
	}
	err := a.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		var ch Channel
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id", "enabled").First(&ch, id).Error; err != nil {
			return err
		}
		if ch.Enabled == *req.Enabled {
			return nil
		}
		return tx.Model(&ch).Update("enabled", *req.Enabled).Error
	})
	if checked(c, err) {
		ok(c)
	}
}

type modelChoice struct {
	Name     string `json:"name"`
	Upstream string `json:"upstream_model"`
}

func prepareImport(id uint64, choices []modelChoice) ([]Model, error) {
	if len(choices) == 0 || len(choices) > 100 {
		return nil, errors.New("每次请选择 1 至 100 个模型")
	}
	rows := make([]Model, 0, len(choices))
	names, upstreams := map[string]bool{}, map[string]bool{}
	for _, choice := range choices {
		name, upstream := strings.TrimSpace(choice.Name), strings.TrimSpace(choice.Upstream)
		if !modelName(name) || !modelName(upstream) {
			return nil, errors.New("模型名称与 ID 不能为空、包含空格或超过 150 字节")
		}
		if names[name] || upstreams[upstream] {
			return nil, errors.New("本次选择中存在重复的模型名称或上游 ID")
		}
		names[name], upstreams[upstream] = true, true
		rows = append(rows, Model{Name: name, UpstreamModel: upstream, ChannelID: id, Enabled: true})
	}
	return rows, nil
}

// Bulk import creates new aliases only. The manual editor is still available to
// intentionally configure fallback routes with an existing name.
func (a *App) importModels(c *gin.Context) {
	id := idParam(c)
	var req struct {
		Models []modelChoice `json:"models"`
	}
	if id == 0 || !bind(c, &req) {
		return
	}
	rows, err := prepareImport(id, req.Models)
	if err != nil {
		fail(c, 400, err.Error())
		return
	}
	names := make([]string, 0, len(rows))
	upstreams := make(map[string]bool, len(rows))
	for _, row := range rows {
		names = append(names, row.Name)
		upstreams[row.UpstreamModel] = true
	}
	errWrongType := errors.New("此操作仅适用于已授权的 ChatGPT 渠道")
	errDuplicate := errors.New("模型名称已被占用，或该渠道已有所选模型。请刷新后调整选择")
	err = a.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		var ch Channel
		lock := clause.Locking{Strength: "UPDATE"}
		if e := tx.Clauses(lock).Select("id", "auth_type", "chat_profile").First(&ch, id).Error; e != nil {
			return e
		}
		if ch.AuthType != "chatgpt" || ch.ChatProfile == "" {
			return errWrongType
		}
		var existing []Model
		if e := tx.Clauses(lock).Select("upstream_model").Where("channel_id = ?", id).Find(&existing).Error; e != nil {
			return e
		}
		for _, m := range existing {
			if upstreams[m.UpstreamModel] {
				return errDuplicate
			}
		}
		// Check names across all channels, including disabled ones.
		var aliases []Model
		if e := tx.Clauses(lock).Select("id").Where("name IN ?", names).Limit(1).Find(&aliases).Error; e != nil {
			return e
		}
		if len(aliases) != 0 {
			return errDuplicate
		}
		return tx.Create(&rows).Error
	})
	if errors.Is(err, errWrongType) || errors.Is(err, errDuplicate) {
		fail(c, 409, err.Error())
		return
	}
	if checked(c, err) {
		c.JSON(200, gin.H{"added": len(rows)})
	}
}
