<p align="center">
  <img src="frontend/public/mark.svg" width="64" height="64" alt="">
</p>
<h1 align="center">YW Gateway</h1>
<p align="center">A Windows-hosted AI gateway for teams</p>
<p align="center">
  <a href="README.md">简体中文</a> · <strong>English</strong>
</p>

YW Gateway gives a team one endpoint for multiple AI models. Administrators manage provider accounts, model aliases and budgets on a Windows host. Employees use a gateway URL, an alias and a personal key in their existing clients. Provider credentials stay on the gateway.

- **Routing** — Connect OpenAI-compatible APIs, native Anthropic Messages and authorized ChatGPT accounts. Set priorities and failover across API key channels that share a model alias.
- **Access and spending** — Grant access to individuals or teams. Each employee’s keys share a budget and request limits. Employees can check their own usage.
- **Diagnostics** — Review costs by employee, team, model or channel. Inspect active requests, time to first output and errors, or export records to CSV.

[Quick start](#quick-start) · [Client configuration](#client-configuration) · [Guides](#guides) · [Security (Chinese)](SECURITY.md)

## Quick start

### 1. Start the gateway on Windows

Install Windows PowerShell 5.1, Git, Node.js 24, the [Go toolchain specified by the project](go.mod) and MySQL Server 8.0. The MySQL installation must include `mysqld.exe`, `mysql.exe` and `mysqldump.exe`. To connect a ChatGPT account, install the Codex CLI on the gateway host as well.

Run the following commands in PowerShell. The build downloads dependencies, compiles the web interface and embeds it in the gateway executable.

```powershell
git clone https://github.com/showx/yw-gateway.git
Set-Location -LiteralPath .\yw-gateway
.\gateway.cmd build
.\gateway.cmd open
```

On first launch, the script creates `config.yaml` from [config.example.yaml](config.example.yaml). The gateway (port `27831`) and its dedicated MySQL instance (port `27832`) listen on loopback by default. Open the [health endpoint](http://127.0.0.1:27831/health) and check that `status` is `ok`.

### 2. Add a model and issue a key

Open the [admin console](http://127.0.0.1:27831/#dashboard) on the gateway host and set a password for the super administrator, `admin`. Use at least 12 characters and at most 72 bytes. Initial setup requires local access. The console uses Chinese labels. This example connects an OpenAI-compatible provider.

1. **Add a channel** (上游渠道 → 新增渠道). Name the channel. Select **API Key** and **OpenAI 兼容**. Enter the provider’s base URL, such as `https://api.openai.com/v1`, and its API key. Enable the channel.
2. **Add a model** (模型管理 → 新增模型). Choose the channel, enter the provider’s model ID and set the client-facing name to `team-chat`. Enter the token prices and enable the model.
3. **Add an employee** (员工管理 → 新增员工). Enter the employee’s name, select the channel under **个人渠道**, set a budget and choose **创建并生成密钥**. The full key appears once. Deliver it privately to the employee.

> [!IMPORTANT]
> A budget of `0` means unlimited spending. A token price of `0` means that component does not count against the employee’s dollar budget. The provider may still charge for it.

### 3. Verify access

Run this on the gateway host and enter the **employee key** when prompted. The gateway answers `GET /v1/models` from its access rules without sending a generation request to the provider.

```powershell
$key = Read-Host 'Enter the employee key' -AsSecureString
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

The output should include `team-chat`. To verify the upstream connection, [send a test message](docs/en/api.md#send-a-test-message). If the list is empty, check that the channel and model are both enabled, then review the employee’s [channel access](docs/en/administration.md#channel-access).

## Client configuration

These defaults apply on the gateway host. Match the client protocol to the upstream channel. The gateway does not translate between OpenAI and Anthropic formats.

| Client | Base URL | Settings |
| --- | --- | --- |
| OpenAI-compatible client | `http://127.0.0.1:27831/v1` | Use the employee key and a model alias such as `team-chat`. |
| Codex | `http://127.0.0.1:27831/v1` | [Copy the Codex configuration](docs/en/codex.md#codex-configuration) under 员工管理 → 管理密钥 and supply the employee key separately. |
| Anthropic Messages client | `http://127.0.0.1:27831` | For clients that append `/v1/messages`. Configure a native Messages channel first. |

**For other computers**, configure [LAN HTTPS](docs/en/operations.md#lan-https), then copy the LAN API URL from system settings (系统设置). Replace the trailing `/v1` with `/guide/` for setup instructions or `/usage/` for personal usage. Keep the gateway and database off the public internet.

## Guides

| Guide | Common tasks |
| --- | --- |
| [Setup and user management](docs/en/administration.md) | [Import employees](docs/en/administration.md#import-employees) · [Manage roles](docs/en/administration.md#teams-and-roles) · [Set limits](docs/en/administration.md#rate-limits-and-alerts) |
| [ChatGPT and Codex](docs/en/codex.md) | [Connect an account](docs/en/codex.md#connect-a-chatgpt-account) · [Employee authorization](docs/en/codex.md#employee-authorization) · [Tools and images](docs/en/codex.md#use-codex-tools-on-the-employee-computer) |
| [API and diagnostics](docs/en/api.md) | [Endpoints](docs/en/api.md#endpoints) · [Reconcile usage](docs/en/api.md#usage-and-reconciliation) · [Investigate latency](docs/en/api.md#investigate-slow-requests) |
| [Operations and billing](docs/en/operations.md) | [Recovery](docs/en/operations.md#service-health) · [Billing rules](docs/en/operations.md#budgets-and-billing) · [Commands and backups](docs/en/operations.md#commands-and-backups) |

[Conversation transcripts](docs/en/api.md#conversation-transcripts) are off by default. Upstream providers still receive the requests routed to them. Protect `.private/`, `config.yaml` and backups. Keep the installation directory private.

[Contributing (Chinese)](CONTRIBUTING.md) · [Security and privacy (Chinese)](SECURITY.md) · [MIT license](LICENSE)
