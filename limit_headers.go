package main

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Codex can put the weekly limit in either slot. Only label a window when
// the provider explicitly sends its duration and its used percentage.
func headerWindows(h http.Header, now time.Time) (five, seven *UsageWindow) {
	var limits Limits
	for _, prefix := range []string{"x-codex-primary-", "x-codex-secondary-"} {
		read := func(field string) string {
			key := prefix + field
			values := h.Values(key)
			if values == nil {
				values = h[key] // Some adapters preserve lowercase header keys.
			}
			if len(values) != 1 {
				return ""
			}
			return strings.TrimSpace(values[0])
		}
		minutes, err := strconv.ParseInt(read("window-minutes"), 10, 32)
		if err != nil || (minutes != 300 && minutes != 10080) {
			continue
		}
		percent, err := strconv.ParseFloat(read("used-percent"), 64)
		if err != nil {
			continue
		}
		// Prefer the provider's absolute Unix seconds to avoid adding network
		// delay. A relative reset of zero is a valid, already elapsed reset.
		reset, err := strconv.ParseInt(read("reset-at"), 10, 64)
		if err != nil || reset <= 0 || reset >= 253402300800 {
			reset = 0
			if seconds, err := strconv.ParseInt(read("reset-after-seconds"), 10, 32); err == nil && seconds >= 0 {
				reset = now.Unix() + seconds
			}
		}
		limits.add(minutes*60, &percent, reset)
	}
	return limits.Five, limits.Seven
}
