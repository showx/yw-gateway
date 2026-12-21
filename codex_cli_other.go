//go:build !windows

package main

func installedCodexPaths() []string { return nil }

func codexLocalProxy() string { return "" }
