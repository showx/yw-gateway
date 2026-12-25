package main

import (
	"math"
	"strings"
)

// Standard cache ratios for known upstream IDs, relative to this channel's
// own input price. A public alias or an unknown model never inherits another
// model's discount. Explicit prices (including zero) override each side.
func cachePrices(upstream string, input float64, read, write *float64) (float64, float64) {
	r, w := input, input
	model := strings.ToLower(strings.TrimSpace(upstream))
	model = strings.TrimPrefix(model, "openai/")
	switch model {
	case "gpt-6.1-sol", "gpt-6.1-terra", "gpt-6.2-sol", "gpt-6.2-astra", "gpt-6.3-astra":
		r, w = input/20, input*1.25
	case "gpt-6-astra", "gpt-6-luna", "gpt-6-sol", "gpt-5.6", "gpt-5.6-sol", "gpt-5.6-terra", "gpt-5.6-luna",
		"claude-haiku-4-5", "claude-sonnet-4-5", "claude-sonnet-4-6", "claude-opus-4-5", "claude-opus-4-6", "claude-opus-4-7", "claude-opus-4-8":
		r, w = input/10, input*1.25
	case "gpt-5", "gpt-5-mini", "gpt-5-nano", "gpt-5-codex", "gpt-5.1", "gpt-5.1-codex", "gpt-5.1-codex-mini",
		"gpt-5.1-codex-max", "gpt-5.2", "gpt-5.2-codex", "gpt-5.3-codex", "gpt-5.4", "gpt-5.4-mini", "gpt-5.4-nano", "gpt-5.5":
		r = input / 10
	case "gpt-4.1", "gpt-4.1-mini", "gpt-4.1-nano":
		r = input / 4
	case "gpt-4o", "gpt-4o-mini":
		r = input / 2
	}
	if read != nil {
		r = *read
	}
	if write != nil {
		w = *write
	}
	// Six input decimals plus two more for automatic cache ratios.
	return math.Round(r*1e8) / 1e8, math.Round(w*1e8) / 1e8
}

type tokenPrices struct {
	input, output, read, write float64
}

func (r Route) prices() tokenPrices {
	read, write := cachePrices(r.UpstreamModel, r.InputPrice, r.CacheReadPrice, r.CacheWritePrice)
	return tokenPrices{r.InputPrice, r.OutputPrice, read, write}
}

// Usage.Input includes cache hits and writes. Compute the four disjoint costs
// in 1e-8 dollars per million tokens, then round once to nanodollars.
func (p tokenPrices) charge(u Usage) int64 {
	ordinary := u.Input - u.CacheRead - u.CacheWrite
	cost := float64(ordinary)*math.Round(p.input*1e8) +
		float64(u.CacheRead)*math.Round(p.read*1e8) +
		float64(u.CacheWrite)*math.Round(p.write*1e8) +
		float64(u.Output)*math.Round(p.output*1e8)
	return int64(math.Round(min(cost/1e5, 1e18)))
}

// The final billing boundary must never turn an approximate counter into
// a debit, even if a new adapter supplies one. Keep any independently known side.
func (u *Usage) excludeEstimates() {
	if u.Estimated && !u.InputEstimated && !u.OutputEstimated {
		u.InputEstimated, u.OutputEstimated = true, true
	}
	if u.Input < 0 || u.Input >= tokenCountLimit || u.CacheRead < 0 || u.CacheWrite < 0 ||
		u.CacheRead > u.Input || u.CacheWrite > u.Input-u.CacheRead {
		u.InputEstimated = true
	}
	if u.Output < 0 || u.Output >= tokenCountLimit {
		u.OutputEstimated = true
	}
	if u.InputEstimated {
		u.Input, u.CacheRead, u.CacheWrite = 0, 0, 0
	}
	if u.OutputEstimated {
		u.Output = 0
	}
	if u.InputEstimated || u.OutputEstimated {
		u.Estimated, u.Uncertain = true, true
	}
}

// Admission covers the highest applicable input rate, without assuming a
// cache hit. This is a temporary hold only, including after a process restart.
func charge(r Route, in, out int64) int64 {
	p := r.prices()
	p.input = max(p.input, p.read, p.write)
	return p.charge(Usage{Input: max(0, in), Output: max(0, out)})
}
