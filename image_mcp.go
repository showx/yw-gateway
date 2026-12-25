package main

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

// Streamable HTTP with one JSON-RPC message per POST. Each request is
// authenticated independently, including edits referencing a Codex turn.
func (a *App) imageMCP(c *gin.Context) {
	a.serveImageMCP(c, a.authorize, a.runMCPImage)
}

type mcpImageRunner func(*gin.Context, string, []byte, bool) ([]byte, string)

func (a *App) serveImageMCP(c *gin.Context, authorize func(string) (*Principal, error), run mcpImageRunner) {
	id := hex.EncodeToString(random(16))
	c.Header("X-Request-Id", id)
	c.Header("Cache-Control", "no-store")
	if !chatGPTDirect(c.Request, true) || len(c.Request.Header.Values("Origin")) > 1 {
		relayError(c, 403, "请从本机或局域网直连网关")
		return
	}
	key := relayKey(c.Request)
	if key == "" {
		relayError(c, 401, "请提供有效且唯一的员工 API Key")
		return
	}
	if _, err := authorize(key); err != nil {
		status, message := employeeKeyFailure(err)
		relayError(c, status, message)
		return
	}
	models := c.Request.URL.Query()["model"]
	if len(models) != 1 || !modelName(models[0]) {
		relayError(c, 400, "请在 MCP 地址中指定一个已授权的对话模型 model")
		return
	}
	if c.ContentType() != "application/json" {
		relayError(c, 415, "MCP 请求需要 application/json")
		return
	}
	if v := c.GetHeader("MCP-Protocol-Version"); v != "" && !imageMCPVersion(v) {
		relayError(c, 400, "不支持此 MCP 协议版本")
		return
	}
	reader := relayBodyReader{active: &a.largeBodyBytes}
	defer reader.release()
	body, ok := reader.readBody(c, id, a.relayBodyLimit(c.Request.URL.Path))
	if !ok {
		return
	}

	var req struct {
		JSONRPC, Method string
		ID, Params      json.RawMessage
	}
	rpcError := func(code int, message string) {
		c.JSON(200, gin.H{"jsonrpc": "2.0", "id": req.ID, "error": gin.H{"code": code, "message": message}})
	}
	if !json.Valid(body) {
		rpcError(-32700, "JSON 格式无效")
		return
	}
	if json.Unmarshal(body, &req) != nil || req.JSONRPC != "2.0" || req.Method == "" || !validImageMCPID(req.ID) {
		req.ID = nil
		rpcError(-32600, "JSON-RPC 请求无效")
		return
	}
	// Includes notifications/initialized. A notification must never cause
	// an unacknowledged, potentially billable tools/call.
	if req.ID == nil {
		c.Status(http.StatusAccepted)
		return
	}
	var result gin.H
	switch req.Method {
	case "initialize":
		var p struct{ ProtocolVersion string }
		if json.Unmarshal(req.Params, &p) != nil || p.ProtocolVersion == "" {
			rpcError(-32602, "缺少 MCP 协议版本")
			return
		}
		if !imageMCPVersion(p.ProtocolVersion) {
			p.ProtocolVersion = "2025-11-25"
		}
		result = gin.H{
			"protocolVersion": p.ProtocolVersion, "capabilities": gin.H{"tools": gin.H{}},
			"serverInfo":   gin.H{"name": "yw-gateway", "version": "1.0.0"},
			"instructions": "Generate and edit images using the authorized ChatGPT channel. For image requests, use the imagegen tool in the mcp__yw_gateway namespace and show the returned image. For edits, set num_last_images_to_include to the number of most recent images needed. Never write Base64 by hand. No separate OpenAI API key is needed.",
		}
	case "ping":
		result = gin.H{}
	case "tools/list":
		result = gin.H{"tools": []gin.H{imageMCPTool()}}
	case "tools/call":
		var p struct {
			Name      string
			Arguments json.RawMessage
			Meta      json.RawMessage `json:"_meta"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Name != "imagegen" {
			rpcError(-32602, "仅支持 imagegen 工具")
			return
		}
		data, edit, message := imageMCPBody(c, p.Arguments, p.Meta)
		if message != "" {
			rpcError(-32602, message)
			return
		}
		if int64(len(data)) > a.relayBodyLimit("/v1/images/generations") {
			rpcError(-32602, "图片请求过大，请压缩图片后重试")
			return
		}
		output, message := run(c, models[0], data, edit)
		result = imageMCPResult(output, message)
	default:
		rpcError(-32601, "不支持此 MCP 方法")
		return
	}
	// Preserve HTTP 429 and Retry-After on a rate-limited tool call.
	c.JSON(c.Writer.Status(), gin.H{"jsonrpc": "2.0", "id": req.ID, "result": result})
}

func imageMCPVersion(v string) bool {
	return v == "2025-03-26" || v == "2025-06-18" || v == "2025-11-25"
}

func validImageMCPID(raw json.RawMessage) bool {
	if raw == nil || raw[0] == '"' {
		return true
	}
	_, err := strconv.ParseInt(string(raw), 10, 64)
	return err == nil
}

func imageMCPTool() gin.H {
	return gin.H{
		"name":        "imagegen",
		"description": "用户要求生成或编辑图片时，调用此工具通过已授权的 YW Gateway 直接生成并返回图片。无需个人 OpenAI API Key。编辑用户提供的图片时，用 num_last_images_to_include 引用本轮最近的图片，禁止手写 Base64。新建图片只需提供 prompt。",
		"inputSchema": gin.H{
			"type": "object", "required": []string{"prompt"}, "additionalProperties": false,
			"properties": gin.H{
				"prompt": gin.H{"type": "string", "minLength": 1, "description": "图片描述或编辑要求"},
				"num_last_images_to_include": gin.H{"type": "integer", "minimum": 1, "maximum": 16,
					"description": "引用本轮最近的几张图片。只编辑最后一张时填 1。不能与 images 同时使用。"},
				"images": gin.H{"type": "array", "maxItems": 16, "items": gin.H{"type": "string"},
					"description": "仅供客户端直接传入已有的 Base64 图片数据网址。不接受文件路径或网络地址。不能与 num_last_images_to_include 同时使用。"},
				"transparent_background": gin.H{"type": "boolean", "description": "是否使用透明背景"},
			},
		},
	}
}

func imageMCPBody(c *gin.Context, raw, meta json.RawMessage) ([]byte, bool, string) {
	var args struct {
		Prompt      string
		Images      []string
		Count       json.RawMessage `json:"num_last_images_to_include"`
		Transparent bool            `json:"transparent_background"`
	}
	if !strictChatJSON(raw, &args) || strings.TrimSpace(args.Prompt) == "" || len(args.Images) > 16 {
		return nil, false, "请提供非空 prompt，编辑时可用 num_last_images_to_include 或 images（最多 16 张）"
	}
	req := gin.H{"model": "gpt-image-2", "prompt": args.Prompt, "quality": "auto", "size": "auto", "background": "opaque"}
	if args.Transparent {
		req["background"] = "transparent"
	}
	if args.Count != nil {
		var count int
		if args.Images != nil || json.Unmarshal(args.Count, &count) != nil || count < 1 || count > 16 {
			return nil, false, "num_last_images_to_include 需要 1 到 16 的整数，不能与 images 同时使用"
		}
		var md struct {
			ThreadID, SessionID string
			Turn                struct {
				Thread  string `json:"thread_id"`
				Session string `json:"session_id"`
				ID      string `json:"turn_id"`
			} `json:"x-codex-turn-metadata"`
		}
		if json.Unmarshal(meta, &md) != nil || strings.TrimSpace(md.Turn.Thread) == "" || strings.TrimSpace(md.Turn.ID) == "" ||
			len(md.Turn.Thread) > 256 || len(md.Turn.ID) > 256 ||
			(md.ThreadID != "" && md.ThreadID != md.Turn.Thread) ||
			(md.SessionID != "" && md.Turn.Session != "" && md.SessionID != md.Turn.Session) {
			return nil, false, "未能确认图片所属的 Codex 会话和轮次，请在当前会话重新附图"
		}
		c.Set("yw.imageRefs", imageRefRequest{Thread: md.Turn.Thread, Turn: md.Turn.ID, Count: count})
	} else if len(args.Images) > 0 {
		images := make([]gin.H, 0, len(args.Images))
		for _, image := range args.Images {
			if !inlineImage(image) {
				return nil, false, "images 仅支持内嵌的 Base64 图片（PNG、JPEG、WebP 或 GIF）"
			}
			images = append(images, gin.H{"image_url": image})
		}
		req["images"] = images
	}
	body, _ := json.Marshal(req)
	return body, args.Count != nil || len(args.Images) > 0, ""
}

func imageResult(data []byte) (string, string) {
	var res struct {
		Data [1]struct {
			B64 string `json:"b64_json"`
		}
	}
	if json.Unmarshal(data, &res) == nil {
		b64 := res.Data[0].B64
		return b64, imageMCPType(b64)
	}
	return "", ""
}

func validImageResult(data []byte) bool {
	_, mime := imageResult(data)
	return mime != ""
}

func imageMCPResult(data []byte, message string) gin.H {
	if message == "" {
		if b64, mime := imageResult(data); mime != "" {
			return gin.H{"content": []gin.H{
				{"type": "image", "mimeType": mime, "data": b64},
				{"type": "text", "text": "图片已生成。"},
			}}
		}
	}
	if message == "" {
		message = "上游未返回有效的图片"
	}
	return gin.H{"isError": true, "content": []gin.H{{"type": "text", "text": message}}}
}

// Detect the actual media type without keeping a second full-size decoded image.
func imageMCPType(b64 string) string {
	if len(b64)%4 != 0 || strings.ContainsAny(b64, "\r\n") {
		return ""
	}
	decoder := base64.NewDecoder(base64.StdEncoding, strings.NewReader(b64))
	var prefix [512]byte
	n, err := io.ReadFull(decoder, prefix[:])
	if err != nil && err != io.ErrUnexpectedEOF {
		return ""
	}
	if _, err := io.Copy(io.Discard, decoder); err != nil {
		return ""
	}
	mime := http.DetectContentType(prefix[:n])
	switch mime {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return mime
	}
	return ""
}
