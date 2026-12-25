<p align="center">
  <img src="frontend/public/mark.svg" width="64" height="64" alt="">
</p>
<h1 align="center">YW Gateway</h1>
<p align="center">部署在 Windows 上的团队 AI 模型网关</p>
<p align="center">
  <strong>简体中文</strong> · <a href="README.en.md">English</a>
</p>

YW Gateway 让团队通过同一个地址访问多个模型。管理员在网关配置上游账号、模型别名和预算。员工在现有客户端填入网关地址、模型别名和个人密钥即可使用，无需接触上游凭据。

- **模型路由**　支持 OpenAI 兼容接口、Anthropic Messages 和 ChatGPT 授权。可为同一别名配置多个 API Key 渠道，按优先级选择和故障切换。
- **权限与预算**　按员工或分组开放模型。同一员工的多把密钥共用额度和请求限制，员工可自行查询余量。
- **用量与诊断**　按员工、分组、模型或渠道核对费用，查看在途请求、首次输出耗时和失败原因，导出 CSV。

[快速开始](#快速开始) · [客户端配置](#客户端配置) · [使用手册](#使用手册) · [安全说明](SECURITY.md)

## 快速开始

### 1. 在 Windows 上启动

准备 Windows PowerShell 5.1、Git、Node.js 24、[项目指定的 Go 工具链](go.mod) 和 MySQL Server 8.0。MySQL 安装目录需包含 `mysqld.exe`、`mysql.exe` 和 `mysqldump.exe`。如果要接入 ChatGPT 授权渠道，还需在网关电脑上安装 Codex CLI。

在 PowerShell 中运行以下命令。首次构建会下载依赖、编译前端并将其嵌入网关程序。

```powershell
git clone https://github.com/showx/yw-gateway.git
Set-Location -LiteralPath .\yw-gateway
.\gateway.cmd build
.\gateway.cmd open
```

首次启动时，脚本根据 [config.example.yaml](config.example.yaml) 生成本机的 `config.yaml`。默认只有本机可访问网关（`27831`）和独立 MySQL 实例（`27832`）。打开[健康检查](http://127.0.0.1:27831/health)，确认 `status` 为 `ok`。

### 2. 配置一个模型并发放密钥

在网关电脑上进入[管理后台](http://127.0.0.1:27831/#dashboard)，为超级管理员 `admin` 设置密码，至少 12 个字符，最多 72 字节。首次设置只能在本机完成。以下以 OpenAI 兼容渠道为例。

1. **上游渠道** → **新增渠道**。填写渠道名称，选择「API Key」和「OpenAI 兼容」，输入服务商的 Base URL（例如 `https://api.openai.com/v1`）和上游密钥，启用渠道。
2. **模型管理** → **新增模型**。选择该渠道，填写上游模型 ID，将「模型名称」设为 `team-chat`，设置单价并启用模型。
3. **员工管理** → **新增员工**。填写员工姓名，在「个人渠道」勾选该渠道，设置额度，点击「创建并生成密钥」。完整密钥只显示一次，请私下交给本人。

> [!IMPORTANT]
> 员工额度为 `0` 表示不限额。模型某项单价为 `0` 时，该项用量不会消耗员工的美元额度。上游服务商仍可能收费。

### 3. 验证员工权限

在网关电脑上运行以下命令，按提示输入**员工密钥**。查询 `GET /v1/models` 只读取网关授权，不会向上游发送生成请求。

```powershell
$key = Read-Host '请输入员工密钥' -AsSecureString
try {
    $credential = [PSCredential]::new('employee', $key)
    $models = Invoke-RestMethod -Uri 'http://127.0.0.1:27831/v1/models' -Headers @{
        Authorization = 'Bearer ' + $credential.GetNetworkCredential().Password
    }
    $models.data | Select-Object -ExpandProperty id
} finally {
    $key.Dispose()
    Remove-Variable credential, key -ErrorAction SilentlyContinue
}
```

输出应包含 `team-chat`。要验证上游能否正常回复，可[发送一条测试消息](docs/zh-CN/api.md#发送测试消息)。如果列表为空，先确认渠道和模型均已启用，再检查[员工渠道权限](docs/zh-CN/administration.md#员工渠道权限)。

## 客户端配置

下表使用默认的本机地址。客户端协议需与上游渠道一致，网关不在 OpenAI 和 Anthropic 协议之间转换。

| 客户端 | Base URL | 配置要点 |
| --- | --- | --- |
| OpenAI 兼容客户端 | `http://127.0.0.1:27831/v1` | 使用员工密钥和模型别名，例如 `team-chat` |
| Codex | `http://127.0.0.1:27831/v1` | 在「员工管理 → 管理密钥」中[复制 Codex 配置](docs/zh-CN/codex.md#一键复制-codex-配置)，另填员工密钥 |
| Anthropic Messages 客户端 | `http://127.0.0.1:27831` | 适用于自动追加 `/v1/messages` 的客户端，需另配原生 Messages 渠道 |

**从其他电脑访问**时，先配置[局域网 HTTPS](docs/zh-CN/operations.md#可选的局域网-https)，再从「系统设置」复制局域网 API 地址。将末尾的 `/v1` 替换为 `/guide/` 即可查看员工接入教程，替换为 `/usage/` 可查询个人用量。请勿将网关或数据库直接暴露到公网。

## 使用手册

| 指南 | 常用操作 |
| --- | --- |
| [部署与员工管理](docs/zh-CN/administration.md) | [批量导入](docs/zh-CN/administration.md#按分组批量导入员工) · [分组与权限](docs/zh-CN/administration.md#分组与权限) · [限流与告警](docs/zh-CN/administration.md#请求限制与用量告警) |
| [ChatGPT 与 Codex](docs/zh-CN/codex.md) | [账号授权](docs/zh-CN/codex.md#chatgpt-浏览器授权) · [员工自助授权](docs/zh-CN/codex.md#员工自助授权) · [工具与生图](docs/zh-CN/codex.md#在员工电脑上使用-codex-工具) |
| [API 与请求诊断](docs/zh-CN/api.md) | [接口列表](docs/zh-CN/api.md#接口列表) · [用量对账](docs/zh-CN/api.md#用量统计和对账) · [排查慢请求](docs/zh-CN/api.md#排查慢请求) |
| [运行维护与计费](docs/zh-CN/operations.md) | [故障恢复](docs/zh-CN/operations.md#运行保障) · [计费规则](docs/zh-CN/operations.md#额度口径) · [启停与备份](docs/zh-CN/operations.md#启停备份与开发) |

[对话正文记录](docs/zh-CN/api.md#对话正文)默认关闭。转发请求时，上游仍会收到请求内容。请妥善保管 `.private/`、`config.yaml` 和备份，避免分享运行目录。

[贡献指南](CONTRIBUTING.md) · [安全与隐私](SECURITY.md) · [MIT 许可证](LICENSE)
