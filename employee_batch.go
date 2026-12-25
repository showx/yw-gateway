package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math/big"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Hash stored settings, including exact nanodollars and the nullable RPM
// override. Ordinary use of a key must not invalidate an open editor.
func employeeEditRevision(e Employee) string {
	data, _ := json.Marshal([]any{e.ID, e.Name, e.TeamID, e.ChannelIDs, e.Enabled, e.RPM,
		e.Daily, e.Weekly, e.Monthly, e.Lifetime})
	return digest(string(data))
}

type employeeBatchTarget struct {
	ID       uint64 `json:"id"`
	Revision string `json:"revision"`
}

const maxBatchQuota = 100_000_000 * scale

var errBatchQuota = errors.New("额度须在 0 到 1 亿美元之间，最多保留 9 位小数")

type batchAmount int64

// Parse the JSON number before any floating-point rounding. Even a one-unit
// error can turn a very small limit into the unlimited sentinel.
func (v *batchAmount) UnmarshalJSON(raw []byte) error {
	if len(raw) > 64 {
		return errBatchQuota
	}
	amount, ok := new(big.Rat).SetString(string(raw))
	if !ok || amount.Sign() < 0 {
		return errBatchQuota
	}
	amount.Mul(amount, big.NewRat(scale, 1))
	if !amount.IsInt() || !amount.Num().IsInt64() || amount.Num().Int64() > maxBatchQuota {
		return errBatchQuota
	}
	*v = batchAmount(amount.Num().Int64())
	return nil
}

type quotaChange struct {
	Mode  string       `json:"mode"`
	Value *batchAmount `json:"value"`
}

type employeeBatchEdit struct {
	action string
	rpm    *int
	quotas map[string]quotaChange
}

type quotaField struct {
	column string
	limit  int64
}

func quotaFields(e Employee) map[string]quotaField {
	return map[string]quotaField{
		"daily_quota": {"daily", e.Daily}, "weekly_quota": {"weekly", e.Weekly},
		"quota": {"monthly", e.Monthly}, "total_quota": {"lifetime", e.Lifetime},
	}
}

func (edit *employeeBatchEdit) parse(body map[string]json.RawMessage) error {
	invalid := errors.New("每次只能批量修改额度、每分钟请求上限或员工状态中的一项")
	if len(body) != 2 {
		return invalid
	}
	switch {
	case body["quotas"] != nil:
		decoder := json.NewDecoder(bytes.NewReader(body["quotas"]))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&edit.quotas) != nil || len(edit.quotas) == 0 {
			return errBatchQuota
		}
		fields := quotaFields(Employee{})
		for period, q := range edit.quotas {
			if _, ok := fields[period]; !ok || q.Value == nil {
				return errors.New("请检查额度周期和金额")
			}
			switch q.Mode {
			case "set":
			case "add", "subtract":
				if *q.Value == 0 {
					return errors.New("增减金额须大于 0")
				}
			default:
				return errors.New("请选择设置、增加或减少额度")
			}
		}
		edit.action = "quotas"
	case body["rpm"] != nil:
		if json.Unmarshal(body["rpm"], &edit.rpm) != nil || edit.rpm != nil && (*edit.rpm < 0 || *edit.rpm > 100000) {
			return errors.New("每分钟请求上限须为 0 到 100000 的整数，留空跟随全局设置")
		}
		edit.action = "rpm"
	case string(body["enabled"]) == "true":
		edit.action = "enable"
	case string(body["enabled"]) == "false":
		edit.action = "disable"
	default:
		return invalid
	}
	return nil
}

var errBatchRange = errors.New("有员工的额度将超过 1 亿美元或减至 0 或负数，整批未保存。如需取消限制，请直接设为 0")

func (edit employeeBatchEdit) changes(e Employee) (map[string]any, error) {
	changes := make(map[string]any)
	switch edit.action {
	case "enable", "disable":
		if enabled := edit.action == "enable"; enabled != e.Enabled {
			changes["enabled"] = enabled
		}
	case "rpm":
		if (edit.rpm == nil) != (e.RPM == nil) || edit.rpm != nil && *edit.rpm != *e.RPM {
			changes["rpm"] = edit.rpm
		}
	case "quotas":
		fields := quotaFields(e)
		for period, q := range edit.quotas {
			f := fields[period]
			next := int64(*q.Value)
			if q.Mode != "set" {
				if f.limit == 0 {
					continue
				}
				if q.Mode == "subtract" {
					next = -next
				}
				next += f.limit
				if next <= 0 || next > maxBatchQuota {
					return nil, errBatchRange
				}
			}
			if next != f.limit {
				changes[f.column] = next
			}
		}
	}
	return changes, nil
}

func (a *App) batchEmployees(c *gin.Context) {
	var body map[string]json.RawMessage
	var targets []employeeBatchTarget
	decoder := json.NewDecoder(c.Request.Body)
	if decoder.Decode(&body) != nil || decoder.Decode(new(any)) != io.EOF {
		fail(c, 400, "请检查提交的字段和数值")
		return
	}
	members := json.NewDecoder(bytes.NewReader(body["employees"]))
	members.DisallowUnknownFields()
	if members.Decode(&targets) != nil || len(targets) == 0 || len(targets) > 200 {
		fail(c, 400, "每次请选择 1 至 200 名员工")
		return
	}
	ids := make([]uint64, len(targets))
	expected := make(map[uint64]string, len(targets))
	for i, t := range targets {
		if t.ID == 0 || t.Revision == "" || expected[t.ID] != "" {
			fail(c, 400, "员工编号重复或缺少员工信息，请重新选择")
			return
		}
		ids[i], expected[t.ID] = t.ID, t.Revision
	}
	var edit employeeBatchEdit
	if err := edit.parse(body); err != nil {
		fail(c, 400, err.Error())
		return
	}
	var changed []uint64
	err := a.employeeTransaction(c, func(tx *gorm.DB) error {
		var rows []Employee
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Omit("Models").
			Where("id IN ?", ids).Order("id").Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) != len(ids) {
			return conflict
		}
		for _, e := range rows {
			if employeeEditRevision(e) != expected[e.ID] {
				return conflict
			}
		}
		for _, e := range rows {
			changes, err := edit.changes(e)
			if err != nil {
				return err
			}
			if len(changes) > 0 {
				if err := tx.Model(&e).Updates(changes).Error; err != nil {
					return err
				}
				changed = append(changed, e.ID)
			}
		}
		return nil
	})
	if errors.Is(err, errBatchRange) {
		fail(c, 400, err.Error())
		return
	}
	if checked(c, err) {
		c.Set("audit.batch", changed)
		c.Set("audit.change", edit.action)
		c.JSON(200, gin.H{"ok": true, "updated": len(changed)})
	}
}
