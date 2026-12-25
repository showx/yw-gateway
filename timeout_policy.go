package main

import (
	"errors"
	"time"
)

// The warning thresholds are observational. Only the total forwarding
// budget cancels an upstream request, even if it has no visible output.
type timeoutPolicy struct {
	Chat         int `yaml:"chat" json:"chat"`
	Codex        int `yaml:"codex" json:"codex"`
	Reasoning    int `yaml:"reasoning" json:"reasoning"`
	WarnSeconds  int `yaml:"warn_seconds" json:"warn_seconds"`
	AlertSeconds int `yaml:"alert_seconds" json:"alert_seconds"`
}

func defaultTimeoutPolicy() timeoutPolicy {
	return timeoutPolicy{Chat: 180, Codex: 900, Reasoning: 1200, WarnSeconds: 60, AlertSeconds: 120}
}

func (p timeoutPolicy) validate() error {
	for _, seconds := range []int{p.Chat, p.Codex, p.Reasoning} {
		if seconds < 5 || seconds > 3600 {
			return errors.New("timeout_policy 的 chat、codex、reasoning 应在 5 至 3600 秒之间")
		}
	}
	if p.WarnSeconds < 1 || p.AlertSeconds <= p.WarnSeconds || p.AlertSeconds > 3600 {
		return errors.New("timeout_policy 的预警时间应满足 1 ≤ warn_seconds < alert_seconds ≤ 3600（秒）")
	}
	return nil
}

func (cfg Config) timeoutSeconds(class string) int {
	switch class {
	case "chat":
		return cfg.TimeoutPolicy.Chat
	case "codex":
		return cfg.TimeoutPolicy.Codex
	case "reasoning":
		return cfg.TimeoutPolicy.Reasoning
	default:
		return cfg.Timeout
	}
}

func (cfg Config) shutdownGrace() time.Duration {
	p := cfg.TimeoutPolicy
	return time.Duration(max(cfg.Timeout, p.Chat, p.Codex, p.Reasoning)+10) * time.Second
}
