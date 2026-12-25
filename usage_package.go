package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	_ "embed"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

//go:embed scripts/usage-client.ps1
var usageClientScript string

type usageCertificateStatus struct {
	Expires time.Time `json:"expires"`
	Legacy  bool      `json:"legacy"`
}

func (a *App) setUsageCertificate(cfg *tls.Config, ca []byte) {
	a.usageCA = ca
	leaf := cfg.Certificates[0].Leaf
	a.usageCert = &usageCertificateStatus{Expires: leaf.NotAfter, Legacy: leaf.Subject.CommonName != ""}
}

func (a *App) listenUsage(dir string) (net.Listener, error) {
	cfg, ca := a.sharedTLS, a.usageCA
	if cfg == nil {
		if a.cfg.LANTLS {
			return nil, fmt.Errorf("未加载可供独立端口复用的证书")
		}
		var err error
		cfg, ca, err = usageTLSConfig(dir, a.cfg.LAN, time.Now())
		if err != nil {
			return nil, err
		}
	}
	addr := net.JoinHostPort(a.cfg.LAN, strconv.Itoa(a.cfg.UsagePort))
	l, err := net.Listen("tcp4", addr)
	if err != nil {
		return nil, err
	}
	a.setUsageCertificate(cfg, ca)
	a.usageURL = "https://" + l.Addr().String() + "/v1/usage/me"
	return tls.NewListener(l, cfg), nil
}

func (a *App) codexUsageURL() string {
	if strings.HasPrefix(a.lanBase, "https://") {
		return a.lanBase + "/usage/me"
	}
	if a.usageURL != "" {
		return a.usageURL
	}
	if a.lanBase == "" {
		return a.apiBase() + "/usage/me"
	}
	return ""
}

// Preserve the selected LAN protocol in links, example configurations and
// downloads. Codex requires HTTPS for non-loopback usage requests.
func (a *App) lanEndpoints(r *http.Request) (base, usage string) {
	base, usage = a.lanBase, a.codexUsageURL()
	if a.cfg.LANHTTPCompat && r.TLS == nil && base == "https://"+r.Host+"/v1" {
		base = "http://" + strings.TrimPrefix(base, "https://")
		if a.usageURL != "" {
			usage = a.usageURL
		}
	}
	return base, usage
}

func (a *App) usagePackage(c *gin.Context) {
	base, endpoint := a.lanEndpoints(c.Request)
	if len(a.usageCA) == 0 || endpoint == "" || base == "" {
		fail(c, 404, "未启用带有网关证书的 Codex 余量服务")
		return
	}
	archive, err := buildUsagePackage(base, endpoint, a.usageCA)
	if err != nil {
		fail(c, 500, "无法生成余量配置包")
		return
	}
	c.Header("Content-Disposition", `attachment; filename="YW-Codex-Usage.zip"`)
	c.Header("Cache-Control", "no-store")
	c.Data(200, "application/zip", archive)
}

func buildUsagePackage(base, endpoint string, ca []byte) ([]byte, error) {
	fingerprint := fmt.Sprintf("%X", sha256.Sum256(ca))
	ps := strings.NewReplacer("__YW_BASE_URL__", base, "__YW_USAGE_URL__", endpoint, "__YW_CA_SHA256__", fingerprint).Replace(usageClientScript)
	ps = "\ufeff" + strings.ReplaceAll(strings.ReplaceAll(strings.TrimPrefix(ps, "\ufeff"), "\r\n", "\n"), "\n", "\r\n")
	// Use the same process-only RemoteSigned policy as gateway.cmd on stock
	// Windows. Respect explicitly configured enterprise and local policies.
	launcher := strings.ReplaceAll(`@echo off
setlocal DisableDelayedExpansion
set "ps=%SystemRoot%\System32\WindowsPowerShell\v1.0\powershell.exe"
set "PSModulePath=%SystemRoot%\System32\WindowsPowerShell\v1.0\Modules"
set "policy="
"%ps%" -NoProfile -NonInteractive -Command "$ErrorActionPreference='Stop'; if (@(Get-ExecutionPolicy -List | Where-Object { $_.ExecutionPolicy -ne 'Undefined' }).Count -eq 0) { exit 10 }"
if "%errorlevel%"=="10" set "policy=-ExecutionPolicy RemoteSigned"
"%ps%" -NoLogo -NoProfile %policy% -File "%~dp0usage-client.ps1"
set "rc=%errorlevel%"
pause
exit /b %rc%
`, "\n", "\r\n")
	help := fmt.Sprintf(`YW Gateway 员工月度余量
适用的聊天地址为 %s
余量地址为 %s
公开证书文件 SHA-256 为 %s

仅使用管理员交付的原始文件。配置包不包含员工密钥。
请完全退出 Codex，解压整个压缩包，在员工电脑上双击“配置余量.cmd”并核对提示。
只有你确认后才会写入。脚本检查当前服务商和地址，保留现有密钥，修改前备份 config.toml。
随附的公开证书只用于 Codex，在当前用户设置 CODEX_CA_CERTIFICATE，影响该用户启动的 Codex 连接。
不会修改 Windows 系统证书库。没有显式配置 PowerShell 策略时，仅本次脚本进程使用 RemoteSigned。
若有企业证书配置或执行策略限制，请联系管理员。不要关闭证书检查。
完成后重启 Codex。若 CC Switch 覆盖配置，请在对应服务商的原有段内同步下方一行。
usage_url = "%s"

手动安装时，先退出 Codex 和 CC Switch，备份 config.toml，并核对压缩包来源和公开证书指纹。
将 usage-ca.pem 复制为 Codex 配置目录下的 yw-usage-ca.pem。在 Windows 当前用户环境变量中新建
CODEX_CA_CERTIFICATE，值填写该文件的完整路径。若已有证书设置请先联系管理员，不要覆盖。
仅在与上述聊天地址一致的当前服务商配置段中添加上方 usage_url，保留原有地址和密钥。

支持该协议的客户端可查询本月美元用量，含进行中的预留。月额度未设时可能不显示进度条。
如界面未展示，或要查看日、周和累计限额，请在可信内网使用 %s/usage/
HTTP 查询页不加密员工密钥，优先使用公司配置的 HTTPS。
如需撤销，退出 Codex，删去本次新增的 usage_url 行，或在核对后恢复配置备份。
仅在用户环境变量 CODEX_CA_CERTIFICATE 仍指向本次新增的 yw-usage-ca.pem 时移除该变量。
不要删除或替换原有的其他证书配置。重新启动 Codex。
`, base, endpoint, fingerprint, endpoint, strings.TrimSuffix(base, "/v1"))
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	for _, f := range []struct {
		name string
		data []byte
	}{
		{"README.txt", []byte("\ufeff" + strings.ReplaceAll(help, "\n", "\r\n"))},
		{"usage-ca.pem", ca}, {"usage-client.ps1", []byte(ps)}, {"配置余量.cmd", []byte(launcher)},
	} {
		w, err := z.Create(f.name)
		if err != nil {
			return nil, err
		}
		if _, err = w.Write(f.data); err != nil {
			return nil, err
		}
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
