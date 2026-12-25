package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

// Exercise the real RPC field names with synthetic data. No login or network.
type transportProfile struct {
	textSessionFixture
	refresh                   []bool
	status, sessions, account string
}

func (p *transportProfile) open() (chatGPTSession, error) { return p, nil }

func (p *transportProfile) Call(method string, params, result any) error {
	options := params.(map[string]bool)
	switch method {
	case "getAuthStatus":
		if !options["includeToken"] {
			return errors.New("missing includeToken")
		}
		p.refresh = append(p.refresh, options["refreshToken"])
		status := p.status
		if status == "" {
			status = `{"authMethod":"chatgpt","authToken":"test-bearer"}`
			if options["refreshToken"] {
				status = `{"authMethod":"chatgpt","authToken":"test-renewed"}`
			}
		}
		return json.Unmarshal([]byte(status), result)
	case "accountSession/list":
		if options["refreshWorkspaceMetadata"] || p.account != "" {
			return errors.New("unsupported")
		}
		sessions := p.sessions
		if sessions == "" {
			sessions = `{"activeSessionId":"selected","sessions":[
				{"sessionId":"other","selectedWorkspaceAccountId":"wrong","isActive":false},
				{"sessionId":"selected","selectedWorkspaceAccountId":"account_123","isActive":true}]}`
		}
		return json.Unmarshal([]byte(sessions), result)
	case "account/read":
		return json.Unmarshal([]byte(p.account), result)
	default:
		return errors.New("unexpected RPC")
	}
}

func TestChatGPTTransportDestinations(t *testing.T) {
	for _, path := range []string{"/responses", "/responses/compact", "/alpha/search", "/images/generations", "/images/edits"} {
		t.Run(path, func(t *testing.T) {
			p := new(transportProfile)
			headers := make(http.Header)
			for _, key := range []string{"Authorization", "ChatGPT-Account-Id", "Cookie", "Forwarded", "X-Employee", "Proxy-Authorization", "Originator", "User-Agent", "Host", "Content-Type"} {
				headers.Set(key, "secret-employee")
			}
			headers.Set("Accept", "text/event-stream")
			headers.Set("X-Codex-Image-Turn-Id", "turn-9")
			headers.Set("OpenAI-Beta", "responses=experimental")
			const body = `{"test":true}`
			calls := 0
			rt := callbackRoundTrip(func(req *http.Request) (*http.Response, error) {
				calls++
				data, err := io.ReadAll(req.Body)
				req.Body.Close()
				if err != nil || string(data) != body || req.Method != http.MethodPost ||
					req.URL.String() != "https://chatgpt.com/backend-api/codex"+path || req.Host != "chatgpt.com" {
					t.Fatal("wrong request destination or body")
				}
				h := req.Header
				for _, vv := range h {
					if strings.Contains(strings.Join(vv, ","), "secret-employee") {
						t.Fatal("employee header leaked to ChatGPT")
					}
				}
				if h.Get("Authorization") != "Bearer test-bearer" || h.Get("ChatGPT-Account-Id") != "account_123" ||
					h.Get("Accept") != "text/event-stream" || h.Get("Content-Type") != "application/json" ||
					h.Get("Originator") == "" || h.Get("User-Agent") == "" ||
					(h.Get("X-Codex-Image-Turn-Id") == "turn-9") != strings.HasPrefix(path, "/images/") ||
					(h.Get("OpenAI-Beta") == "responses=experimental") != (path == "/responses") {
					t.Fatal("unexpected authentication or protocol headers")
				}
				resp := mockResponse(307, "https://redirect.invalid")
				resp.Request = req
				return resp, nil
			})
			resp, err := sendChatGPT(t.Context(), path, []byte(body), headers, rt, p.open)
			if err != nil || calls != 1 || resp.StatusCode != 307 || resp.Request != nil || !p.closed || headers.Get("Authorization") != "secret-employee" {
				t.Fatal("redirect followed, credentials retained, or login left open")
			}
			resp.Body.Close()
		})
	}
	for _, path := range []string{"", "/responses/", "/responses?url=bad", "//other.invalid", "/images/../auth", "/v1/images/generations"} {
		if _, err := sendChatGPT(t.Context(), path, nil, nil, nil, nil); err == nil {
			t.Fatalf("accepted %q", path)
		}
	}
}

type transportReply struct {
	io.Reader
	closed bool
}

func (b *transportReply) Close() error { b.closed = true; return nil }

func TestChatGPTTransportRefresh(t *testing.T) {
	for _, codes := range [][]int{{200}, {401, 200}, {401, 401}, {403}, {429}, {500}} {
		p := &transportProfile{account: `{"account":{"type":"chatgpt"},"workspaceRouting":{"chatgptAccountId":"legacy"}}`}
		var replies []*transportReply
		rt := callbackRoundTrip(func(req *http.Request) (*http.Response, error) {
			data, _ := io.ReadAll(req.Body)
			req.Body.Close()
			if string(data) != "{}" || req.Header.Get("ChatGPT-Account-Id") != "legacy" {
				t.Fatal("body or workspace changed")
			}
			expected := "Bearer test-bearer"
			if len(replies) != 0 {
				expected = "Bearer test-renewed"
			}
			if req.Header.Get("Authorization") != expected || len(replies) >= len(codes) {
				t.Fatal("unexpected retry or credential")
			}
			code := codes[len(replies)]
			b := &transportReply{Reader: strings.NewReader("{}")}
			replies = append(replies, b)
			return &http.Response{StatusCode: code, Body: b}, nil
		})
		resp, err := sendChatGPT(t.Context(), "/responses", []byte("{}"), nil, rt, p.open)
		if err != nil || resp.StatusCode != codes[len(codes)-1] || len(replies) != len(codes) || len(replies) != len(p.refresh) || p.refresh[0] || !p.closed {
			t.Fatalf("bad lifecycle on %v", codes)
		}
		if len(replies) == 2 && (!p.refresh[1] || !replies[0].closed) {
			t.Fatal("401 should refresh once and close the rejected response")
		}
		if replies[len(replies)-1].closed {
			t.Fatal("caller must own final response")
		}
		resp.Body.Close()
	}
}

func TestChatGPTTransportWorkspaceChange(t *testing.T) {
	p := new(transportProfile)
	rt := callbackRoundTrip(func(req *http.Request) (*http.Response, error) {
		req.Body.Close()
		if p.account != "" {
			t.Fatal("replayed into another workspace")
		}
		p.account = `{"account":{"type":"chatgpt"},"workspaceRouting":{"chatgptAccountId":"another"}}`
		return mockResponse(401, ""), nil
	})
	if _, err := sendChatGPT(t.Context(), "/images/generations", []byte("{}"), nil, rt, p.open); !errors.Is(err, errProfileMismatch) {
		t.Fatal("failed to report workspace change")
	}
}

func TestChatGPTTransportUsesCLIProxy(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:24567")
	t.Setenv("NO_PROXY", "")
	proxy, err := chatGPTHTTP.Proxy(nil)
	if err != nil || proxy == nil || proxy.Host != "127.0.0.1:24567" {
		t.Fatal("CLI proxy ignored")
	}
	t.Setenv("NO_PROXY", "chatgpt.com")
	if proxy, err := chatGPTHTTP.Proxy(nil); err != nil || proxy != nil {
		t.Fatal("bypass ignored")
	}
	t.Setenv("HTTPS_PROXY", "invalid://proxy.invalid")
	if _, err := chatGPTHTTP.Proxy(nil); err == nil {
		t.Fatal("invalid settings must not cause a direct connection")
	}
}

func TestChatGPTTransportErrors(t *testing.T) {
	for _, p := range []*transportProfile{
		{status: `{"authMethod":"apikey","authToken":"private"}`},
		{status: `{"authMethod":"chatgpt","authToken":null}`},
		{status: `{"authMethod":"chatgpt","authToken":"private\r\nExtra: injected"}`},
		{sessions: `{"activeSessionId":"another","sessions":[]}`},
		{account: `{"account":{"type":"apiKey"}}`},
	} {
		_, err := sendChatGPT(t.Context(), "/responses", nil, nil, nil, p.open)
		if err == nil || !p.closed || strings.Contains(err.Error(), "private") {
			t.Fatal("invalid session accepted or leaked")
		}
	}
	p := new(transportProfile)
	ctx, cancel := context.WithCancel(t.Context())
	rt := callbackRoundTrip(func(req *http.Request) (*http.Response, error) {
		if req.Context() != ctx {
			t.Fatal("request context lost")
		}
		return nil, errors.New("private proxy detail")
	})
	_, err := sendChatGPT(ctx, "/responses", nil, nil, rt, p.open)
	if err == nil || strings.Contains(err.Error(), "private") || len(p.refresh) != 1 || !p.closed {
		t.Fatal("unexpected retry or raw transport failure")
	}
	cancel()
	if _, err := sendChatGPT(ctx, "/responses", nil, nil, nil, nil); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled requests must not start the CLI")
	}
}
