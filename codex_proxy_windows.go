package main

import (
	"net/netip"
	"path"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// Only the current user's enabled, single loopback HTTP proxy is eligible.
// Leave PAC, remote proxies and protocol-specific configurations to the CLI.
func codexLocalProxy() string {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Internet Settings`, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	enabled, _, err := k.GetIntegerValue("ProxyEnable")
	if err != nil || enabled != 1 {
		return ""
	}
	if pac, _, _ := k.GetStringValue("AutoConfigURL"); pac != "" {
		return ""
	}
	server, _, _ := k.GetStringValue("ProxyServer")
	bypass, _, _ := k.GetStringValue("ProxyOverride")
	return codexProxyAddress(server, bypass)
}

func codexProxyAddress(server, bypass string) string {
	server = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(server)), "http://")
	if strings.HasPrefix(server, "localhost:") {
		server = "127.0.0.1:" + strings.TrimPrefix(server, "localhost:")
	}
	addr, err := netip.ParseAddrPort(server)
	if err != nil || !addr.Addr().IsLoopback() || addr.Addr().Zone() != "" || addr.Port() == 0 {
		return ""
	}
	for _, rule := range strings.Split(strings.ToLower(bypass), ";") {
		rule = strings.TrimSuffix(strings.TrimSpace(rule), ":443")
		for _, host := range []string{"chatgpt.com", "api.openai.com", "auth.openai.com"} {
			if ok, _ := path.Match(rule, host); ok {
				return ""
			}
		}
	}
	return "http://" + addr.String()
}
