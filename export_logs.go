package main

import (
	"bufio"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const exportLogLimit = 50_000

var errExportOverflow = errors.New("筛选结果超过 50,000 条，请缩小日期范围或增加筛选条件后再导出")

var logCSVHeader = []string{
	"调用时间（上海）", "请求 ID", "员工 ID", "员工", "部门", "密钥 ID", "密钥名称",
	"模型", "渠道 ID", "渠道", "认证方式", "上游模型", "状态", "HTTP 状态码",
	"输入 Token", "输出 Token", "总 Token", "结算金额（美元）", "预留金额（美元）", "是否估算", "耗时（毫秒）", "错误信息",
	"超额未扣（美元）", "按单价计算（美元）", "上游费用曾不确定", "核对结果", "核对时间（上海）",
}

// Labels are administrator controlled. Guard against accidental pasted credentials
// as well as formulas interpreted by spreadsheet readers (including fullwidth forms).
var exportCredential = regexp.MustCompile(`(?i)\b(?:bearer[ \t]+[a-z0-9._~+/=-]+|(?:sk-|adm_sc_)[a-z0-9_-]{12,})`)

func logCSVText(value string) string {
	if exportCredential.MatchString(value) {
		value = exportCredential.ReplaceAllString(value, "[已隐藏]")
	}
	for _, r := range value {
		if strings.ContainsRune("=+-@＝＋－＠\t\r\n", r) {
			return "'" + value
		}
		if !unicode.IsSpace(r) && !unicode.IsControl(r) && !unicode.Is(unicode.Cf, r) {
			break
		}
	}
	return value
}

// Keep every stored billionth of a dollar, even for amounts above 2^53.
func logCSVDollars(n int64) string {
	sign := ""
	if n < 0 {
		sign = "-"
		n = -n
	}
	return fmt.Sprintf("%s%d.%09d", sign, uint64(n)/scale, uint64(n)%scale)
}

func logCSVID(n uint64) string {
	if n == 0 {
		return ""
	}
	return strconv.FormatUint(n, 10)
}

func logCSVRow(r Call, loc *time.Location) []string {
	status, code, duration := "失败", strconv.Itoa(r.Status), strconv.FormatInt(r.DurationMs, 10)
	switch {
	case r.Status == 0:
		status, code, duration = "处理中", "", ""
	case r.Status >= 200 && r.Status < 300:
		status = "成功"
	}
	auth := ""
	switch r.AuthType {
	case "chatgpt":
		auth = "ChatGPT"
	case "api_key":
		auth = "API Key"
	}
	estimated := "否"
	if r.Estimated {
		estimated = "是"
	}
	uncertain := "否"
	if r.Uncertain {
		uncertain = "是"
	}
	result, stamp := "", ""
	if r.ReviewedAt != nil {
		result = reviewLabels[r.ReviewResult]
		stamp = r.ReviewedAt.In(loc).Format("2006-01-02 15:04:05")
	} else if r.Status != 0 && (r.Uncertain || r.Overage > 0) {
		result = "待核对"
	}
	return []string{
		r.CreatedAt.In(loc).Format("2006-01-02 15:04:05.000"), logCSVText(r.RequestID),
		logCSVID(r.EmployeeID), logCSVText(r.Employee), logCSVText(r.Department),
		logCSVID(r.KeyID), logCSVText(r.KeyName), logCSVText(r.Model), logCSVID(r.ChannelID),
		logCSVText(r.Channel), auth, logCSVText(r.UpstreamModel), status, code,
		strconv.FormatInt(r.InputTokens, 10), strconv.FormatInt(r.OutputTokens, 10),
		strconv.FormatInt(r.InputTokens+r.OutputTokens, 10), logCSVDollars(r.Amount), logCSVDollars(r.Held),
		estimated, duration, logCSVText(r.Error),
		logCSVDollars(r.Overage), logCSVDollars(r.Amount + r.Overage), uncertain, result, stamp,
	}
}

// One SELECT provides a single InnoDB snapshot. Stage outside the web root
// so exceeding the limit or failing a read never returns a truncated CSV.
func writeLogCSV(dst io.Writer, query *gorm.DB, loc *time.Location, limit int) error {
	rows, err := query.Order("created_at DESC, id DESC").Limit(limit + 1).Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	buf := bufio.NewWriterSize(dst, 64<<10)
	if _, err = buf.WriteString("\ufeff"); err != nil {
		return err
	}
	w := csv.NewWriter(buf)
	w.UseCRLF = true
	if err = w.Write(logCSVHeader); err != nil {
		return err
	}
	for n := 0; rows.Next(); n++ {
		if n >= limit {
			return errExportOverflow
		}
		var r Call
		if err = query.ScanRows(rows, &r); err != nil {
			return err
		}
		if err = w.Write(logCSVRow(r, loc)); err != nil {
			return err
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	w.Flush()
	if err = w.Error(); err != nil {
		return err
	}
	return buf.Flush()
}

func (a *App) exportLogs(c *gin.Context) {
	q := a.filteredCalls(c)
	if q == nil {
		return
	}
	f, err := os.CreateTemp(".private", "yw-usage-*.tmp")
	if err != nil {
		fail(c, 500, "无法创建导出文件，请检查本机目录权限和可用空间")
		return
	}
	defer os.Remove(f.Name())
	defer f.Close()
	err = writeLogCSV(f, q.WithContext(c.Request.Context()), a.loc, exportLogLimit)
	if errors.Is(err, errExportOverflow) {
		fail(c, 400, errExportOverflow.Error())
		return
	}
	size, seekErr := f.Seek(0, io.SeekCurrent)
	if err != nil || seekErr != nil {
		fail(c, 500, "导出失败，请检查数据库与可用空间后重试")
		return
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		fail(c, 500, "导出文件读取失败，请重试")
		return
	}
	filename := "yw-usage-" + time.Now().In(a.loc).Format("20060102-150405") + ".csv"
	c.DataFromReader(200, size, "text/csv; charset=utf-8", f, map[string]string{
		"Content-Disposition": `attachment; filename="` + filename + `"`,
	})
}
