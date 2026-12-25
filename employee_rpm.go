package main

import (
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type employeeRPMError struct {
	limit, retryAfter int
}

func (e *employeeRPMError) Error() string {
	return fmt.Sprintf("员工每分钟请求数已达到上限（%d 次），请在 %d 秒后重试", e.limit, e.retryAfter)
}

func setLimitRetry(c *gin.Context, err error) {
	if e, ok := err.(*employeeRPMError); ok {
		c.Header("Retry-After", strconv.Itoa(e.retryAfter))
	} else if err == errChatGPTBusy {
		// Unlike an RPM window, an active request has no known end time.
		c.Header("Retry-After", "5")
	} else {
		return
	}
	c.Status(http.StatusTooManyRequests)
}

// Called under the employee row lock. idx_bill orders calls across all keys.
// Find the Nth newest admission so even a newly reduced limit gives the
// correct wait. A local 429 never gets a channel, an upstream 429 does.
// Pending and zero-usage calls also count, regardless of later settlement.
func (a *App) checkEmployeeRPM(tx *gorm.DB, e Employee, now time.Time) (*employeeRPMError, error) {
	limit := a.defaultRPM()
	if e.RPM != nil {
		limit = *e.RPM
	}
	if limit == 0 {
		return nil, nil
	}
	var boundary struct{ CreatedAt time.Time }
	q := tx.Model(&Call{}).Select("created_at").
		Where("employee_id = ? AND created_at > ? AND created_at <= ?", e.ID, now.Add(-time.Minute), now).
		Where("(status <> 429 OR channel_id <> 0)").
		Order("created_at DESC").Limit(1).Offset(limit - 1).Scan(&boundary)
	if q.Error != nil || q.RowsAffected == 0 {
		return nil, q.Error
	}
	wait := boundary.CreatedAt.Add(time.Minute).Sub(now)
	return &employeeRPMError{limit: limit, retryAfter: int((wait + time.Second - 1) / time.Second)}, nil
}
