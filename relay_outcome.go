package main

import (
	"context"
	"errors"
	"net"
	"net/http"

	"github.com/gin-gonic/gin"
)

// Keep the HTTP response already committed to the wire separate from the
// final outcome. Neither a successful write nor token usage proves receipt.
func (u *Usage) end(reason string) {
	if u.timing != nil {
		u.timing.EndReason = reason
	}
}

func (m *relayMeter) recordEnd(u *Usage) {
	if m.incomplete {
		u.end("incomplete")
	} else {
		u.end("completed")
	}
}

func (u *Usage) writeFailed() {
	u.Status, u.Error = 499, "向客户端写入响应失败"
	u.end("client_write_failed")
}

// Only the inbound request's cancellation proves that the downstream
// connection was lost. A canceled upstream alone is not a client error.
func (u *Usage) transportFailure(ctx context.Context, err error) bool {
	var timeout net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded) || ctx.Err() == context.DeadlineExceeded:
		u.Status, u.Error = 504, "等待上游响应超时"
		u.end("upstream_timeout")
	case ctx.Err() == context.Canceled:
		u.Status = 499
		if u.timing != nil && u.timing.FirstOutputMS != nil {
			u.Error = "网关观察到模型输出后，客户端连接中断"
			u.end("client_after_output")
		} else {
			u.Error = "客户端连接中断，网关尚未观察到模型输出"
			u.end("client_before_output")
		}
	case errors.As(err, &timeout) && timeout.Timeout():
		u.Status, u.Error = 504, "上游网络请求超时"
		u.end("upstream_timeout")
	default:
		return false
	}
	return true
}

// Gin's Flush does not return errors. Where supported, ask the underlying
// net/http writer to flush the bytes already written through Gin.
func flushRelay(w gin.ResponseWriter) error {
	if wrapper, ok := w.(interface{ Unwrap() http.ResponseWriter }); ok {
		err := http.NewResponseController(wrapper.Unwrap()).Flush()
		if !errors.Is(err, http.ErrNotSupported) {
			return err
		}
	}
	w.Flush()
	return nil
}

func writeRelayJSON(c *gin.Context, data []byte, u *Usage) bool {
	c.Header("Content-Type", "application/json; charset=utf-8")
	c.Status(u.Status)
	if _, err := c.Writer.Write(data); err != nil || flushRelay(c.Writer) != nil {
		u.writeFailed()
		return false
	}
	return true
}
