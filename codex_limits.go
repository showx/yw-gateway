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
	Used    *float64 `json:"usedPercent"`
	Minutes int64    `json:"windowDurationMins"`
	Reset   int64    `json:"resetsAt"`
}
type codexBucket struct {
	Primary, Secondary *codexPeriod
	Plan               string `json:"planType"`
	ID                 string `json:"limitId"`
	Credits            struct {
		Balance   json.RawMessage
		Unlimited bool
	}
}

var errMissingWindows = errors.New("当前 Codex 登录未提供 5 小时或 7 天用量，请确认登录方式与套餐")

func parseCodex(raw []byte, now time.Time) (Limits, error) {
	var data struct {
		RateLimits            codexBucket
		RateLimitsByLimitID   map[string]codexBucket
		RateLimitResetCredits *struct{ AvailableCount *int }
	}
	if json.Unmarshal(raw, &data) != nil {
		return Limits{}, errors.New("无法解析本机 Codex 返回的用量")
	}
	b := data.RateLimits
	if codex, ok := data.RateLimitsByLimitID["codex"]; ok {
		b = codex
	}
	s := Limits{Plan: b.Plan, UpdatedAt: &now, Credits: creditText(b.Credits.Unlimited, b.Credits.Balance)}
	if data.RateLimitResetCredits != nil {
		s.Resets = data.RateLimitResetCredits.AvailableCount
	}
	for _, w := range []*codexPeriod{b.Primary, b.Secondary} {
		if w != nil && (w.Minutes == 300 || w.Minutes == 10080) {
			s.add(w.Minutes*60, w.Used, w.Reset)
		}
	}
	if !s.valid() {
		return Limits{}, errMissingWindows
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
