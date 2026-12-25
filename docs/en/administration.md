# Setup and user management

**English** · [简体中文](../zh-CN/administration.md) · [YW Gateway](../../README.en.md)

[Build](#build-from-source) · [First setup](#first-setup) · [Import](#import-employees) · [Employee setup](#employee-setup-page) · [Access](#channel-access) · [Roles](#teams-and-roles) · [Usage](#employee-usage) · [Limits](#rate-limits-and-alerts)

## Build from source

On the Windows host, install Git, Windows PowerShell 5.1, Go, Node.js 24 and MySQL Server 8.0. Check [go.mod](../../go.mod) and the [CI workflow](../../.github/workflows/ci.yml) for the build toolchain. The startup scripts manage a dedicated MySQL process without Docker. They expect `mysqld.exe`, `mysql.exe` and `mysqldump.exe` in `%ProgramFiles%\MySQL\MySQL Server 8.0\bin`.

Run these commands in PowerShell. The build downloads dependencies and embeds the web interface in the Windows executable.

```powershell
git clone https://github.com/showx/yw-gateway.git
Set-Location -LiteralPath .\yw-gateway
.\gateway.cmd build
.\gateway.cmd open
```

On a fresh installation, the first launch copies [config.example.yaml](../../config.example.yaml) to `config.yaml`. If port `27831` is already in use, make the copy yourself and change `port` before running `.\gateway.cmd open`.

By default, the [console](http://127.0.0.1:27831/#dashboard), setup guide and API share port `27831` on the loopback interface. MySQL listens on `127.0.0.1:27832`. Set the super administrator password locally before [enabling LAN access](api.md#client-configuration). The console links below use the default address.

> **Keep the installation directory private.** Exclude `config.yaml`, `.private/`, logs, backups and build artifacts from source control. Never distribute a copy of a live installation. See the [security guide](../../SECURITY.md) (Chinese).

## First setup

1. **Secure the console.** Open the [home page](http://127.0.0.1:27831/) and select **进入后台** to enter the [console](http://127.0.0.1:27831/#dashboard). The fixed super administrator account, `admin`, has no default password. Set one immediately on the gateway host. Use at least 12 characters and at most 72 bytes. After you enable LAN access, you can sign in from other computers with the same password. For subsequent starts, double-click [启动.cmd](../../启动.cmd).
2. **Add a channel for each upstream account.** In [上游渠道](http://127.0.0.1:27831/#channels), select **新增渠道** and name the channel. For **ChatGPT 授权**, sign in on the gateway host. For **API Key**, choose the OpenAI-compatible or native Anthropic Messages protocol and enter the provider key and base URL. Include the API prefix, such as `https://api.openai.com/v1` or `https://api.anthropic.com/v1`. Re-enter the key whenever you change the URL or protocol.
3. **Publish a model.** In [模型管理](http://127.0.0.1:27831/#models), select the channel, then choose **获取上游模型** or enter the upstream model ID manually. Choose an alias for employees to use. Enter the provider's input and output prices in USD per million tokens. Leave cache read and write prices blank to use the calculated rates, then check the saved prices in the list. **A zero price leaves that component out of the employee’s charge.** The provider may still bill for it.
4. **Issue an employee key.** In [员工管理](http://127.0.0.1:27831/#employees), enter a name and spending limits. A limit of `0` means unlimited. Choose a [team](#teams-and-roles) or leave the employee unassigned (**未分组**). Select personal channels under **个人渠道** or leave the selection empty to inherit the team's ChatGPT models. Select **创建并生成密钥** and deliver the key privately. The full key appears only once. Keep upstream keys and the administrator password private.
5. **Check usage.** The [dashboard](http://127.0.0.1:27831/#dashboard) shows today's usage and employee rankings in Shanghai time. Change the reporting period or select **重置** to return to today. Select **明细** on a row to review the [request log](http://127.0.0.1:27831/#logs) and export a CSV. By default, the log contains usage, identifiers, status and diagnostic summaries. Only the super administrator can enable or read [conversation transcripts](api.md#conversation-transcripts).

### Routing and failover

Multiple API key channels can serve the same protocol and model alias. The gateway never fails over to another ChatGPT account. Higher priority numbers take precedence within each access type. Some connection errors and HTTP 401, 403, 404, 429 or 5xx responses can trigger failover. The gateway stops retrying once output begins. Configure a fallback only if that provider may receive the request content.

### Lost keys and departures

An employee can have multiple keys. All share the same access and usage totals. Disable or revoke a lost key immediately, or choose **立即停用** when replacing it. When someone leaves, disable the employee record to block new requests across all keys. Accepted requests may still finish, and historical records remain available.

## Import employees

The super administrator can add up to 200 employees to one existing team per batch.

1. Select **导入员工** on a team in [分组与权限](http://127.0.0.1:27831/#teams), or choose **批量导入** in [员工管理](http://127.0.0.1:27831/#employees) and select the team.
2. Paste an Excel column, one name per line or a list separated by `、`. You can also upload a UTF-8 TXT, CSV or TSV file. For tables with multiple columns, include the header `姓名` or `员工姓名`. The importer reads only that column, so other columns cannot set team membership or budgets.
3. Review the names, available models, key expiration and individual budgets. The importer trims surrounding whitespace and ignores differences in English letter case. It creates each new name once and skips existing employees across all teams, including unassigned and disabled employees. Existing assignments, permissions and keys stay intact. Append an employee ID to distinguish people who share a name.
4. Select **生成 N 把 Key**. Each new employee starts enabled, inherits the team's ChatGPT permissions and has separate usage totals. By default, budgets are unlimited and keys never expire. If the team has no models, assign an account in **分组与权限** and enable its models before anyone makes a request.
5. Deliver each key privately or select **导出 Key 明细 CSV** to save the new employees' names, teams and keys. Closing the results hides the full keys permanently. If the connection drops, refresh the employee list first. For anyone created without a saved key, use **管理密钥** to issue a replacement and immediately disable the old key.

> **The exported CSV contains plaintext keys.** Never send the file to the group. After distribution, restrict access to the file or securely delete it.

## Employee setup page

The [local home page](http://127.0.0.1:27831/) and the LAN root path `/` offer the guide (**进入文档说明**) and console (**进入后台**). After enabling LAN access, open the guide and choose **复制接入页链接** next to **使用教程**. Share the LAN URL ending in `/guide/` with employees.

Send each employee their key and model alias privately. The guide provides configuration instructions for CC Switch, manual Codex setup and other clients. Anyone with access can read it without a key. Configuration snippets generated on this page omit the key. Employees can check their own usage at `/usage/`.

### Optional Windows downloads

The guide serves only files listed in [guide.go](../../guide.go) and present in `downloads/`. This directory is separate from the build and excluded from version control. Anyone with access to the guide can download these files. Verify each installer's source, version and distribution terms. Exclude personal settings and credentials.

1. Follow the file list in [prepare-guide.ps1](../../scripts/prepare-guide.ps1). Place the tools in `../output/` relative to the repository root.
2. Place the ChatGPT desktop and CC Switch installers in `../output/Codex-Windows-x64/`. If this directory is missing, the script accepts a single legacy directory ending in `-Codex-Windows-x64`.
3. From the repository root, run the preparation script.

```powershell
.\scripts\prepare-guide.ps1
```

The script keeps existing downloads when a source file is missing. To withdraw a download, move it out of `downloads/`. Refresh the guide to see file changes without restarting the gateway. When renaming or upgrading an installer, update the script, the download allowlist and [guide.ts](../../frontend/src/guide.ts) together.

Online installation, desktop updates and provider sign-in require internet access. Networks with direct access can skip Clash. The script verifies the Clash installer against the [published SHA-256 checksum](https://github.com/clash-verge-rev/clash-verge-rev/releases/tag/v2.6.0). Update the checksum when upgrading. Obtain proxy settings separately from IT and connect directly to the gateway's LAN address.

## Channel access

All keys belonging to an employee share the same permissions. Each personal channel grants access to every model enabled on it now or in the future.

| Personal channel selection | Effective access |
| --- | --- |
| None | The team's ChatGPT models, if assigned |
| API key channels only | Those channels plus the team's ChatGPT models |
| Any ChatGPT account | Personal channels only, even if that account becomes disabled or disconnected |

For the same protocol and alias, a personal channel takes precedence over a team channel. Within either category, channel priority determines the order. Remove references to deleted channels before saving changes. Clearing all personal channels may restore team access. To suspend all requests, disable the employee.

Employees with legacy model permissions do not inherit team access automatically. Their ChatGPT access remains local to the gateway host. In **员工管理 → 编辑**, select **改用分组授权**, confirm and save. Existing keys remain valid. Use an employee key with `GET /v1/models` to check available aliases.

## Teams and roles

### Assign members and models

1. In [分组与权限](http://127.0.0.1:27831/#teams), select **新建分组** or **编辑分组** and choose the members. Each employee belongs to at most one team. To move someone, select a different team under **员工管理 → 编辑**. Select **未分组** to remove them.
2. Under **共享 ChatGPT 账号**, select one or more channels. Existing teams start with no assigned accounts. An account dedicated to one employee cannot be shared. Both the channel and the model must be enabled.
3. By default, members inherit all current and future enabled models on shared accounts. Select **仅开放指定模型** to restrict access by alias. Review which members inherit access, then save. Personal channels remain unchanged. Membership removals, account removals and tighter model restrictions apply to new requests immediately.

### Choose a role

| Role | Reporting scope | Individual requests | Gateway settings and transcripts |
| --- | --- | --- | --- |
| Super administrator (超级管理员) | All employees, including unassigned employees | View and export | Manage settings and transcript capture, read saved transcripts |
| Reporting administrator (管理员) | Read-only usage and costs across all current and future teams | No access | No access |
| Team lead (组长) | Assigned teams, with optional cost access | Optional access to time, model, token count, status, duration and authorized costs | No access |

In [分组与权限](http://127.0.0.1:27831/#teams), the super administrator can create a reporting administrator with **新增管理员**. For a team lead, go to **组长与管理员 → 新增组长**, select the teams and grant **查看费用** and **查看调用明细** independently. The login name `admin` is reserved. Existing team leads retain their permissions after an upgrade.

Send the login URL, username and temporary password privately. The password appears once and expires after 24 hours. On first sign-in, the user must change it and sign in again. Passwords require at least 12 characters and at most 72 bytes. The first session expires no later than the temporary password. Permission changes, role changes, account deactivation, password resets and password changes revoke existing sessions.

### Sign-in and session lifetime

Everyone signs in through **进入后台**. The super administrator opens the console. Team leads and reporting administrators open the team workspace. Existing `/team/` bookmarks still work and redirect signed-out users to the shared login page. Use [LAN HTTPS](operations.md#lan-https) because HTTP sends credentials in plaintext.

In [系统设置](http://127.0.0.1:27831/#settings), the super administrator can set **登录有效期** to 1–720 whole hours. The default is 168 hours (7 days). Changes apply to new sign-ins and appear in the [audit log](http://127.0.0.1:27831/#audit?action=session_lifetime). Sessions expire at a fixed time after sign-in. Refreshing the page, using the console, restarting or updating the gateway does not extend the session.

After upgrading from a version that stored sessions in memory, sign in once. The same browser can resume a valid session with its cookie at the same address and protocol. Loopback and LAN addresses require separate sign-ins, as do HTTP and HTTPS. Sign out before switching accounts or leaving a shared computer.

### Review reports and remove teams

Select a team and period in the team workspace. Under **成员用量**, search by name, team or ID. Reporting administrators can compare active users, requests, success rates, tokens and costs under **各组用量**. Select **查看组员** to inspect a team.

Reports cover current members from their latest join date. Removing someone immediately revokes access to their data through the team API. Open reports reflect the change on refresh. Rejoining starts a new reporting period. The super administrator retains access to earlier usage and unassigned employees.

To delete a team, remove every member and unlink all team leads first. Disabled leads can have an empty team list. Reporting administrators have automatic cross-team access and do not prevent deletion.

## Employee usage

In [员工流量管理](http://127.0.0.1:27831/#traffic), select today, this week, this month or all time. Each row combines requests, input and output tokens, charges and limits across the employee's keys. Totals include all matching employees, even those with no requests. Select **调用明细** to inspect that employee's requests for the period.

Use **调整额度** to set daily, weekly, monthly and lifetime limits in USD. A value of `0` removes a limit. Changing a limit preserves prior spending. A warning appears when usage reaches 80% of any limit. If ordinary input, cache reads, cache writes and output all cost zero, tokens still count and the budget stays unchanged. Set rates in [模型管理](http://127.0.0.1:27831/#models).

### Bulk changes

As super administrator, filter [员工管理](http://127.0.0.1:27831/#employees) or [员工流量管理](http://127.0.0.1:27831/#traffic) by team, name or budget warning (**额度预警**). Search for `#12` to match employee ID 12 exactly. Select a page or all matching employees across pages, up to 200 per batch. Selections persist across pages and clear when you change filters or refresh the list.

| Action | Behavior |
| --- | --- |
| Budget (**批量调额**) | Set, increase or decrease each period independently. Leave **设为** blank to keep a limit or set it to `0` to remove it. Increases and decreases skip unlimited periods. A decrease must leave a positive limit. |
| Rate limit (**批量限流**) | Set requests per minute per employee. Use `0` for unlimited or select **跟随全局设置** to remove individual overrides. |
| Account status (**批量启停**) | Disabling blocks new requests on every key. Re-enabling restores the original permissions of keys that are still valid. |

To add USD 20 to each monthly budget, select the employees, choose **批量调额**, set **本月额度** to **增加** and enter `20`. Select **预览变更** to compare old limits, new limits and spending before confirming. A USD 100 limit becomes USD 120. Unlimited budgets stay unlimited.

The entire batch fails if an employee record has changed, a record is missing or a proposed value is out of range. After a timeout or disconnect, refresh the list before retrying to avoid applying an increase twice. Review the [bulk change audit log](http://127.0.0.1:27831/#audit?action=batch_update) by employee ID.

### Rate limits and alerts

The super administrator can change these defaults in [系统设置](http://127.0.0.1:27831/#settings). Saved settings take effect immediately for new requests and persist across restarts. Review changes under **操作审计 → 系统设置**.

| Setting | Default | Scope |
| --- | --- | --- |
| Concurrent requests per ChatGPT account | 2 | Set an integer from 1 to 512. All channels, employees, keys and models using the same login email share this limit. API key channels are exempt. |
| Requests per minute per employee | 60 | Accepted requests across all keys in the last 60 seconds. Set to `0` for unlimited requests. |
| Five-minute token alert | 500,000 | Input and output combined, including zero-priced models. Set to `0` to disable. |
| Five-minute cost alert | USD 5 | Cost at model rates, including amounts above the employee's budget that were never charged. Set to `0` to disable. |

**Concurrency.** Chat, Codex, search and image generation (including MCP) share account slots on the gateway. A stream holds a slot until it ends, times out or is canceled. Model lists, usage checks and local image redisplay use no slots. Legacy authorizations without an email are counted by Codex login profile.

When an account is full, the gateway returns HTTP 429 with `Retry-After: 5`. Wait at least five seconds. The gateway keeps the same account, charges nothing and leaves the employee's request allowance intact. Lowering the limit lets active requests finish. New requests resume once concurrency falls below the new limit.

**Request rate.** In [员工管理](http://127.0.0.1:27831/#employees), leave the per-minute limit blank to inherit the global setting or enter `0` to remove this employee's rate limit. Imported employees inherit the global setting. Rate, concurrency and spending limits apply independently.

Each accepted model call counts once, including in-flight requests, upstream failures and MCP image generation. Model lists, usage checks, MCP handshakes and local rejections do not count. When the rate limit is reached, the gateway returns HTTP 429 with the wait time in `Retry-After` before forwarding or charging. Dashboard peak RPM uses calendar minutes, while enforcement uses a rolling 60-second window.

**Notifications.** The super administrator's console checks for alerts at sign-in, when the tab regains focus and every minute while visible. It groups new alerts and suppresses repeats in the same tab. Employee and channel details stay inside the gateway.

| Alert | When it appears | What to check |
| --- | --- | --- |
| Unusual usage (**异常消耗**) | After a request with usage settles, either enabled threshold is reached across that employee's preceding five minutes of settled usage. Requests continue. | Open the bell and select **查看调用日志**. Each employee's latest alert remains visible for 24 hours. Triggers less than five minutes apart merge and update the time window and totals. |
| [Reauthorization required](http://127.0.0.1:27831/#channels?status=reauth) | A request, automatic refresh or manual usage check confirms expired ChatGPT authorization. A timeout, ordinary 403 or 429 alone is insufficient. | Reauthorize the channel. A successful request or usage check also clears the alert. |
| Channel errors | At least three requests on a ChatGPT or API key channel settled with a final 5xx status in the last 15 minutes. | The bell shows the channel, 5xx count, 504 count and latest failure time. Open the matching logs. The alert clears below the threshold and never initiates a retry, account switch or deactivation. |

Usage alerts continue while the console is closed. The alert window uses settlement time, including for long requests. Logs and budgets use request start time. Input totals include cache reads and writes. Threshold changes affect future checks only. Expiring an alert leaves the underlying request records intact.

Channel alerts require a settlement timestamp and channel ID. They exclude client disconnects, rate limits and requests that succeeded through a fallback.
