package main

import (
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"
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
type employeeView struct {
	Employee
	budgets
	MonthSpent float64       `json:"spent"`
	WeekSpent  float64       `json:"weekly_spent"`
	DaySpent   float64       `json:"daily_spent"`
	TotalSpent float64       `json:"total_spent"`
	Keys       []EmployeeKey `json:"keys"`
}

func (a *App) employees(c *gin.Context) {
	var es []Employee
	var ks []EmployeeKey
	var ts []totals
	if !checked(c, a.db.Order("id DESC").Find(&es).Error) || !checked(c, a.db.Order("id DESC").Find(&ks).Error) || !checked(c, spending(a.db, a.db.NowFunc(), false).Scan(&ts).Error) {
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
		t := usage[e.ID]
		result = append(result, employeeView{Employee: e, budgets: budgets{dollars(e.Monthly), dollars(e.Weekly), dollars(e.Daily), dollars(e.Lifetime)},
			MonthSpent: dollars(t.Monthly), WeekSpent: dollars(t.Weekly), DaySpent: dollars(t.Daily), TotalSpent: dollars(t.Lifetime), Keys: append([]EmployeeKey{}, keys[e.ID]...)})
	}
	c.JSON(200, result)
}
func createKey(tx *gorm.DB, id uint64, name string) (string, error) {
	plain := "sk-yw-" + token()
	k := EmployeeKey{EmployeeID: id, Name: name, Prefix: plain[:14], Digest: digest(plain), Enabled: true}
	return plain, tx.Create(&k).Error
}
func (a *App) saveEmployee(c *gin.Context) {
	var body struct {
		Name, Department string
		Enabled          bool
		Models           []string
		budgets
	}
	if !bind(c, &body) {
		return
	}
	body.Name = strings.TrimSpace(body.Name)
	body.Department = strings.TrimSpace(body.Department)
	if !label(body.Name) || body.Department != "" && !label(body.Department) {
		fail(c, 400, "请检查员工姓名、部门（最多 96 字符）")
		return
	}
	for _, v := range []float64{body.Daily, body.Weekly, body.Monthly, body.Total} {
		if v < 0 || v > 1e8 || v > 0 && units(v) == 0 {
			fail(c, 400, "额度须在 0 到 1 亿美元之间，最小精度为十亿分之一美元")
			return
		}
	}
	for _, m := range body.Models {
		if !modelName(m) {
			fail(c, 400, "模型名称无效")
			return
		}
	}
	e := Employee{Name: body.Name, Department: body.Department, Enabled: body.Enabled, Models: body.Models, Daily: units(body.Daily), Weekly: units(body.Weekly), Monthly: units(body.Monthly), Lifetime: units(body.Total)}
	if c.Request.Method == "PUT" {
		id := idParam(c)
		if id == 0 {
			return
		}
		r := a.db.Model(&Employee{}).Where("id = ?", id).Select("Name", "Department", "Enabled", "Models", "Daily", "Weekly", "Monthly", "Lifetime").Updates(&e)
		if !checked(c, r.Error) {
			return
		}
		if r.RowsAffected == 0 {
			var existing Employee
			if !checked(c, a.db.First(&existing, id).Error) {
				return
			}
		}
		ok(c)
		return
	}
	var key string
	err := a.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&e).Error; err != nil {
			return err
		}
		var err error
		key, err = createKey(tx, e.ID, "默认 Key")
		return err
	})
	if checked(c, err) {
		c.JSON(200, gin.H{"id": e.ID, "key": key})
	}
}
func (a *App) addKey(c *gin.Context) {
	var v struct{ Name string }
	id := idParam(c)
	if id == 0 || !bind(c, &v) {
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
	key, err := createKey(a.db, id, v.Name)
	if checked(c, err) {
		c.JSON(200, gin.H{"key": key})
	}
}
func (a *App) editKey(c *gin.Context) {
	id := idParam(c)
	if id == 0 {
		return
	}
	var k EmployeeKey
	if !checked(c, a.db.First(&k, id).Error) {
		return
	}
	var err error
	if c.Request.Method == "DELETE" {
		err = a.db.Delete(&k).Error
	} else {
		var v struct{ Enabled *bool }
		if !bind(c, &v) {
			return
		}
		if v.Enabled == nil {
			fail(c, 400, "请指定是否启用")
			return
		}
		err = a.db.Model(&k).Update("enabled", *v.Enabled).Error
	}
	if checked(c, err) {
		ok(c)
	}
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
		if !oauth && old.AuthType != "chatgpt" {
			ch.Secret = old.Secret
		}
		if !oauth && v.Key == "" && (ch.BaseURL != old.BaseURL || ch.Protocol != old.Protocol || old.AuthType == "chatgpt") {
			fail(c, 400, "修改地址或协议时必须重新输入该渠道 Key")
			return
		}
	}
	if oauth {
		if v.Key != "" {
			fail(c, 400, "授权渠道不需要 API Key")
			return
		}
		if v.OAuthID == "" {
			if old.AuthType != "chatgpt" || old.ChatProfile == "" {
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
			if current.ChatProfile != old.ChatProfile || current.Secret != old.Secret {
				return conflict
			}
			return tx.Model(&ch).Select(fields).Updates(&ch).Error
		})
	}
	if oauth && v.OAuthID != "" {
		if !a.saveAuthorized(c, v.OAuthID, &ch, save) {
			return
		}
	} else if !checked(c, save()) {
		return
	}
	if old.ChatProfile != "" && old.ChatProfile != ch.ChatProfile {
		discardProfile(old.ChatProfile)
	}
	c.JSON(200, gin.H{"ok": true, "id": ch.ID})
}
func (a *App) deleteChannel(c *gin.Context) {
	id := idParam(c)
	if id == 0 {
		return
	}
	var ch Channel
	err := a.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&ch, id).Error; err != nil {
			return err
		}
		var n int64
		if err := tx.Model(&Model{}).Where("channel_id = ?", id).Count(&n).Error; err != nil {
			return err
		}
		if n != 0 {
			return conflict
		}
		return tx.Delete(&ch).Error
	})
	if errors.Is(err, conflict) {
		fail(c, 409, "请先移除或迁移此渠道关联的模型")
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
	if checked(c, a.db.Order("name,id").Find(&list).Error) {
		c.JSON(200, list)
	}
}
func (a *App) saveModel(c *gin.Context) {
	var m Model
	if !bind(c, &m) {
		return
	}
	m.ID = 0
	m.Name = strings.TrimSpace(m.Name)
	m.UpstreamModel = strings.TrimSpace(m.UpstreamModel)
	if !modelName(m.Name) || !modelName(m.UpstreamModel) || m.ChannelID == 0 {
		fail(c, 400, "请指定渠道、模型别名和上游模型 ID，模型名不能有空格")
		return
	}
	for _, price := range []float64{m.InputPrice, m.OutputPrice} {
		if price < 0 || price > 1e6 || price > 0 && price < 1e-6 {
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
		return tx.Model(&m).Select("Name", "ChannelID", "UpstreamModel", "Enabled", "InputPrice", "OutputPrice").Updates(&m).Error
	})
	if checked(c, err) {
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
