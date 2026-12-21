package main

import (
	"net/url"
	"slices"
	"strings"
	"testing"
)

func TestCodexProxyAddress(t *testing.T) {
	withCredentials := url.URL{Scheme: "http", Host: "127.0.0.1:7890", User: url.UserPassword("demo", "test")}
	for _, tc := range []struct{ server, bypass, want string }{
		{"127.0.0.1:7890", "<local>;192.168.*;localhost", "http://127.0.0.1:7890"},
		{"http://localhost:1001", "", "http://127.0.0.1:1001"},
		{"[::1]:8118", "", "http://[::1]:8118"},
		{"127.0.0.1:7890", "*.openai.com", ""},
		{"127.0.0.1:7890", "localhost; ChatGPT.COM:443", ""},
		{"127.0.0.1:7890", "*", ""},
		{"127.0.0.1:0", "", ""},
		{"proxy.local:7890", "", ""},
		{testPrivateIP(1) + ":7890", "", ""},
		{withCredentials.String(), "", ""},
		{"http=127.0.0.1:123;https=127.0.0.1:321", "", ""},
		{"socks5://127.0.0.1:7890", "", ""},
	} {
		if got := codexProxyAddress(tc.server, tc.bypass); got != tc.want {
			t.Errorf("proxy %q bypass %q: got %q, want %q", tc.server, tc.bypass, got, tc.want)
		}
	}
}

func TestCodexExplicitProxyTakesPrecedence(t *testing.T) {
	for _, key := range []string{"HTTPS_PROXY", "HTTP_PROXY", "ALL_PROXY"} {
		t.Setenv(key, "")
	}
	t.Setenv("NO_PROXY", "localhost,example.invalid")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:12345")
	env := codexEnv(t.TempDir())
	if !slices.Contains(env, "HTTPS_PROXY=http://127.0.0.1:12345") || !slices.Contains(env, "NO_PROXY=localhost,example.invalid") {
		t.Fatal("explicit proxy settings lost")
	}
	for _, entry := range env {
		if strings.HasPrefix(entry, "ALL_PROXY=") || strings.HasPrefix(entry, "HTTP_PROXY=") {
			t.Fatal("injected another proxy alongside user settings")
		}
	}
}
