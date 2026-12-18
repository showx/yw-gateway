package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/gin-gonic/gin"
)

func (a *App) channelModels(c *gin.Context) {
	id := idParam(c)
	if id == 0 {
		return
	}
	var ch Channel
	if !checked(c, a.db.First(&ch, id).Error) {
		return
	}
	if ch.AuthType == "chatgpt" {
		a.profileModels(c, ch)
		return
	}
	key, err := a.unseal(ch.Secret)
	if err != nil {
		fail(c, 500, "渠道密钥无法解密，请检查本地密钥文件")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", ch.BaseURL+"/models", nil)
	if err != nil {
		fail(c, 400, "请检查渠道地址")
		return
	}
	if ch.Protocol == "anthropic" {
		req.Header.Set("x-api-key", key)
		req.Header.Set("anthropic-version", "2023-06-01")
	} else {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	req.Header.Set("Accept", "application/json")
	r, err := a.client.Do(req)
	if err != nil {
		fail(c, 502, "无法连接到上游，请检查渠道地址和网络")
		return
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		fail(c, 502, fmt.Sprintf("上游返回 HTTP %d，请检查渠道凭证和地址，或手动填写模型 ID", r.StatusCode))
		return
	}
	var listing struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, (8<<20)+1))
	if err != nil || len(data) > 8<<20 || json.Unmarshal(data, &listing) != nil || listing.Data == nil {
		fail(c, 502, "上游没有返回兼容的模型列表，请手动填写模型 ID")
		return
	}
	names := make([]string, 0, len(listing.Data))
	for _, model := range listing.Data {
		if modelName(model.ID) && model.ID != key {
			names = append(names, model.ID)
		}
	}
	slices.Sort(names)
	c.JSON(200, gin.H{"models": slices.Compact(names)})
}
