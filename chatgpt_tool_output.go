package main

import (
	"encoding/json"
	"maps"
	"strings"

	"github.com/gin-gonic/gin"
)

// A call for the requesting client, using its original tool name and input.
// Neither the App Server's RPC id nor its private tool alias leaves the gateway.
type clientToolCall struct {
	Kind, Name, Namespace, Arguments string
}

func (o *chatGPTOutput) beginResponse() error {
	for _, kind := range []string{"response.created", "response.in_progress"} {
		if err := o.emit(kind, gin.H{"response": o.response("in_progress", nil)}); err != nil {
			return err
		}
	}
	return nil
}

func (o *chatGPTOutput) endTextItem(status string) error {
	if err := o.emit("response.output_text.done", gin.H{"response_id": o.id, "item_id": o.message, "output_index": o.textIndex, "content_index": 0, "text": o.text.String()}); err != nil {
		return err
	}
	if err := o.emit("response.content_part.done", gin.H{"response_id": o.id, "item_id": o.message, "output_index": o.textIndex, "content_index": 0, "part": o.responsePart(o.text.String())}); err != nil {
		return err
	}
	return o.emit("response.output_item.done", gin.H{"response_id": o.id, "output_index": o.textIndex, "item": o.responseItem(status)})
}

// A Responses tool call ends this HTTP response. Its output arrives in the
// client's next request, paired with the public call_id below.
func (o *chatGPTOutput) finishTool(u *Usage) error {
	call := o.tool
	suffix := strings.TrimPrefix(o.id, "resp_")
	item := gin.H{"call_id": "call_" + suffix, "status": "completed"}
	var event, field string
	switch call.Kind {
	case "function":
		item["id"], item["type"] = "fc_"+suffix, "function_call"
		event, field = "response.function_call_arguments", "arguments"
	case "custom":
		item["id"], item["type"] = "ctc_"+suffix, "custom_tool_call"
		event, field = "response.custom_tool_call_input", "input"
	case "tool_search":
		item["id"], item["type"] = "tsc_"+suffix, "tool_search_call"
		item["execution"], item["arguments"] = "client", json.RawMessage(call.Arguments)
	default:
		return errChatIsolation
	}
	if field != "" {
		item["name"], item[field] = call.Name, call.Arguments
		if call.Namespace != "" {
			item["namespace"] = call.Namespace
		}
	}

	result := o.response("completed", u)
	output := make([]gin.H, 0, 2)
	if o.text.Len() > 0 {
		output = append(output, o.responseItem("completed"))
	}
	index := len(output)
	result["output"] = append(output, item)
	if !o.r.stream {
		return o.sendJSON(result, u)
	}
	if index == 0 {
		if err := o.beginResponse(); err != nil {
			return err
		}
	} else if err := o.endTextItem("completed"); err != nil {
		return err
	}

	// Tool search has a single JSON object and no argument delta events.
	added := maps.Clone(item)
	added["status"] = "in_progress"
	if field != "" {
		added[field] = ""
	}
	if err := o.emit("response.output_item.added", gin.H{"response_id": o.id, "output_index": index, "item": added}); err != nil {
		return err
	}
	if field != "" {
		if err := o.emit(event+".delta", gin.H{"response_id": o.id, "output_index": index, "item_id": item["id"], "delta": call.Arguments}); err != nil {
			return err
		}
		if err := o.emit(event+".done", gin.H{"response_id": o.id, "output_index": index, "item_id": item["id"], field: call.Arguments}); err != nil {
			return err
		}
	}
	if err := o.emit("response.output_item.done", gin.H{"response_id": o.id, "output_index": index, "item": item}); err != nil {
		return err
	}
	return o.emit("response.completed", gin.H{"response": result})
}
