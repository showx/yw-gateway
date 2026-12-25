package main

import (
	"errors"
	"strings"
	"sync"
)

var errChatGPTBusy = errors.New("当前 ChatGPT 账号的并发请求已达上限，请等待已有请求结束后重试")

// The same login can have several independent Codex profiles. Keep only
// a digest on the route, and isolate legacy grants without an email.
func chatGPTAccountKey(email, profile string) string {
	if email = strings.ToLower(strings.TrimSpace(email)); email != "" {
		return digest("email:" + email)
	}
	return digest("profile:" + profile)
}

// Both listeners share one App, and the database instance lock excludes
// a second gateway. Only slot acquisition and release hold this mutex.
type chatGPTSlots struct {
	mu     sync.Mutex
	active map[string]int
}

func (s *chatGPTSlots) acquire(account string, limit int) func() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active[account] >= limit {
		return nil
	}
	if s.active == nil {
		s.active = make(map[string]int)
	}
	s.active[account]++
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.active[account]--
		if s.active[account] == 0 {
			delete(s.active, account)
		}
	}
}
