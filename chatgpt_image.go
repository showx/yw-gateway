package main

import (
	"bytes"
	"context"
	"io"
	"time"

	"github.com/gin-gonic/gin"
)

// MCP serves clients that do not expose image_gen on a custom provider.
// Resolve the same authorized conversation alias as the client. Never switch
// to another account or purchase an image using an unrelated provider key.
func (a *App) runMCPImage(c *gin.Context, model string, body []byte, edit bool) ([]byte, string) {
	timing := newRequestTiming()
	p, err := a.authorize(relayKey(c.Request))
	if err != nil {
		_, message := employeeKeyFailure(err)
		return nil, message
	}
	p.Local = chatGPTDirect(c.Request, false)
	timing.AuthMS = timing.checkpoint(time.Now())
	path := "/images/generations"
	if edit {
		path = "/images/edits"
	}
	r := relayRequest{}
	if r.parse("/v1"+path, body) != nil || r.model != "gpt-image-2" || !modelName(model) {
		return nil, "无效的绘图请求"
	}
	timing.BodyMS = timing.checkpoint(time.Now())
	routes, err := a.routes(p, model)
	if err != nil {
		return nil, "读取模型配置失败"
	}
	routes = relayRoutes(routes, path)
	if len(routes) == 0 || routes[0].ChatProfile == "" || !chatGPTDirect(c.Request, routes[0].ChatLAN) {
		return nil, "当前模型没有可用的 ChatGPT 授权渠道，请核对员工可用的模型和接入地址"
	}
	route := routes[0]
	if value, present := c.Get("yw.imageRefs"); present {
		ref, ok := value.(imageRefRequest)
		if !ok || !edit {
			return nil, "图片引用无效"
		}
		body, ok = a.imageRefs.attach(p, route, ref, r.fields)
		if !ok {
			return nil, "未找到本轮的参考图，请重新附图并说明编辑要求"
		}
		if int64(len(body)) > a.relayBodyLimit("/v1/images/edits") {
			return nil, "图片请求超过大小上限，请压缩参考图后重试"
		}
		r.maxInput = int64(len(body)) + 32
	}
	r.fields = nil
	// Keep the employee-visible alias and price, and record the actual image
	// model in the call details. Recheck the original grant before doing so.
	timing.RouteMS = timing.checkpoint(time.Now())
	id := c.Writer.Header().Get("X-Request-Id")
	finish, _, err := a.reserve(p, routes[:1], r.maxInput, r.maxOutput, id)
	if err != nil {
		setLimitRetry(c, err)
		return nil, err.Error()
	}
	timing.ReserveMS = timing.checkpoint(time.Now())
	// The actual image model differs from the authorized pricing alias.
	read, write := cachePrices(route.UpstreamModel, route.InputPrice, route.CacheReadPrice, route.CacheWritePrice)
	route.CacheReadPrice, route.CacheWritePrice = &read, &write
	route.UpstreamModel = r.model
	u := Usage{Route: route, Status: 502, Error: "图片请求中断", timing: timing}
	defer func() {
		timing.complete(time.Now())
		timing.Probe = a.network.near(timing.started)
		finish(u)
		a.observeProfileUsage(u)
	}()
	defer a.trackRequest(timing, id, p.EmployeeName, route.Name, "default")()
	a.network.onRequest()
	ctx, cancel := context.WithTimeout(c.Request.Context(), time.Duration(timing.TimeoutSeconds)*time.Second)
	defer cancel()
	return r.codexImage(ctx, route, body, &u, a.codexRequest)
}

func (r *relayRequest) codexImage(ctx context.Context, route Route, body []byte, u *Usage, send codexSender) ([]byte, string) {
	resp, err := requestCodex(ctx, route, r.path, body, u, send)
	if err != nil {
		return nil, u.Error
	}
	defer resp.Body.Close()
	const limit = 64 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	var meter relayMeter
	defer meter.settle(r, u)
	if err != nil || len(data) > limit || !meter.observe(bytes.TrimSpace(data), route, false) || !validImageResult(data) {
		if err == nil || !u.transportFailure(ctx, err) {
			u.Status, u.Error = 502, "ChatGPT 未返回有效的图片结果"
		}
		return nil, u.Error
	}
	u.timing.output(time.Now())
	return data, ""
}
