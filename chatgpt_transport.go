package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

const chatGPTCodexURL = "https://chatgpt.com/backend-api/codex"

// Pool connections, never credentials. Evaluate the same proxy settings as the
// CLI for each request, including changes to the Windows loopback proxy.
var chatGPTHTTP = func() *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxIdleConnsPerHost = 16
	tr.Proxy = func(*http.Request) (*url.URL, error) {
		proxy, ok := probeProxy(codexEnv(""))
		if !ok {
			return nil, errors.New("ChatGPT 代理配置无效")
		}
		return proxy, nil
	}
	return tr
}()

var chatGPTHeaderID = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)

// The active workspace is distinct from the user ID. Read it from the managed
// CLI session, never from the employee's headers or an unverified token claim.
func chatGPTWorkspace(p profileCaller) (string, error) {
	var list struct {
		ActiveSessionID string
		Sessions        []struct {
			SessionID, SelectedWorkspaceAccountID string
			IsActive                              bool
		}
	}
	if p.Call("accountSession/list", map[string]bool{"refreshWorkspaceMetadata": false}, &list) == nil {
		for _, s := range list.Sessions {
			if s.IsActive && s.SessionID == list.ActiveSessionID && s.SessionID != "" {
				return s.SelectedWorkspaceAccountID, nil
			}
		}
		return "", errProfileAccount
	}
	// Older App Servers expose only account/read and may omit workspaceRouting.
	var current struct {
		Account          json.RawMessage
		WorkspaceRouting struct{ ChatGPTAccountID string }
	}
	if p.Call("account/read", map[string]bool{"refreshToken": false}, &current) != nil {
		return "", errProfileAccount
	}
	if err := validateProfileAccount(current.Account, ""); err != nil {
		return "", err
	}
	return current.WorkspaceRouting.ChatGPTAccountID, nil
}

func authorizeChatGPT(p profileCaller, req *http.Request, refresh bool) error {
	var auth struct {
		AuthMethod json.RawMessage
		AuthToken  string
	}
	if p.Call("getAuthStatus", map[string]bool{"includeToken": true, "refreshToken": refresh}, &auth) != nil {
		return errProfileAccount
	}
	switch string(auth.AuthMethod) {
	case "null", `"apikey"`, `"apiKey"`, `"amazonBedrock"`:
		return errProfileSignedOut
	case `"chatgpt"`:
	default:
		return errProfileAccount
	}
	if auth.AuthToken == "" {
		// A token refresh can fail temporarily even for a valid account.
		// Confirm sign-out before reporting a missing token as a lost grant.
		if errors.Is(checkProfileAccount(p, ""), errProfileSignedOut) {
			return errProfileSignedOut
		}
		return errProfileAccount
	}
	if strings.ContainsAny(auth.AuthToken, " \t\r\n") {
		// A malformed token alone can also indicate an incompatible CLI.
		return errProfileAccount
	}
	account, err := chatGPTWorkspace(p)
	if err != nil {
		return err
	}
	if account != "" {
		if !chatGPTHeaderID.MatchString(account) {
			return errProfileAccount
		}
		req.Header.Set("ChatGPT-Account-Id", account)
	}
	req.Header.Set("Authorization", "Bearer "+auth.AuthToken)
	return nil
}

func doChatGPT(ctx context.Context, profile, path string, body []byte, headers http.Header) (*http.Response, error) {
	return sendChatGPT(ctx, path, body, headers, chatGPTHTTP, func() (chatGPTSession, error) {
		return openCodex(ctx, profile)
	})
}

func sendChatGPT(ctx context.Context, path string, body []byte, headers http.Header, transport http.RoundTripper, open func() (chatGPTSession, error)) (*http.Response, error) {
	switch path {
	case "/responses", "/responses/compact", "/images/generations", "/images/edits", "/alpha/search":
	default:
		return nil, errors.New("不支持此 ChatGPT 接口")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p, err := open()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, errMissingProfile) {
			return nil, errMissingProfile
		}
		return nil, errProfileAccount
	}
	defer p.Close()
	var account string
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, chatGPTCodexURL+path, bytes.NewReader(body))
		if err != nil {
			return nil, errors.New("无法构造 ChatGPT 请求")
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Originator", "yw_gateway")
		req.Header.Set("User-Agent", "yw_gateway/1.1.0")
		req.Header.Set("X-Client-Request-Id", requestUUID())
		if path == "/responses" {
			// Codex does not need a second copy of its full tool catalog in
			// response.created and response.completed.
			req.Header.Set("X-Codex-Exclude", "tools")
		}
		if accept := headers.Get("Accept"); accept == "text/event-stream" || accept == "application/json" {
			req.Header.Set("Accept", accept)
		}
		if strings.HasPrefix(path, "/images/") {
			if id := headers.Get("X-Codex-Image-Turn-Id"); chatGPTHeaderID.MatchString(id) {
				req.Header.Set("X-Codex-Image-Turn-Id", id)
			}
		}
		if path == "/responses" && headers.Get("OpenAI-Beta") == "responses=experimental" {
			req.Header.Set("OpenAI-Beta", "responses=experimental")
		}
		err = authorizeChatGPT(p, req, attempt != 0)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			return nil, err
		}
		if attempt != 0 && account != req.Header.Get("ChatGPT-Account-Id") {
			return nil, errProfileMismatch
		}
		account = req.Header.Get("ChatGPT-Account-Id")
		// A single RoundTrip cannot follow redirects. Never replay a potentially
		// billable operation after a network error or a failed generation.
		resp, err := transport.RoundTrip(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, errors.New("ChatGPT 上游连接失败")
		}
		resp.Request = nil
		if resp.StatusCode != http.StatusUnauthorized || attempt != 0 {
			return resp, nil
		}
		resp.Body.Close()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
}
