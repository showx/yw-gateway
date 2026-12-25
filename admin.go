package main

import (
	"encoding/json"
	"errors"
	"math"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func idParam(c *gin.Context) uint64 {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		fail(c, 400, "编号无效")
		return 0
	}
	return id
}
func label(s string) bool {
	return s != "" && utf8.RuneCountInString(s) <= 96 && strings.IndexFunc(s, unicode.IsControl) < 0
}
func modelName(s string) bool {
	return s != "" && len(s) <= 150 && strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) < 0
}

type budgets struct {
	Monthly float64 `json:"quota"`
	Weekly  float64 `json:"weekly_quota"`
	Daily   float64 `json:"daily_quota"`
	Total   float64 `json:"total_quota"`
}
type budgetView struct {
	budgets
	Revision   string  `json:"revision"`
	MonthSpent float64 `json:"spent"`
	WeekSpent  float64 `json:"weekly_spent"`
	DaySpent   float64 `json:"daily_spent"`
	TotalSpent float64 `json:"total_spent"`
}
type employeeView struct {
	Employee
	budgetView
	Keys []EmployeeKey `json:"keys"`
}

func budgetSummary(e Employee, t totals) budgetView {
	return budgetView{
		budgets:    budgets{dollars(e.Monthly), dollars(e.Weekly), dollars(e.Daily), dollars(e.Lifetime)},
		Revision:   employeeEditRevision(e),
		MonthSpent: dollars(t.Monthly), WeekSpent: dollars(t.Weekly), DaySpent: dollars(t.Daily), TotalSpent: dollars(t.Lifetime),
	}
}

func (b budgets) apply(c *gin.Context, e *Employee) bool {
	for _, v := range []float64{b.Daily, b.Weekly, b.Monthly, b.Total} {
		if v < 0 || v > 1e8 || v > 0 && units(v) == 0 {
			fail(c, 400, "额度须在 0 到 1 亿美元之间，最小精度为十亿分之一美元")
			return false
		}
	}
	e.Daily, e.Weekly, e.Monthly, e.Lifetime = units(b.Daily), units(b.Weekly), units(b.Monthly), units(b.Total)
	return true
}

func (a *App) employees(c *gin.Context) {
	var es []Employee
	var ks []EmployeeKey
	var ts []totals
	if !checked(c, a.db.Order("id DESC").Find(&es).Error) || !checked(c, a.db.Order("id DESC").Find(&ks).Error) || !checked(c, spending(a.db, a.db.NowFunc(), false).Scan(&ts).Error) {
		return
	}
	if !checked(c, addTeamNames(a.db, es)) {
		return
	}
	usage := map[uint64]totals{}
	keys := map[uint64][]EmployeeKey{}
	for _, t := range ts {
		usage[t.EmployeeID] = t
	}
	for _, k := range ks {
		keys[k.EmployeeID] = append(keys[k.EmployeeID], k)
	}
	result := make([]employeeView, 0, len(es))
	for _, e := range es {
		if e.Models == nil {
			e.Models = []string{}
		}
		result = append(result, employeeView{Employee: e, budgetView: budgetSummary(e, usage[e.ID]), Keys: append([]EmployeeKey{}, keys[e.ID]...)})
	}
	c.JSON(200, result)
}
func (a *App) saveEmployee(c *gin.Context) {
	var body struct {
		Name               string
		Revision           *string `json:"revision"`
		TeamID             *uint64 `json:"team_id"`
		ExpectedTeamID     *uint64 `json:"expected_team_id"`
		Enabled            bool
		Models             []string
		RPM                json.RawMessage `json:"rpm"`
		ChannelIDs         json.RawMessage `json:"channel_ids"`
		ExpectedChannelIDs json.RawMessage `json:"expected_channel_ids"`
		KeyExpiresAt       *time.Time      `json:"key_expires_at"`
		budgets
	}
	if !bind(c, &body) {
		return
	}
	body.Name = strings.TrimSpace(body.Name)
	if !label(body.Name) {
		fail(c, 400, "请检查员工姓名（最多 96 字符）")
		return
	}
	e := Employee{Name: body.Name, Enabled: body.Enabled, Models: body.Models}
	if body.RPM != nil && (json.Unmarshal(body.RPM, &e.RPM) != nil || e.RPM != nil && (*e.RPM < 0 || *e.RPM > 100000)) {
		fail(c, 400, "每分钟请求上限须为 0 到 100000 的整数，留空跟随全局设置")
		return
	}
	if body.TeamID != nil {
		e.TeamID = *body.TeamID
	}
	if !body.budgets.apply(c, &e) {
		return
	}
	// Only omission selects the old API. Null must never broaden access.
	if body.ChannelIDs != nil {
		if len(body.Models) != 0 {
			fail(c, 400, "渠道授权不能与旧版模型权限同时设置")
			return
		}
		if json.Unmarshal(body.ChannelIDs, &e.ChannelIDs) != nil || e.ChannelIDs == nil || slices.Contains(e.ChannelIDs, 0) {
			fail(c, 400, "渠道编号须为正整数列表，未分配渠道请传空数组")
			return
		}
		slices.Sort(e.ChannelIDs)
		e.ChannelIDs = slices.Compact(e.ChannelIDs)
		e.Models = nil
	}
	for _, m := range body.Models {
		if !modelName(m) {
			fail(c, 400, "模型名称无效")
			return
		}
	}
	update := c.Request.Method == "PUT"
	var originalTeam uint64
	var expected []uint64
	if update {
		e.ID = idParam(c)
		if e.ID == 0 {
			return
		}
		if body.TeamID != nil && body.ExpectedTeamID == nil {
			fail(c, 400, "请提供员工原分组，未分组时填 0")
			return
		}
		if body.ExpectedTeamID != nil {
			originalTeam = *body.ExpectedTeamID
		}
		if body.ExpectedChannelIDs != nil && (json.Unmarshal(body.ExpectedChannelIDs, &expected) != nil || slices.Contains(expected, 0)) {
			fail(c, 400, "原渠道列表无效，请刷新后重试")
			return
		}
	} else {
		if !a.validExpiry(c, body.KeyExpiresAt) {
			return
		}
		// Creating a key without an explicit scope must not grant every channel.
		if e.ChannelIDs == nil && len(e.Models) == 0 {
			e.ChannelIDs = []uint64{}
		}
	}
	var key string
	var keyID uint64
	missingChannel := errors.New("所选渠道不存在，请刷新后重试")
	privateChannel := errors.New("员工专属渠道仅可分配给本人")
	changeTeam := body.TeamID != nil && originalTeam != e.TeamID
	err := a.employeeTransaction(c, func(tx *gorm.DB) error {
		// Match the group editor's lock order. Bump both roster versions so
		// a stale membership form cannot undo an employee transfer or creation.
		if changeTeam {
			if err := touchEmployeeTeams(tx, originalTeam, e.TeamID); err != nil {
				return err
			}
		}
		var current Employee
		if update {
			// A stale model-only client cannot undo a concurrent channel assignment.
			if err := lockEmployeeForEdit(tx, &current, e.ID, body.Revision); err != nil {
				return err
			}
			if body.ExpectedTeamID != nil && current.TeamID != originalTeam {
				return errMemberMoved
			}
			if current.ChannelIDs != nil && e.ChannelIDs == nil {
				return conflict
			}
			// Compare the list as it was when the editor opened. NULL and []
			// grant different permissions even though slices.Equal treats them alike.
			if body.ExpectedChannelIDs != nil {
				if (expected == nil) != (current.ChannelIDs == nil) || !slices.Equal(expected, current.ChannelIDs) {
					return conflict
				}
			} else if len(current.ChannelIDs) > 0 && !slices.Equal(current.ChannelIDs, e.ChannelIDs) {
				// Older clients cannot knowingly remove a newly self-bound channel.
				var owned Channel
				if err := tx.Select("id").Where("owner_employee_id = ?", current.ID).Limit(1).Find(&owned).Error; err != nil {
					return err
				}
				if owned.ID != 0 && slices.Contains(current.ChannelIDs, owned.ID) && !slices.Contains(e.ChannelIDs, owned.ID) {
					return conflict
				}
			}
		}
		if len(e.ChannelIDs) > 0 {
			var found []Channel
			if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Select("id", "owner_employee_id").
				Where("id IN ?", e.ChannelIDs).Order("id").Find(&found).Error; err != nil {
				return err
			}
			if len(found) != len(e.ChannelIDs) {
				return missingChannel
			}
			for _, ch := range found {
				if ch.OwnerEmployeeID != nil && (!update || *ch.OwnerEmployeeID != e.ID) {
					return privateChannel
				}
			}
		}
		if changeTeam && e.TeamID != 0 {
			joined := teamJoinTime(tx)
			e.TeamJoinedAt = &joined
		}
		if update {
			fields := []string{"Name", "Enabled", "Models", "ChannelIDs", "Daily", "Weekly", "Monthly", "Lifetime"}
			// Older clients omit rpm. Only an explicit null resets the override.
			if body.RPM != nil {
				fields = append(fields, "RPM")
			}
			if changeTeam {
				fields = append(fields, "TeamID", "TeamJoinedAt")
			}
			return tx.Model(&current).Select(fields).Updates(&e).Error
		}
		var err error
		key, keyID, err = createEmployeeWithKey(tx, &e, body.KeyExpiresAt)
		return err
	})
	if errors.Is(err, missingChannel) || errors.Is(err, privateChannel) {
		fail(c, 400, err.Error())
		return
	}
	if errors.Is(err, errMissingTeams) || errors.Is(err, errMemberMoved) {
		fail(c, 409, "分组或员工归属已变更，请刷新后重试")
		return
	}
	if !checked(c, err) {
		return
	}
	if update {
		ok(c)
	} else {
		auditTarget(c, e.ID)
		auditRelated(c, keyID)
		c.JSON(200, gin.H{"id": e.ID, "key": key})
	}
}

// Names are not unique for individual edits. Serialize them with imports in
// this gateway so concurrent batches cannot both pass the same name check.
func (a *App) employeeTransaction(c *gin.Context, fn func(*gorm.DB) error) error {
	a.employeeWrites.Lock()
	defer a.employeeWrites.Unlock()
	return a.db.WithContext(c.Request.Context()).Transaction(fn)
}

func createEmployeeWithKey(tx *gorm.DB, e *Employee, expiry *time.Time) (string, uint64, error) {
	if err := tx.Create(e).Error; err != nil {
		return "", 0, err
	}
	return issueKey(tx, e.ID, "默认 Key", expiry)
}

// Older single-employee clients omit revision. New editors must not undo a
// concurrent batch when saving the rest of a previously opened form.
func lockEmployeeForEdit(tx *gorm.DB, e *Employee, id uint64, revision *string) error {
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Omit("Models").First(e, id).Error; err != nil {
		return err
	}
	if revision != nil && *revision != employeeEditRevision(*e) {
		return conflict
	}
	return nil
}

func (a *App) channels(c *gin.Context) {
	list := []Channel{}
	if !checked(c, a.db.Order("priority DESC,id").Find(&list).Error) {
		return
	}
	for i := range list {
		list[i].HasKey = list[i].Secret != "" || list[i].ChatProfile != ""
		list[i].Breaker = a.breakers.view(list[i])
	}
	c.JSON(200, list)
}
func validBase(s string, port int) bool {
	u, err := url.Parse(s)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || len(s) > 512 {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	local := strings.EqualFold(u.Hostname(), "localhost") || ip.IsLoopback() || ip.IsPrivate()
	if ip.IsLinkLocalUnicast() || ip.IsUnspecified() || ip.IsMulticast() || (local && u.Port() == strconv.Itoa(port)) {
		return false
	}
	return u.Scheme == "https" || u.Scheme == "http" && local
}

var conflict = errors.New("resource conflict")

func (a *App) saveChannel(c *gin.Context) {
	var v struct {
		Channel
		Key     string `json:"api_key"`
		OAuthID string `json:"oauth_id"`
	}
	if !bind(c, &v) {
		return
	}
	ch := v.Channel
	ch.Email = ""
	ch.Plan = ""
	if ch.AuthType == "" {
		ch.AuthType = "api_key"
	}
	if ch.AuthType != "api_key" && ch.AuthType != "chatgpt" {
		fail(c, 400, "未知授权方式")
		return
	}
	oauth := ch.AuthType == "chatgpt"
	if oauth {
		ch.BaseURL = ""
		ch.Protocol = "openai"
	}
	if ch.Protocol == "" {
		ch.Protocol = "openai"
	}
	if ch.Protocol != "openai" && ch.Protocol != "anthropic" {
		fail(c, 400, "未知上游协议")
		return
	}
	ch.ID = 0
	ch.Name = strings.TrimSpace(ch.Name)
	ch.BaseURL = strings.TrimRight(strings.TrimSpace(ch.BaseURL), "/")
	v.Key = strings.TrimSpace(v.Key)
	if !label(ch.Name) || (!oauth && !validBase(ch.BaseURL, a.cfg.Port)) || ch.Priority > 1000000 || ch.Priority < -1000000 {
		fail(c, 400, "请检查渠道名、优先级及 Base URL。公网地址须用 HTTPS，禁止回指网关")
		return
	}
	if len(v.Key) > 16384 || strings.IndexFunc(v.Key, unicode.IsControl) >= 0 {
		fail(c, 400, "上游 Key 格式无效")
		return
	}
	var old Channel
	if c.Request.Method == "PUT" {
		id := idParam(c)
		if id == 0 {
			return
		}
		if !checked(c, a.db.First(&old, id).Error) {
			return
		}
		ch.ID = id
		if old.OwnerEmployeeID != nil {
			if !oauth || v.OAuthID != "" || v.Key != "" {
				fail(c, 409, "员工专属渠道仅可由本人在自助授权页更换账号")
				return
			}
			if old.ChatProfile == "" && ch.Enabled {
				fail(c, 409, "员工尚未绑定账号，无法启用")
				return
			}
		}
		if !oauth && old.AuthType != "chatgpt" {
			ch.Secret = old.Secret
		}
		if !oauth && v.Key == "" && (ch.BaseURL != old.BaseURL || ch.Protocol != old.Protocol || old.AuthType == "chatgpt") {
			fail(c, 400, "修改地址或协议时必须重新输入该渠道 Key")
			return
		}
	}
	if ch.OwnerEmployeeID != nil && (old.OwnerEmployeeID == nil || *old.OwnerEmployeeID != *ch.OwnerEmployeeID) {
		fail(c, 400, "专属渠道归属只能由员工自助授权建立")
		return
	}
	ch.OwnerEmployeeID = old.OwnerEmployeeID
	if oauth {
		if v.Key != "" {
			fail(c, 400, "授权渠道不需要 API Key")
			return
		}
		if v.OAuthID == "" {
			if old.AuthType != "chatgpt" || old.ChatProfile == "" && old.OwnerEmployeeID == nil {
				fail(c, 400, "请先完成 ChatGPT 授权")
				return
			}
			ch.ChatProfile = old.ChatProfile
			ch.Email = old.Email
			ch.Plan = old.Plan
		}
	} else {
		if v.OAuthID != "" {
			fail(c, 400, "请确认授权方式")
			return
		}
		if v.Key != "" {
			ch.Secret = a.seal(v.Key)
		}
		if ch.Secret == "" {
			fail(c, 400, "请填写上游 API Key")
			return
		}
	}
	save := func() error {
		if ch.ID == 0 {
			return a.db.Create(&ch).Error
		}
		fields := []string{"Name", "BaseURL", "Secret", "Priority", "Enabled", "Protocol", "ChatProfile", "AuthType", "Email", "Plan"}
		if v.Key != "" || v.OAuthID != "" {
			fields = append(fields, "WindowData")
		}
		return a.db.Transaction(func(tx *gorm.DB) error {
			var current Channel
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&current, ch.ID).Error; err != nil {
				return err
			}
			if loginSnapshot(current) != loginSnapshot(old) {
				return conflict
			}
			return tx.Model(&ch).Select(fields).Updates(&ch).Error
		})
	}
	if oauth && v.OAuthID != "" {
		if !a.saveAuthorized(c, v.OAuthID, &ch, old, save) {
			return
		}
	} else if !checked(c, save()) {
		return
	}
	if old.ChatProfile != "" && old.ChatProfile != ch.ChatProfile {
		discardProfile(old.ChatProfile)
	}
	auditTarget(c, ch.ID)
	c.JSON(200, gin.H{"ok": true, "id": ch.ID})
}
func (a *App) deleteChannel(c *gin.Context) {
	id := idParam(c)
	if id == 0 {
		return
	}
	// Ownership is immutable. Read it before the transaction so we can lock
	// employee first, without establishing an old snapshot for the model count.
	db := a.db.WithContext(c.Request.Context())
	var original Channel
	if !checked(c, db.Select("owner_employee_id").First(&original, id).Error) {
		return
	}
	var ch Channel
	inUse := errors.New("请先移除或迁移此渠道关联的模型")
	err := db.Transaction(func(tx *gorm.DB) error {
		lock := clause.Locking{Strength: "UPDATE"}
		var owner Employee
		if original.OwnerEmployeeID != nil {
			if err := tx.Clauses(lock).Select("id", "channel_ids").Where("id = ?", *original.OwnerEmployeeID).Limit(1).Find(&owner).Error; err != nil {
				return err
			}
		}
		if err := tx.Clauses(lock).First(&ch, id).Error; err != nil {
			return err
		}
		if (ch.OwnerEmployeeID == nil) != (original.OwnerEmployeeID == nil) ||
			ch.OwnerEmployeeID != nil && *ch.OwnerEmployeeID != *original.OwnerEmployeeID {
			return conflict
		}
		var n int64
		if err := tx.Model(&Model{}).Where("channel_id = ?", id).Count(&n).Error; err != nil {
			return err
		}
		if n != 0 {
			return inUse
		}
		if slices.Contains(owner.ChannelIDs, id) {
			owner.ChannelIDs = slices.DeleteFunc(owner.ChannelIDs, func(channelID uint64) bool { return channelID == id })
			if err := tx.Model(&owner).Select("ChannelIDs").Updates(&owner).Error; err != nil {
				return err
			}
		}
		return tx.Delete(&ch).Error
	})
	if errors.Is(err, inUse) {
		fail(c, 409, err.Error())
		return
	}
	if checked(c, err) {
		if ch.ChatProfile != "" {
			discardProfile(ch.ChatProfile)
		}
		ok(c)
	}
}

func (a *App) models(c *gin.Context) {
	list := []Model{}
	if !checked(c, a.db.Order("name,id").Find(&list).Error) {
		return
	}
	type modelView struct {
		Model
		EffectiveCacheReadPrice  float64 `json:"effective_cache_read_price"`
		EffectiveCacheWritePrice float64 `json:"effective_cache_write_price"`
	}
	result := make([]modelView, 0, len(list))
	for _, m := range list {
		read, write := cachePrices(m.UpstreamModel, m.InputPrice, m.CacheReadPrice, m.CacheWritePrice)
		result = append(result, modelView{m, read, write})
	}
	c.JSON(200, result)
}
func (a *App) saveModel(c *gin.Context) {
	// Older consoles omit cache prices on PUT. Only explicit null resets them.
	var body struct {
		Model
		Read  json.RawMessage `json:"cache_read_price"`
		Write json.RawMessage `json:"cache_write_price"`
	}
	if !bind(c, &body) {
		return
	}
	m := body.Model
	m.ID = 0
	m.Name = strings.TrimSpace(m.Name)
	m.UpstreamModel = strings.TrimSpace(m.UpstreamModel)
	if !modelName(m.Name) || !modelName(m.UpstreamModel) || m.ChannelID == 0 {
		fail(c, 400, "请指定渠道、模型别名和上游模型 ID，模型名不能有空格")
		return
	}
	fields := []string{"Name", "ChannelID", "UpstreamModel", "Enabled", "InputPrice", "OutputPrice"}
	if body.Read != nil {
		if json.Unmarshal(body.Read, &m.CacheReadPrice) != nil {
			fail(c, 400, "缓存读取单价无效")
			return
		}
		fields = append(fields, "CacheReadPrice")
	}
	if body.Write != nil {
		if json.Unmarshal(body.Write, &m.CacheWritePrice) != nil {
			fail(c, 400, "缓存写入单价无效")
			return
		}
		fields = append(fields, "CacheWritePrice")
	}
	for _, price := range []*float64{&m.InputPrice, &m.OutputPrice, m.CacheReadPrice, m.CacheWritePrice} {
		if price != nil && (*price < 0 || *price > 1e6 || math.Round(*price*1e6)/1e6 != *price) {
			fail(c, 400, "价格超出范围，支持每百万 Token 0 至 100 万美元，最多 6 位小数")
			return
		}
	}
	if c.Request.Method == "PUT" {
		m.ID = idParam(c)
		if m.ID == 0 {
			return
		}
	}
	err := a.db.Transaction(func(tx *gorm.DB) error {
		var ch Channel
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&ch, m.ChannelID).Error; err != nil {
			return err
		}
		if m.ID == 0 {
			return tx.Create(&m).Error
		}
		var prev Model
		if err := tx.First(&prev, m.ID).Error; err != nil {
			return err
		}
		return tx.Model(&m).Select(fields).Updates(&m).Error
	})
	if checked(c, err) {
		auditTarget(c, m.ID)
		ok(c)
	}
}
func (a *App) deleteModel(c *gin.Context) {
	id := idParam(c)
	if id == 0 {
		return
	}
	if checked(c, a.db.Delete(&Model{}, id).Error) {
		ok(c)
	}
}
