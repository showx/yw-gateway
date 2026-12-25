package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Only explicit membership can grant the team's shared ChatGPT accounts.
type Team struct {
	ID          uint64   `json:"id"`
	Name        string   `gorm:"size:48;not null;uniqueIndex" json:"name"`
	Description string   `gorm:"size:200" json:"description"`
	ChannelIDs  []uint64 `gorm:"serializer:json;type:json" json:"channel_ids,omitempty"`
	Models      []string `gorm:"serializer:json;type:json" json:"models,omitempty"`
	Version     uint64   `gorm:"not null;default:1" json:"version"`
}

// Both reporting roles use team accounts. The super administrator has a
// separate table and session, even though all three share a sign-in page.
const (
	teamRoleLeader = "leader"
	teamRoleAdmin  = "admin"
)

type TeamLeader struct {
	ID             uint64     `json:"id"`
	Username       string     `gorm:"size:48;not null;uniqueIndex" json:"username"`
	Name           string     `gorm:"size:48;not null" json:"name"`
	Role           string     `gorm:"size:16;not null;default:leader" json:"role"`
	TeamIDs        []uint64   `gorm:"serializer:json;type:json;not null" json:"team_ids"`
	Enabled        bool       `json:"enabled"`
	CanViewCost    bool       `json:"can_view_cost"`
	CanViewLogs    bool       `json:"can_view_logs"`
	Password       string     `gorm:"size:100;not null" json:"-"`
	MustChange     bool       `json:"must_change"`
	TemporaryUntil *time.Time `json:"temporary_until"`
	LastLoginAt    *time.Time `json:"last_login_at"`
	Version        uint64     `gorm:"not null;default:1" json:"version"`
}

// An empty assignment is never a wildcard for a group leader. Administrators
// see current groups dynamically, without storing a list of group IDs.
func (l *TeamLeader) hasScope() bool {
	switch l.Role {
	case teamRoleLeader:
		return len(l.TeamIDs) > 0
	case teamRoleAdmin:
		return len(l.TeamIDs) == 0
	default:
		return false
	}
}

func (l *TeamLeader) canReadLogs() bool { return l.Role == teamRoleLeader && l.CanViewLogs }
func (l *TeamLeader) canReadCost() bool {
	return l.Role == teamRoleAdmin || l.Role == teamRoleLeader && l.CanViewCost
}

// Apply the same scope to the session's group selector and to report queries.
func (l *TeamLeader) scopeGroups(q *gorm.DB) *gorm.DB {
	if l.Role == teamRoleAdmin {
		return q
	}
	return q.Where("t.id IN ?", l.TeamIDs)
}

type teamMember struct {
	ID         uint64 `json:"id"`
	Name       string `json:"name"`
	Enabled    bool   `json:"enabled"`
	TeamID     uint64 `json:"team_id"`
	CanInherit bool   `json:"can_inherit"`
}

func addTeamNames(db *gorm.DB, members []Employee) error {
	var groups []Team
	if err := db.Select("id", "name", "channel_ids", "models").Find(&groups).Error; err != nil {
		return err
	}
	byID := make(map[uint64]Team, len(groups))
	for _, t := range groups {
		byID[t.ID] = t
	}
	for i := range members {
		team := byID[members[i].TeamID]
		members[i].TeamName = team.Name
		members[i].TeamChannelIDs = team.ChannelIDs
		members[i].TeamModels = team.Models
	}
	return nil
}

func (a *App) teams(c *gin.Context) {
	var groups []Team
	employees := []teamMember{}
	leaders := []TeamLeader{}
	err := a.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		if err := tx.Order("id").Find(&groups).Error; err != nil {
			return err
		}
		var es []Employee
		if err := tx.Select("id", "name", "enabled", "team_id", "channel_ids").Order("id").Find(&es).Error; err != nil {
			return err
		}
		apiIDs, err := personalAPIChannels(tx)
		if err != nil {
			return err
		}
		for _, e := range es {
			employees = append(employees, teamMember{ID: e.ID, Name: e.Name,
				Enabled: e.Enabled, TeamID: e.TeamID, CanInherit: canInherit(e.ChannelIDs, apiIDs)})
		}
		return tx.Omit("Password").Order("id").Find(&leaders).Error
	}, readSnapshot)
	if !checked(c, err) {
		return
	}
	members := make(map[uint64][]uint64)
	for _, e := range employees {
		members[e.TeamID] = append(members[e.TeamID], e.ID)
	}
	type entry struct {
		Team
		MemberIDs []uint64 `json:"member_ids"`
	}
	teams := make([]entry, 0, len(groups))
	for _, g := range groups {
		teams = append(teams, entry{g, append([]uint64{}, members[g.ID]...)})
	}
	portal := ""
	if base, _ := a.lanEndpoints(c.Request); base != "" {
		portal = strings.TrimSuffix(base, "/v1") + "/#dashboard"
	}
	c.JSON(200, gin.H{"teams": teams, "leaders": leaders, "employees": employees, "portal_url": portal, "portal_local_url": strings.TrimSuffix(a.apiBase(), "/v1") + "/#dashboard"})
}

func uniquePositiveIDs(ids []uint64) bool {
	slices.Sort(ids)
	for i, v := range ids {
		if v == 0 || i > 0 && v == ids[i-1] {
			return false
		}
	}
	return true
}

var (
	errTeamBusy     = errors.New("分组内仍有员工或关联的组长账号，请先移出员工并解除授权")
	errMemberMoved  = errors.New("所选员工已变更或已在其他分组，请刷新后重试")
	errMissingTeams = errors.New("授权的分组已变更，请刷新后重试")
	errTeamChannels = errors.New("分组只能选择现有的共享 ChatGPT 账号，请检查所选渠道")
	errTeamModels   = errors.New("请从所选 ChatGPT 账号中选择有效的模型别名")
)

func teamChecked(c *gin.Context, err error) bool {
	switch {
	case errors.Is(err, gorm.ErrDuplicatedKey):
		fail(c, 409, "分组名称或团队登录账号已存在")
	case errors.Is(err, errTeamBusy), errors.Is(err, errMemberMoved), errors.Is(err, errMissingTeams):
		fail(c, 409, err.Error())
	case errors.Is(err, errTeamChannels), errors.Is(err, errTeamModels):
		fail(c, 400, err.Error())
	default:
		return checked(c, err)
	}
	return false
}

// Calls and membership use millisecond precision. An already reserved call
// in this millisecond must stay private when a member joins a new team.
func teamJoinTime(tx *gorm.DB) time.Time {
	return tx.NowFunc().Truncate(time.Millisecond).Add(time.Millisecond)
}

// The employee editor calls this only for an actual change in membership.
func touchEmployeeTeams(tx *gorm.DB, from, to uint64) error {
	ids := []uint64{}
	if from != 0 {
		ids = append(ids, from)
	}
	if to != 0 {
		ids = append(ids, to)
	}
	slices.Sort(ids)
	r := tx.Model(&Team{}).Where("id IN ?", ids).UpdateColumn("version", gorm.Expr("version + 1"))
	if r.Error != nil {
		return r.Error
	}
	if r.RowsAffected != int64(len(ids)) {
		return errMissingTeams
	}
	return nil
}

func (a *App) saveTeam(c *gin.Context) {
	var b struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		MemberIDs   []uint64        `json:"member_ids"`
		ChannelIDs  json.RawMessage `json:"channel_ids"`
		Models      json.RawMessage `json:"models"`
		Version     uint64          `json:"version"`
	}
	if !bind(c, &b) {
		return
	}
	b.Name = strings.TrimSpace(b.Name)
	b.Description = strings.TrimSpace(b.Description)
	if !label(b.Name) || utf8.RuneCountInString(b.Name) > 48 || utf8.RuneCountInString(b.Description) > 200 || strings.IndexFunc(b.Description, func(r rune) bool { return r != '\r' && r != '\n' && unicode.IsControl(r) }) >= 0 {
		fail(c, 400, "请输入有效的分组名称（最多 48 个字符）和说明（最多 200 个字符）")
		return
	}
	if b.MemberIDs == nil || !uniquePositiveIDs(b.MemberIDs) {
		fail(c, 400, "请提供完整的成员列表，编号不能重复")
		return
	}
	g := Team{Name: b.Name, Description: b.Description, Version: 1}
	fields := []string{"Name", "Description", "Version"}
	// Older editors only submitted membership. Never erase a model restriction
	// on an unrelated edit, or interpret null as an unrestricted model list.
	if b.ChannelIDs != nil || b.Models != nil {
		if json.Unmarshal(b.ChannelIDs, &g.ChannelIDs) != nil || g.ChannelIDs == nil || !uniquePositiveIDs(g.ChannelIDs) {
			fail(c, 400, "请提供完整的分组渠道列表，编号不能重复")
			return
		}
		if json.Unmarshal(b.Models, &g.Models) != nil || g.Models == nil || len(g.ChannelIDs) == 0 && len(g.Models) > 0 {
			fail(c, 400, "请提供分组模型列表，未分配账号时请传空数组")
			return
		}
		for _, name := range g.Models {
			if !modelName(name) {
				fail(c, 400, "模型别名无效")
				return
			}
		}
		fields = append(fields, "ChannelIDs", "Models")
	}
	var id uint64
	if c.Request.Method == http.MethodPut {
		id = idParam(c)
		if id == 0 {
			return
		}
	}
	err := a.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		if id == 0 {
			if err := tx.Create(&g).Error; err != nil {
				return err
			}
			id = g.ID
		} else {
			g.Version = b.Version + 1
			r := tx.Model(&Team{}).Where("id=? AND version=?", id, b.Version).Select(fields).Updates(&g)
			if r.Error != nil {
				return r.Error
			}
			if r.RowsAffected != 1 {
				return conflict
			}
		}
		// Lock the current and proposed members in ID order. Never move someone
		// from another team via a stale list and keep retained join dates intact.
		var es []Employee
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id", "team_id").Where("team_id=? OR id IN ?", id, b.MemberIDs).Order("id").Find(&es).Error; err != nil {
			return err
		}
		var add, remove []uint64
		found := 0
		for _, e := range es {
			if _, wanted := slices.BinarySearch(b.MemberIDs, e.ID); wanted {
				found++
				if e.TeamID != 0 && e.TeamID != id {
					return errMemberMoved
				}
				if e.TeamID == 0 {
					add = append(add, e.ID)
				}
			} else {
				remove = append(remove, e.ID)
			}
		}
		if found != len(b.MemberIDs) {
			return errMemberMoved
		}
		if err := validateTeamAccess(tx, &g); err != nil {
			return err
		}
		if len(remove) > 0 {
			if err := tx.Model(&Employee{}).Where("id IN ?", remove).Updates(map[string]any{"team_id": 0, "team_joined_at": nil}).Error; err != nil {
				return err
			}
		}
		if len(add) > 0 {
			return tx.Model(&Employee{}).Where("id IN ?", add).Updates(map[string]any{"team_id": id, "team_joined_at": teamJoinTime(tx)}).Error
		}
		return nil
	})
	if teamChecked(c, err) {
		auditTarget(c, id)
		c.JSON(200, gin.H{"id": id})
	}
}

func (a *App) deleteTeam(c *gin.Context) {
	id := idParam(c)
	if id == 0 {
		return
	}
	var b struct {
		Version uint64 `json:"version" binding:"required"`
	}
	if !bind(c, &b) {
		return
	}
	err := a.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		var g Team
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&g, id).Error; err != nil {
			return err
		}
		if g.Version != b.Version {
			return conflict
		}
		var members int64
		if err := tx.Model(&Employee{}).Where("team_id=?", id).Count(&members).Error; err != nil {
			return err
		}
		if members > 0 {
			return errTeamBusy
		}
		var leaders []TeamLeader
		if err := tx.Select("team_ids").Find(&leaders).Error; err != nil {
			return err
		}
		for _, l := range leaders {
			if slices.Contains(l.TeamIDs, id) {
				return errTeamBusy
			}
		}
		return tx.Delete(&g).Error
	})
	if teamChecked(c, err) {
		ok(c)
	}
}

var leaderUsername = regexp.MustCompile(`^[a-z][a-z0-9_.-]{2,47}$`)

func temporaryPassword(l *TeamLeader, now time.Time) (string, error) {
	password := base64.RawURLEncoding.EncodeToString(random(18))
	hash, err := bcrypt.GenerateFromPassword([]byte(password), 12)
	if err != nil {
		return "", err
	}
	until := now.Add(24 * time.Hour)
	l.Password = string(hash)
	l.TemporaryUntil = &until
	l.MustChange = true
	return password, nil
}

func (a *App) saveLeader(c *gin.Context) {
	var b struct {
		Username string   `json:"username"`
		Name     string   `json:"name"`
		Role     string   `json:"role"`
		TeamIDs  []uint64 `json:"team_ids"`
		Enabled  *bool    `json:"enabled"`
		Cost     *bool    `json:"can_view_cost"`
		Logs     *bool    `json:"can_view_logs"`
		Version  uint64   `json:"version"`
	}
	if !bind(c, &b) {
		return
	}
	b.Username = strings.TrimSpace(b.Username)
	b.Name = strings.TrimSpace(b.Name)
	if !leaderUsername.MatchString(b.Username) || b.Username == superAdminUsername || !label(b.Name) || utf8.RuneCountInString(b.Name) > 48 {
		fail(c, 400, "请检查登录账号和姓名，账号不能使用 admin")
		return
	}
	if b.Enabled == nil {
		fail(c, 400, "请设置账号启用状态")
		return
	}
	l := TeamLeader{Username: b.Username, Name: b.Name, Role: b.Role, Enabled: *b.Enabled, Version: 1}
	switch b.Role {
	case "", teamRoleLeader: // Original clients supplied only explicit team grants.
		if b.Cost == nil || b.Logs == nil || b.TeamIDs == nil || (*b.Enabled && len(b.TeamIDs) == 0) || !uniquePositiveIDs(b.TeamIDs) {
			fail(c, 400, "启用的组长至少要分配一个有效分组，请检查账号权限")
			return
		}
		l.Role, l.TeamIDs, l.CanViewCost, l.CanViewLogs = teamRoleLeader, b.TeamIDs, *b.Cost, *b.Logs
	case teamRoleAdmin:
		if len(b.TeamIDs) > 0 || b.Logs != nil && *b.Logs || b.Cost != nil && !*b.Cost {
			fail(c, 400, "管理员固定查看全部分组用量及费用，不能指定分组或查看逐条调用")
			return
		}
		l.TeamIDs, l.CanViewCost = []uint64{}, true
	default:
		fail(c, 400, "请选择组长或管理员")
		return
	}
	var pwd string
	if c.Request.Method == http.MethodPut {
		l.ID = idParam(c)
		if l.ID == 0 {
			return
		}
		l.Version = b.Version + 1
	} else {
		var err error
		pwd, err = temporaryPassword(&l, a.db.NowFunc())
		if !checked(c, err) {
			return
		}
	}
	err := a.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		// Serialize account grants against deletion of the same teams.
		var ids []uint64
		if err := tx.Model(&Team{}).Clauses(clause.Locking{Strength: "SHARE"}).Where("id IN ?", l.TeamIDs).Order("id").Pluck("id", &ids).Error; err != nil {
			return err
		}
		if len(ids) != len(l.TeamIDs) {
			return errMissingTeams
		}
		if l.ID == 0 {
			return tx.Create(&l).Error
		}
		q := tx.Model(&TeamLeader{}).Where("id=? AND username=? AND version=?", l.ID, l.Username, b.Version)
		if b.Role == "" {
			// A stale pre-role client must not convert an admin to a leader.
			q = q.Where("role = ?", teamRoleLeader)
		}
		result := q.Select("Name", "Role", "TeamIDs", "CanViewCost", "CanViewLogs", "Enabled", "Version").Updates(&l)
		return revokeLeaderSessions(tx, l.ID, result)
	})
	if !teamChecked(c, err) {
		return
	}
	auditTarget(c, l.ID)
	c.Set("audit.change", "role_"+l.Role)
	if pwd != "" {
		c.JSON(200, gin.H{"id": l.ID, "username": l.Username, "password": pwd})
		return
	}
	a.teamAuth.revoke(l.ID, b.Version)
	ok(c)
}

func (a *App) resetLeader(c *gin.Context) {
	id := idParam(c)
	if id == 0 {
		return
	}
	var b struct {
		Version uint64 `json:"version" binding:"required"`
	}
	if !bind(c, &b) {
		return
	}
	var leader TeamLeader
	if !checked(c, a.db.Select("id", "username", "version").First(&leader, id).Error) {
		return
	}
	if leader.Version != b.Version {
		checked(c, conflict)
		return
	}
	pwd, err := temporaryPassword(&leader, a.db.NowFunc())
	if !checked(c, err) {
		return
	}
	leader.Version++
	err = a.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&TeamLeader{}).Where("id=? AND version=?", id, b.Version).Select("Password", "Version", "MustChange", "TemporaryUntil").Updates(&leader)
		return revokeLeaderSessions(tx, id, result)
	})
	if !checked(c, err) {
		return
	}
	a.teamAuth.revoke(id, b.Version)
	c.JSON(200, gin.H{"username": leader.Username, "password": pwd})
}
