//go:build !windows

package main

func installedCodexPaths() []codexCandidate { return nil }

func codexLocalProxy() string { return "" }
