package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"
)

// Only the employee's Responses client can execute these tools. Project its
// declarations onto isolated dynamic functions with non-reserved names. Keep
// the mapping local to this one request, even for identically named channels.
type clientToolName struct{ kind, namespace, name string }
type clientTools struct {
	specs   []gin.H
	indices map[clientToolName]int
	names   map[string]clientToolName
}

type toolDefinition struct {
	Type, Name, Description, Execution string
	Parameters                         json.RawMessage
	Format                             struct{ Definition string }
	Tools                              json.RawMessage
}

var clientToolPart = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)
var errToolDefinition = errors.New("客户端工具声明无效，请检查名称、命名空间及参数格式")

func (t *clientTools) add(raw json.RawMessage, namespace string, choice json.RawMessage) error {
	var defs []toolDefinition
	if json.Unmarshal(raw, &defs) != nil || defs == nil {
		return errToolDefinition
	}
	for _, d := range defs {
		switch d.Type {
		case "namespace":
			if namespace != "" || !clientToolPart.MatchString(d.Name) {
				return errToolDefinition
			}
			if d.Tools != nil {
				if err := t.add(d.Tools, d.Name, choice); err != nil {
					return err
				}
			}
			continue
		case "function", "custom":
			if !clientToolPart.MatchString(d.Name) {
				return errToolDefinition
			}
		case "tool_search":
			if d.Execution != "client" {
				continue
			}
			d.Name = "tool_search"
		case "web_search", "web_search_preview", "local_shell", "shell", "apply_patch", "image_generation", "file_search", "mcp", "code_interpreter", "computer_use_preview":
			// Hosted capabilities are never run or registered on this host.
			if len(choice) == 0 && len(defs) == 1 {
				return errors.New("此渠道不提供托管工具，请使用客户端函数")
			}
			continue
		default:
			return errToolDefinition
		}
		if string(choice) == `"none"` {
			continue
		}
		if t.names == nil {
			t.indices = make(map[clientToolName]int)
			t.names = make(map[string]clientToolName)
		}
		key := clientToolName{d.Type, namespace, d.Name}
		// Additional tools can repeat or update an earlier definition.
		index, exists := t.indices[key]
		if !exists {
			index = len(t.specs)
			if index >= 1024 {
				return errors.New("单次请求的客户端工具超过 1024 个")
			}
			t.indices[key] = index
			t.specs = append(t.specs, nil)
		}
		alias := toolAlias(index, d.Name)
		t.names[alias] = key
		label := d.Name
		if namespace != "" {
			label = namespace + "." + label
		}
		desc := "Client tool " + label + ". " + d.Description
		schema := d.Parameters
		if d.Type == "custom" {
			schema = json.RawMessage(`{"type":"object","properties":{"input":{"type":"string","description":"Raw tool input, with no surrounding markdown or additional encoding."}},"required":["input"],"additionalProperties":false}`)
			desc += "\nPut the raw custom tool input in the input string."
			if d.Format.Definition != "" {
				desc += "\nInput grammar:\n" + d.Format.Definition
			}
		} else if len(schema) == 0 || string(schema) == "null" {
			schema = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		if len(schema) == 0 || schema[0] != '{' {
			return errToolDefinition
		}
		t.specs[index] = gin.H{"type": "function", "name": alias, "description": desc, "inputSchema": schema}
	}
	return nil
}

func toolAlias(index int, name string) string {
	alias := fmt.Sprintf("yw_client_%d_%s", index, name)
	return alias[:min(64, len(alias))]
}

type dynamicCall struct {
	ThreadID, TurnID, CallID, Namespace, Tool string
	Arguments                                 json.RawMessage
}

func (t clientTools) resolve(c dynamicCall) (*clientToolCall, error) {
	key, ok := t.names[c.Tool]
	if !ok || c.Namespace != "" || c.CallID == "" || len(c.Arguments) == 0 || c.Arguments[0] != '{' {
		return nil, errChatIsolation
	}
	args := string(c.Arguments)
	if key.kind == "custom" {
		var data struct{ Input *string }
		if !strictChatJSON(c.Arguments, &data) || data.Input == nil || strings.TrimSpace(*data.Input) == "" {
			return nil, errChatIsolation
		}
		args = *data.Input
	}
	return &clientToolCall{Kind: key.kind, Name: key.name, Namespace: key.namespace, Arguments: args}, nil
}
