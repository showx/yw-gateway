package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

type resetMySQLSession struct {
	loginStub
	consumeCalls int
	loseReply    bool
	loseRefresh  bool
	beforeRead   func()
}

func (s *resetMySQLSession) Call(method string, params, result any) error {
	switch method {
	case "account/rateLimits/read":
		if s.loseRefresh && s.consumeCalls > 0 {
			return errors.New("private-refresh-marker")
		}
		if s.beforeRead != nil {
			s.beforeRead()
			s.beforeRead = nil
		}
	case "account/rateLimitResetCredit/consume":
		s.consumeCalls++
		if s.loseReply {
			return errors.New("private-rpc-marker")
		}
		s.limits = `{"rateLimits":{"primary":{"usedPercent":0,"windowDurationMins":300}},"rateLimitResetCredits":{"availableCount":1}}`
		return json.Unmarshal([]byte(`{"outcome":"reset"}`), result)
	}
	return s.loginStub.Call(method, params, result)
}

func TestChannelResetMySQL(t *testing.T) {
	a := integrationApp(t)
	ticket := token()
	a.sessions[digest(ticket)] = time.Now().Add(time.Minute)
	loginRequest(t, a.router(), "invalid", "POST", "channels/1/use-reset", "{}", 401)

	for _, tc := range []struct {
		name   string
		status int
		change string
	}{
		{"success", 200, "reset_used"},
		{"failed refresh", 200, "reset_used"},
		{"lost reply", 502, "reset_unknown"},
		{"no confirmation", 400, ""},
		{"API key", 409, ""},
		{"unbound", 409, ""},
		{"wrong login", 502, ""},
		{"changed balance", 409, "reset_empty"},
		{"replaced during preflight", 409, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stamp := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339Nano)
			ch := Channel{Name: tc.name, Email: "demo@example.invalid", AuthType: "chatgpt", ChatProfile: "private-profile", Enabled: true,
				WindowData: fmt.Sprintf(`{"updated_at":%q,"five":{"percent":100},"resets":2}`, stamp)}
			rpc := &resetMySQLSession{}
			rpc.limits = `{"rateLimits":{"primary":{"usedPercent":100,"windowDurationMins":300}},"rateLimitResetCredits":{"availableCount":2}}`
			switch tc.name {
			case "failed refresh":
				rpc.loseRefresh = true
			case "lost reply":
				rpc.loseReply = true
			case "API key":
				ch.AuthType, ch.ChatProfile = "api_key", ""
			case "unbound":
				ch.ChatProfile = ""
			case "wrong login":
				ch.Email = "other@example.invalid"
			case "changed balance":
				rpc.limits = `{"rateLimitResetCredits":{"availableCount":0}}`
			case "replaced during preflight":
				rpc.beforeRead = func() {
					if err := a.db.Model(&ch).Updates(map[string]any{"chat_profile": "replacement", "window_data": ""}).Error; err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := a.db.Create(&ch).Error; err != nil {
				t.Fatal(err)
			}
			r := gin.New()
			r.POST("/admin/api/channels/:id/use-reset", a.portalOrigin, a.requireAdmin, a.auditTrail, func(c *gin.Context) {
				a.channelReset(c, func(_ context.Context, profile string) (resetSession, error) {
					if profile != "private-profile" {
						t.Fatal("opened the wrong profile")
					}
					return rpc, nil
				})
			})
			path := fmt.Sprintf("channels/%d/use-reset", ch.ID)
			body := fmt.Sprintf(`{"confirm":%t,"name":%q,"email":%q,"updated_at":%q,"resets":2}`, tc.name != "no confirmation", ch.Name, ch.Email, stamp)
			data := loginRequest(t, r, ticket, "POST", path, body, tc.status)
			var saved Channel
			if err := a.db.First(&saved, ch.ID).Error; err != nil {
				t.Fatal(err)
			}
			var audit AuditEvent
			if err := a.db.Last(&audit).Error; err != nil || audit.TargetID != ch.ID || audit.Resource != "channel" ||
				audit.Action != "use_reset" || audit.Change != tc.change || audit.Status != tc.status {
				t.Fatalf("unexpected reset audit: %+v, %v", audit, err)
			}
			if strings.Contains(string(data)+saved.WindowData, "private-") {
				t.Fatal("exposed private profile or RPC error")
			}
			view := saved.windowView()
			switch tc.name {
			case "success":
				reply := readIntegration[struct {
					Outcome string
					Window  WindowView
				}](t, data)
				if reply.Outcome != "reset" || reply.Window.ChannelID != ch.ID || reply.Window.Resets == nil || *reply.Window.Resets != 1 ||
					view.Resets == nil || *view.Resets != 1 || view.Five == nil || view.Five.Percent != 0 || view.Error != "" {
					t.Fatal("successful reset did not publish and persist the refreshed quota")
				}
			case "lost reply", "failed refresh":
				if !view.PreviousResets || view.Error == "" {
					t.Fatal("uncertain balance was reported as current")
				}
				if tc.name == "failed refresh" && readIntegration[struct{ Warning string }](t, data).Warning == "" {
					t.Fatal("successful reset with failed refresh must warn the caller")
				}
			case "replaced during preflight":
				if saved.ChatProfile != "replacement" || saved.WindowData != "" {
					t.Fatal("old operation touched replacement grant")
				}
			}
			if tc.change == "reset_used" || tc.change == "reset_unknown" {
				loginRequest(t, r, ticket, "POST", path, body, 409)
				if rpc.consumeCalls != 1 {
					t.Fatalf("same confirmation consumed %d times", rpc.consumeCalls)
				}
			} else if rpc.consumeCalls != 0 {
				t.Fatal("rejected preflight reached consume")
			}
		})
	}
}
