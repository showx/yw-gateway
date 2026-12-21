package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"
)

type codexPeriod struct {
	Used    *float64        `json:"usedPercent"`
	Minutes int64           `json:"windowDurationMins"`
	Reset   json.RawMessage `json:"resetsAt"`
}
type codexBucket struct {
	Primary, Secondary json.RawMessage
	Plan               string `json:"planType"`
	ID                 string `json:"limitId"`
	Credits            json.RawMessage
}

var errMissingWindows = errors.New("当前 Codex 登录未提供用量窗口、点数或重置次数，请确认登录方式与套餐")
var errInvalidLimits = errors.New("无法解析本机 Codex 返回的用量")

// Fill gaps in a single reply, in order of precedence. A duplicate window
// cannot replace a primary sample or lend it an unrelated reset timestamp.
func (b codexBucket) fill(s *Limits) error {
	var err error
	if s.Plan == "" && len(b.Plan) <= 64 && label(b.Plan) {
		s.Plan = b.Plan
	}
	if s.Credits == "" && b.Credits != nil {
		var credits struct {
			Balance   json.RawMessage
			Unlimited bool
		}
		if json.Unmarshal(b.Credits, &credits) == nil {
			s.Credits = creditText(credits.Unlimited, credits.Balance)
		} else {
			err = errInvalidLimits
		}
	}
	for _, raw := range []json.RawMessage{b.Primary, b.Secondary} {
		if raw == nil {
			continue
		}
		var w codexPeriod
		if json.Unmarshal(raw, &w) != nil {
			err = errInvalidLimits
			continue
		}
		if (w.Minutes == 300 && s.Five == nil) || (w.Minutes == 10080 && s.Seven == nil) {
			var reset int64
			// A missing or malformed reset must not hide a known percentage.
			_ = json.Unmarshal(w.Reset, &reset)
			s.add(w.Minutes*60, w.Used, reset)
		}
	}
	return err
}

func parseCodex(raw []byte, now time.Time) (Limits, error) {
	var data struct {
		RateLimits            json.RawMessage
		RateLimitsByLimitID   map[string]json.RawMessage
		RateLimitResetCredits json.RawMessage
	}
	if json.Unmarshal(raw, &data) != nil {
		return Limits{}, errInvalidLimits
	}
	s := Limits{UpdatedAt: &now}
	// Ignore model-specific buckets, including an ambiguous legacy snapshot
	// when the map names other limits and the snapshot has no ID of its own.
	legacyUnambiguous := len(data.RateLimitsByLimitID) == 0
	emptyErr := errMissingWindows
	if named, ok := data.RateLimitsByLimitID["codex"]; ok {
		var b codexBucket
		if json.Unmarshal(named, &b) != nil {
			emptyErr = errInvalidLimits
		} else if b.ID == "codex" || b.ID == "" {
			if err := b.fill(&s); err != nil {
				emptyErr = err
			}
			legacyUnambiguous = len(data.RateLimitsByLimitID) == 1
		}
	}
	if data.RateLimits != nil {
		var b codexBucket
		if json.Unmarshal(data.RateLimits, &b) != nil {
			emptyErr = errInvalidLimits
		} else if b.ID == "codex" || (b.ID == "" && legacyUnambiguous) {
			if err := b.fill(&s); err != nil {
				emptyErr = err
			}
		}
	}
	if data.RateLimitResetCredits != nil {
		var resets struct{ AvailableCount *int }
		if json.Unmarshal(data.RateLimitResetCredits, &resets) != nil {
			emptyErr = errInvalidLimits
		} else if resets.AvailableCount != nil && *resets.AvailableCount >= 0 {
			s.Resets = resets.AvailableCount
		}
	}
	if !s.valid() && s.Credits == "" && s.Resets == nil {
		return Limits{}, emptyErr
	}
	return s, nil
}

func queryCodex(ctx context.Context) (Limits, error) {
	// Use the app-server read API as the signed-in OS user. No access to auth.json,
	// no shell, no model invocation, and no channel configuration is involved.
	path, err := codexExecutable()
	if err != nil {
		return Limits{}, err
	}
	cmd := exec.CommandContext(ctx, path, "app-server", "--listen", "stdio://")
	cmd.Dir = os.TempDir()
	hideConsole(cmd)
	in, err := cmd.StdinPipe()
	if err != nil {
		return Limits{}, errors.New("无法连接本机 Codex")
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return Limits{}, errors.New("无法连接本机 Codex")
	}
	if err = cmd.Start(); err != nil {
		return Limits{}, errors.New("无法启动本机 Codex CLI")
	}
	defer func() {
		in.Close()
		timer := time.AfterFunc(700*time.Millisecond, func() { _ = cmd.Process.Kill() })
		_ = cmd.Wait()
		timer.Stop()
	}()
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 16<<10), 2<<20)
	call := func(id int, msg string) (json.RawMessage, error) {
		if _, e := fmt.Fprintln(in, msg); e != nil {
			return nil, e
		}
		for sc.Scan() {
			var reply struct {
				ID     int
				Result json.RawMessage
				Error  *struct{ Code int }
			}
			if json.Unmarshal(sc.Bytes(), &reply) != nil || reply.ID != id {
				continue
			}
			if reply.Error != nil {
				return nil, errors.New("command rejected")
			}
			return reply.Result, nil
		}
		return nil, io.EOF
	}
	if _, err = call(1, `{"id":1,"method":"initialize","params":{"clientInfo":{"name":"yw_gateway","title":"YW Gateway","version":"1.0.0"}}}`); err != nil {
		return Limits{}, errors.New("Codex 初始化失败，请检查 CLI 版本和登录状态")
	}
	fmt.Fprintln(in, `{"method":"initialized"}`)
	reply, err := call(2, `{"id":2,"method":"account/rateLimits/read"}`)
	if err != nil {
		return Limits{}, errors.New("本机 Codex 查询失败，请检查 ChatGPT 登录状态和网络")
	}
	return parseCodex(reply, time.Now().UTC())
}
