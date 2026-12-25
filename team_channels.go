package main

import (
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Disabled accounts may be assigned ahead of time. Access still requires an
// enabled model and an enabled, connected shared account at request time.
func validateTeamAccess(tx *gorm.DB, g *Team) error {
	if len(g.ChannelIDs) == 0 {
		return nil
	}
	var ids []uint64
	if err := tx.Model(&Channel{}).Clauses(clause.Locking{Strength: "SHARE"}).
		Where("id IN ? AND auth_type='chatgpt' AND owner_employee_id IS NULL", g.ChannelIDs).
		Order("id").Pluck("id", &ids).Error; err != nil {
		return err
	}
	if len(ids) != len(g.ChannelIDs) {
		return errTeamChannels
	}
	if len(g.Models) > 0 {
		var count int64
		if err := tx.Model(&Model{}).Where("channel_id IN ? AND name IN ?", ids, g.Models).
			Distinct("name").Count(&count).Error; err != nil {
			return err
		}
		if count != int64(len(g.Models)) {
			return errTeamModels
		}
	}
	return nil
}

func personalAPIChannels(db *gorm.DB) (map[uint64]bool, error) {
	var ids []uint64
	if err := db.Model(&Channel{}).Where("auth_type='api_key' AND owner_employee_id IS NULL").Pluck("id", &ids).Error; err != nil {
		return nil, err
	}
	api := make(map[uint64]bool, len(ids))
	for _, id := range ids {
		api[id] = true
	}
	return api, nil
}

// A disabled, disconnected or deleted personal ChatGPT selection must not
// silently redirect requests to another account. NULL keeps legacy access.
func canInherit(personal []uint64, api map[uint64]bool) bool {
	if personal == nil {
		return false
	}
	for _, id := range personal {
		if !api[id] {
			return false
		}
	}
	return true
}

// Keep the team grant separate from the employee's own selection. Team model
// filters never narrow API key access, and a channel converted to API key
// must not remain accessible through its old team assignment.
func (p *Principal) teamGrant(db *gorm.DB) (Team, error) {
	var group Team
	if p.TeamID == 0 || p.ChannelIDs == nil {
		return group, nil
	}
	if err := db.Select("channel_ids", "models").Where("id = ?", p.TeamID).Find(&group).Error; err != nil {
		return Team{}, err
	}
	if len(group.ChannelIDs) > 0 && len(p.ChannelIDs) > 0 {
		api, err := personalAPIChannels(db.Where("id IN ?", p.ChannelIDs))
		if err != nil || !canInherit(p.ChannelIDs, api) {
			return Team{}, err
		}
	}
	return group, nil
}

// Model discovery, routing and personal pricing share the same visibility rules.
func (p *Principal) visibleModels(db *gorm.DB) (*gorm.DB, error) {
	q := db.Table("models AS m").Joins("JOIN channels AS ch ON ch.id=m.channel_id").
		Where("m.enabled AND ch.enabled AND (ch.auth_type <> 'chatgpt' OR ch.chat_profile <> '')")
	if p.ChannelIDs == nil {
		q = q.Where("ch.owner_employee_id IS NULL")
		if !p.Local {
			q = q.Where("ch.auth_type <> 'chatgpt'")
		}
		if len(p.Models) > 0 {
			q = q.Where("m.name IN ?", p.Models)
		}
		return q, nil
	}

	g, err := p.teamGrant(db)
	if err != nil {
		return nil, err
	}
	allowed := db.Where("m.channel_id IN ?", p.ChannelIDs).
		Where("(ch.owner_employee_id IS NULL OR (ch.owner_employee_id = ? AND ch.auth_type = 'chatgpt'))", p.EmployeeID)
	if len(g.ChannelIDs) > 0 {
		inherited := db.Where("m.channel_id IN ? AND ch.auth_type='chatgpt' AND ch.owner_employee_id IS NULL", g.ChannelIDs)
		if len(g.Models) > 0 {
			inherited = inherited.Where("m.name IN ?", g.Models)
		}
		allowed = allowed.Or(inherited)
	}
	return q.Where(allowed), nil
}
