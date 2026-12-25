package main

import (
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"sync/atomic"

	"github.com/gin-gonic/gin"
)

const (
	defaultBodyMiB  = 16
	maxResponsesMiB = 512
)

func (a *App) relayBodyLimit(path string) int64 {
	switch path {
	case "/v1/responses", "/v1/responses/compact", "/v1/alpha/search", "/v1/images/edits", "/v1/images/generations", "/v1/mcp":
		return int64(a.responsesBodyLimit().MaxMiB) << 20
	}
	return defaultBodyMiB << 20
}

// Billing's per-employee concurrency check happens after JSON parsing. Account
// for large bodies before buffering them and keep the reservation through the
// entire relay, including any copies held by the upstream client.
type relayBodyReader struct {
	src      io.Reader
	active   *atomic.Int64
	received int64
	held     int64
}

var errLargeBodyBusy = errors.New("网关正在处理其他大请求，请稍后重试")

func (r *relayBodyReader) reserve(size int64) bool {
	if size <= defaultBodyMiB<<20 || size <= r.held {
		return true
	}
	delta := size - r.held
	for {
		used := r.active.Load()
		if used+delta > maxResponsesMiB<<20 {
			return false
		}
		if r.active.CompareAndSwap(used, used+delta) {
			r.held = size
			return true
		}
	}
}

func (r *relayBodyReader) release() {
	if r.held != 0 {
		r.active.Add(-r.held)
		r.held = 0
	}
}

func (r *relayBodyReader) Read(p []byte) (int, error) {
	n, err := r.src.Read(p)
	r.received += int64(n)
	// Chunked requests have no declared length. Charge as they arrive.
	if (err == nil || err == io.EOF) && !r.reserve(r.received) {
		return 0, errLargeBodyBusy
	}
	return n, err
}

func (r *relayBodyReader) readBody(c *gin.Context, id string, limit int64) ([]byte, bool) {
	req := c.Request
	var body []byte
	var err error
	switch {
	case req.ContentLength > limit:
		err = &http.MaxBytesError{Limit: limit}
	case !r.reserve(req.ContentLength):
		err = errLargeBodyBusy
	default:
		r.src = http.MaxBytesReader(c.Writer, req.Body, limit)
		body, err = io.ReadAll(r)
	}
	var tooLarge *http.MaxBytesError
	switch {
	case err == nil:
		if len(body) > defaultBodyMiB<<20 {
			log.Printf("relay large request_id=%s path=%s body_bytes=%d", id, c.FullPath(), len(body))
		}
		return body, true
	case errors.As(err, &tooLarge):
		log.Printf("relay 413 request_id=%s path=%s content_length=%d limit_bytes=%d", id, c.FullPath(), req.ContentLength, limit)
		size := ""
		if req.ContentLength > limit {
			size = fmt.Sprintf("，本次请求 %d 字节", req.ContentLength)
		}
		relayError(c, 413, fmt.Sprintf("请求体超出大小限制（网关上限 %d MiB%s），请减少附件或新建会话后重试", limit>>20, size))
	case errors.Is(err, errLargeBodyBusy):
		relayError(c, 429, err.Error())
	default:
		relayError(c, 400, "请求体读取失败")
	}
	return nil, false
}
