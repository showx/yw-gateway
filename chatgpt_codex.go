package main

import (
	"encoding/json"
	"slices"

	"github.com/gin-gonic/gin"
)

type chatGPTInput struct {
	text, effort string
	tools        clientTools
	items        []gin.H
	inputBytes   int
}

func (in *chatGPTInput) acceptOption(key string, v json.RawMessage) bool {
	switch key {
	case "reasoning":
		var reasoning struct{ Effort, Summary, Context string }
		if !strictChatJSON(v, &reasoning) ||
			!slices.Contains([]string{"", "none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra", "persistent"}, reasoning.Effort) ||
			!slices.Contains([]string{"", "none", "auto", "concise", "detailed"}, reasoning.Summary) ||
			!slices.Contains([]string{"", "all_turns", "last_turn"}, reasoning.Context) {
			return false
		}
		in.effort = reasoning.Effort
		return true
	case "text":
		var text struct {
			Verbosity string
			Format    *struct{ Type string }
		}
		return strictChatJSON(v, &text) &&
			slices.Contains([]string{"", "low", "medium", "high"}, text.Verbosity) &&
			(text.Format == nil || text.Format.Type == "text")
	case "include":
		var fields []string
		return json.Unmarshal(v, &fields) == nil && (len(fields) == 0 || slices.Equal(fields, []string{"reasoning.encrypted_content"}))
	case "client_metadata", "metadata":
		var metadata map[string]json.RawMessage
		if json.Unmarshal(v, &metadata) != nil || metadata == nil {
			return false
		}
		for _, value := range metadata {
			if len(value) == 0 || value[0] != '"' {
				return false
			}
		}
		return true
	case "prompt_cache_key":
		return len(v) > 0 && v[0] == '"'
	case "service_tier":
		// A desktop speed preference cannot select a paid tier on the host.
		return slices.Contains([]string{`"auto"`, `"default"`, `"priority"`, `"fast"`}, string(v))
	case "parallel_tool_calls":
		return string(v) == "true" || string(v) == "false"
	case "tool_choice":
		return string(v) == `"auto"` || string(v) == `"none"`
	}
	return false
}
