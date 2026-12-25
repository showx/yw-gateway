# ChatGPT and Codex

**English** · [简体中文](../zh-CN/codex.md) · [YW Gateway](../../README.en.md)

Employees can [authorize their own account](#employee-authorization), [configure Codex](#codex-configuration) and [check personal usage](#personal-usage). Super administrators can [manage employee keys](#key-management), [connect a ChatGPT account](#connect-a-chatgpt-account) and [monitor upstream limits](#usage-windows).

## Employee authorization

Use browser OAuth for both self-service authorization and changes to an existing dedicated channel. Device codes are unnecessary. The gateway accepts one sign-in at a time on its local port `1455`. If the port is busy, wait for the previous sign-in to finish or be canceled. If the problem persists, ask the administrator to check which application is using the port.

1. **Administrator** — Copy the link from **员工管理 → 员工自助授权**. The [local authorization page](http://127.0.0.1:27831/authorize/) works on the gateway computer. Other computers need a direct, trusted HTTPS connection to the main LAN port or the dedicated `usage_port`. The Codex certificate package does not configure browser trust. Ask the administrator to verify any certificate warning before proceeding.
2. **Employee** — Select **使用 ChatGPT 授权**. You do not need an employee key. Keep this tab open and sign in to your own ChatGPT account in the new tab. If your browser blocks it, select **打开官方授权页**.
3. **Complete the callback.** On the gateway computer this happens automatically. On another computer, `localhost` points to your own device, so the callback page may fail to load. Copy the entire callback URL from the address bar into the original authorization tab and select **提交回调**. You can also paste `code=…&state=…`. Both values must come from this sign-in. A code alone is insufficient.
4. **Review and confirm.** Check the email address and plan, then select **确认授权**. Codex stores credentials in a separate directory on the gateway computer. Each confirmation creates a disabled channel with no models or employee assignments. Existing channels stay intact. The gateway never assigns employees by email or IP address.
5. **Administrator** — Open the [authorization audit log](http://127.0.0.1:27831/#audit?action=device_login) and follow the channel ID, or search for `#` followed by the ID in **上游渠道**. Verify the current email and plan before adding models, assigning employees and enabling the channel. The audit log records the confirmation time and channel ID. It omits email and IP addresses, so it cannot recover a previous email after a change or deletion.

> Share only the gateway's `/authorize/` page. Keep sign-in links, callback URLs and codes private. Never enter a ChatGPT password, cookie, session or token into the gateway.

### Manage a dedicated channel

On the authorization page, select **管理已有专属绑定** and enter your own active employee key. Use the same key throughout. A replaced key cannot manage bindings, even during a handover. Signing out clears the key. Unconfirmed requests expire within 10 minutes and leave the current binding intact.

- **Connect or replace an account.** Select **重新授权或更换账号**, complete the sign-in and callback, verify the new account, then select **确认替换并绑定**. Replacing an account preserves models, assignments and the channel's enabled state.
- **Set up models.** Each employee can have one dedicated channel. The first binding adds an empty channel to the employee's channel permissions. Legacy model permissions require an administrator to select the channel explicitly. Add models in **上游渠道** and use distinct aliases to avoid routing to another channel with the same model name.
- **Remove a binding.** Unbinding disables the channel and removes its account association. An administrator must enable the channel after rebinding. Disabling an employee retains the binding. Create a new employee record for a replacement staff member.

## Codex configuration

In **员工管理 → 管理密钥**, select a default model and choose **复制 Codex 配置**. This option appears for employees with an enabled OpenAI-compatible model. The template defines the `custom` provider, gateway address, model alias and monthly usage URL when available.

| Client | Installation |
| --- | --- |
| CC Switch | Paste the standard template into the provider settings. Keep the employee key in the API Key field. After saving, verify that `usage_url` is still present if supplied. |
| Codex | Back up `~/.codex/config.toml`. Merge the first two lines at the top level and the provider settings under `[model_providers.custom]`. Avoid duplicate keys and sections. Keep your current employee key configuration or uncomment `experimental_bearer_token` and supply your employee key. |

When issuing or rotating a key, **复制完整配置（含密钥）** includes the plaintext key in `experimental_bearer_token`. Deliver it privately. Never commit it or post it in a group chat. Once the issuance dialog closes, only the standard template remains available.

ChatGPT channels support image generation without a personal OpenAI API key. For standalone search, add `supports_standalone_web_search = true` to the provider section. For remote image MCP, uncomment `http_headers` and enter the same employee key after `Bearer` and a space. For automatic file saving, see [Save images on Windows](#save-images-on-windows).

Keep the CC Switch provider settings in sync. If using the dedicated HTTPS usage port for the first time, configure [certificate trust](#configure-monthly-usage-in-codex) first. Fully exit Codex, restart it and begin a new conversation after changes. The gateway enforces all budget periods even if the client does not display monthly usage.

## Personal usage

An administrator can copy the LAN link from **员工流量管理 → 员工自查**. Open `/usage/` over [trusted LAN HTTPS](operations.md#lan-https) and enter any of your active employee keys. The page combines all your keys and shows requests, input and output tokens, settled charges, pending reservations, remaining budgets and reset times. The page keeps the key in memory for refreshes and clears it on sign-out. Keep keys out of URLs. Plain HTTP exposes the key in transit.

Codex clients that support [provider spend reporting](https://github.com/openai/codex/blob/main/codex-rs/app-server/README.md#provider-spend-in-account-usage-reads) can query the calendar month in Shanghai time using the same key. Spending includes pending reservations. A zero limit means unlimited and some clients hide the progress bar. Model prices determine charges. Your dollar budget is independent of the upstream account's usage windows. Daily, weekly or lifetime limits may run out first. The personal page shows the lowest available amount across periods.

### Configure monthly usage in Codex

1. **Choose the endpoint.** If clients already trust the LAN HTTPS endpoint, copy the `usage_url` line from the console into the current provider section, such as `[model_providers.custom]`. Use the full URL ending in `/v1/usage/me`. Update CC Switch too, if applicable. Codex accepts HTTP for this URL only on loopback.
2. **If LAN chat still uses HTTP**, set `usage_port: 27833` in `config.yaml` and restart the gateway. This adds an HTTPS listener on the configured private IP for monthly usage and employee authorization only. Check that clients can reach the port directly. Set it to `0` to disable it.
3. **Trust the dedicated certificate** using one method below. Fully restart Codex after setup.

| Method | Steps |
| --- | --- |
| Manual | Expand the certificate instructions in **员工自查** or the employee's Codex settings. Deliver the public certificate through a trusted channel. Save it as `%USERPROFILE%\.codex\yw-usage-ca.pem` and set the user variable `CODEX_CA_CERTIFICATE` to its absolute path. This affects every Codex connection for the user. Check for existing certificate settings and `SSL_CERT_FILE` before making changes. If the same certificate is installed, just verify `usage_url`. |
| ZIP package | The administrator downloads the ZIP from **员工自查** and distributes it privately through a trusted channel. Exit Codex and CC Switch, extract the archive, run `配置余量.cmd` and verify the gateway address before confirming. The helper backs up the configuration, updates only the active provider pointing to this gateway and sets the user's `CODEX_CA_CERTIFICATE`. It preserves conflicting certificate settings, browser trust and the chat URL. The bundled README explains how to undo the changes. |

The dedicated certificate in `.private/usage-tls.pem` is bound to the LAN IP and valid for one year. Keep this file private. The console flags rotation 30 days before expiry. A dedicated port failure leaves chat available. If the main port reuses this certificate, a certificate failure affects both HTTPS listeners.

### Windows browser trust and certificate rotation

1. On the gateway computer, download the public root certificate (`.cer`) from **员工管理 → 员工自助授权 → Windows 浏览器首次访问**. Deliver it through a trusted channel and send the SHA-256 fingerprint through a second trusted channel. The fingerprint covers the DER certificate. The Codex package lists the hash of the PEM file, which differs.
2. On the employee computer, use PowerShell's `Get-FileHash` to verify the `.cer`. Once authorized and verified, double-click it and choose **Install Certificate → Current User → Place all certificates in the following store → Trusted Root Certification Authorities**. Fully restart the browser and verify the authorization URL and connection. Never bypass warnings. Check Codex and the browser separately.
3. Windows clients may reject legacy certificates with a common name. New certificates identify the server by IP alone and include a signed OCSP response in the TLS handshake without opening another port. Upgrades preserve existing identities. If the console flags a legacy certificate, schedule rotation. Reinstalling the same root will not resolve this.
4. Back up the application, configuration, database and old certificate bundle. Schedule downtime. With **a dedicated HTTPS port and an HTTP main port**, stop the gateway, move the old bundle to a restricted backup directory and restart to generate a new identity. **If the main port reuses the certificate**, generate and verify a replacement in an isolated environment with the same private IP before stopping the gateway to swap bundles. Never enable HTTP on the production console for this procedure.
5. Verify the new fingerprint before distributing it. The dedicated port should return HTTP 200 for `/authorize/` and 401 for `/v1/usage/me` without a key. If rolling back the application, restore its matching old bundle too.
6. Employees must verify and back up the old certificate before replacing the matching Windows root and Codex `yw-usage-ca.pem`. Leave unrelated certificates intact. After verification, use the old fingerprint in `certmgr.msc` to remove the previously imported root. Update URLs if the gateway IP changed.

## Key management

In **员工管理 → 管理密钥**, issue separate keys for different devices. Choose no expiry, 7, 30 or 90 days, or a custom time in Shanghai. Legacy keys retain their enabled state and have no expiry after upgrade. Each plaintext key appears only at issuance. **复制接入信息** includes the key, endpoint and model alias. Share it privately.

- **Rotate a key.** Select **换发**. The new key keeps the name and, by default, the expiry date. The old key works for another 24 hours by default. You can choose 72 hours or disable it immediately. An earlier original expiry takes precedence. Both keys share the same budget. You can end the handover early. A replaced key cannot be reactivated, extended or rotated again.
- **Handle expiry or exposure.** Expired keys cannot start new requests. Extending an expired key restores access to its holder, so confirm authorization first. If exposure is suspected, disable the key immediately and issue a replacement.
- **Review pending items.** The bell lists charges awaiting review across all dates, keys expiring within seven days, budget warnings, channel failures and operational issues. Expirations are counted by key and grouped by employee in the details. Renewal reminders exclude disabled employees, disabled keys and replaced keys in handover.

The [audit log](http://127.0.0.1:27831/#audit) defaults to the past 30 days. Filter by object, ID, date, action or outcome. Follow linked IDs to find an initial key or both sides of a rotation. The log covers configuration changes, confirmed self-service authorizations, team account roles and permissions, team password changes and administrator log exports. Sign-ins, OAuth verification steps and routine reads are excluded.

Audit entries contain the action, predefined result, IDs, time, status and duration. The single super administrator identity cannot distinguish people sharing that account. An audit write failure leaves the underlying operation in place. The console shows the number of missed entries since startup.

## Connect a ChatGPT account

ChatGPT channels require a local Codex CLI with [App Server](https://developers.openai.com/codex/app-server/) support on the gateway computer. For native Responses, the CLI supplies authorization and the gateway forwards requests directly to ChatGPT. Chat Completions and simple text prompts run through App Server. API key channels work without the CLI.

### Check the CLI

The super administrator can click the version beside **上游渠道** to inspect the selected executable, alternatives and detection time in [Settings](http://127.0.0.1:27831/#settings). Windows checks the first `codex.exe` on `PATH`, the default standalone installation and the current user's Codex desktop installation. The highest version wins. Ties and wholly unreadable versions follow that search order. The result may differ from `codex --version` in a terminal.

Results are cached for five minutes unless the selected file disappears. After upgrading, select **重新检测** for new requests. Restart the gateway after changing `PATH`. Detection only reads local versions. Check connectivity, sign-in and model access separately. A version below the setup guide's recommendation triggers a warning without blocking requests.

### Add a channel

1. On the gateway computer, open [Channels](http://127.0.0.1:27831/#channels) and select **新增渠道 → ChatGPT 授权 → 使用 ChatGPT 授权**. No prior CLI sign-in or running Sub2API instance is required.
2. Complete sign-in in the new tab. If blocked, select **打开授权页** or open the link in another browser on the same computer. The automatic callback uses local port `1455`. Only one sign-in can run at a time.
3. Verify the account and plan. The gateway waits about 10 seconds for a quota reading. You can save without one. Choose **创建渠道** or **保存授权** within 10 minutes of starting authorization.
4. After the first save, **添加模型** opens with the verified quota reading. Missing readings or those over three minutes old refresh automatically. Search for models, verify aliases and select **添加所选模型**. Each batch adds up to 100 models, preserving existing names. New models start enabled with **zero input and output prices**. Click the model count to set prices in [Models](http://127.0.0.1:27831/#models). You can also add models later from the channel row.
5. Assign the channel to authorized users in [Employees](http://127.0.0.1:27831/#employees) or [Teams and roles](http://127.0.0.1:27831/#teams). Follow the provider's account terms, including the [OpenAI account sharing policy](https://help.openai.com/en/articles/10471989-openai-account-sharing-policy). LAN clients must connect directly using the API address in **系统设置** and their employee key. ChatGPT requests with proxy forwarding headers or cross-site origins are rejected.

After a page refresh, reopen the same add or edit dialog in the original tab and administrator session. Use **继续查询** after a network interruption. Closing the dialog, changing the authentication method or signing out cancels unsaved authorization. If the original tab is gone, start again in the same session. If prompted about an existing attempt, verify it and choose **取消未完成授权**.

### Use Codex tools on the employee computer

Select the HTTP Responses protocol and connect directly with the LAN API address and employee key. An authorized channel can forward the conversation and tool definitions to ChatGPT without another sign-in or individual tool registration.

To check execution, start a new Codex conversation and ask it to use PowerShell to report the local CPU model and total memory without making changes. Review the command and result. The employee's client controls prompts for approval, file access and desktop permissions. Limit access to sensitive directories. Command output, file contents and screenshots may accompany the next request to the model.

| Capability | Behavior |
| --- | --- |
| Skills, subagents, functions, namespaces, MCP and tool search | The gateway preserves instructions, `tools`, `additional_tools`, `agent_message`, call IDs, arguments and results. The client discovers and runs local tools. |
| Tool choice and parallel calls | `tool_choice` and `parallel_tool_calls` pass through unchanged. Support depends on the model and provider. |
| Search, citations and hosted tools | Native tools and events pass through. Standalone search uses `/v1/alpha/search`. The client’s `web_search` setting controls live or cached search. |
| Image generation and editing | Existing client tools take precedence. For ordinary streaming conversations without an image tool, the gateway can supply `image_generation` in the same request, using `gpt-image-2` as needed. This does not apply if tools are disabled, another tool is forced or structured output is required. Direct Images API calls need a configured image model alias. |
| Reasoning, structured output and compaction | Native fields pass through. Clients can call `/v1/responses/compact`. The provider may reject unsupported parameters. |
| Files, shell, browser, desktop control and plugins | Tools execute with the employee computer's permissions. External services handle their own sign-in and workspace access. |

#### Save images on Windows

1. On the employee's setup page, enter an authorized chat model alias and choose **自动保存原图到本机（Windows）**. Administrators can also select this option in the employee's Codex settings.
2. For an existing configuration, choose **仅复制生图配置**. Back up `%USERPROFILE%\.codex\config.toml`. Add or replace the entire `[mcp_servers.yw_gateway]` section, removing the old `url` and `http_headers`. In the standard template, uncomment `env.YW_GATEWAY_KEY` and supply the same employee key. Alternatively, set the user environment variable and use `env_vars = ["YW_GATEWAY_KEY"]`. Update CC Switch if applicable.
3. Fully restart Codex and start a new conversation. After generating or editing an image with the tool, press **Win + R** and open `%USERPROFILE%\Pictures\YW-Gateway`. Each file has its own name. Existing files and previous conversations remain unchanged.

Codex runs the template's Windows PowerShell script to connect directly to the gateway's image MCP. Review the script before use. It saves original bytes locally and returns the image and a Markdown link to Codex. The path may reveal your Windows username. Local files do not expire. If saving fails, the tool still returns the image with a warning and avoids a second generation. Check free space, folder permissions and redirection. If temporary links persist, check the key, model alias and `yw_gateway` tool connection.

**Recover a temporary preview.** Select **打开原图** to download a full-size hosted image. Links last at most 10 minutes and expire on gateway restart. Keep them private. For an expired link or gray placeholder, send only **重新显示上一张图** in the original conversation. The gateway tries to rebuild the preview and link from the generation record included in the request, without calling the model or generating another image. Compacted or deleted records cannot be recovered.

**Control usage.** The template grants automatic approval only to `imagegen`. Generation and editing consume account quota. The MCP URL's model alias selects the channel and price. Request details show the actual image model. Update the MCP configuration after switching models or rotating keys. Global MCP settings can remain active after switching providers. Remove the section when no longer needed.

**Edit an image.** Attach it to the conversation and describe the changes. Codex clients with turn IDs can use `num_last_images_to_include` to select recent images from the current request. The gateway uses only images in that request's user messages and tool results. In-memory references last up to five minutes. Reattach the image if no reference is available. Other MCP clients can send inline images in `images`.

#### Request history and metering

`/v1/responses` accepts JSON and SSE. ChatGPT channels enforce `store=false`. Send history with each request. References through `previous_response_id` and `conversation` are unsupported. Text chat remains available at `/v1/chat/completions`. The gateway does not run employee tools or read employee-specified files on the gateway host.

Requests are metered separately. Missing or invalid usage incurs no charge for the affected quantities. Incomplete readings go to the review queue. When reporting problems, share the request ID and error code. Keep request bodies and keys private.

### Set the default response limit

In [Settings](http://127.0.0.1:27831/#settings), set **ChatGPT 默认回复上限** to an integer from 1 to 16,384 KiB or turn off **启用上限**. **保存设置** applies the change to new requests immediately and across restarts. **恢复配置文件值** uses the startup value of `chatgpt_default_output_kib`, which defaults to 256. Zero disables the limit. Changes appear in **操作审计**.

This UTF-8 byte limit applies to ChatGPT Chat Completions and simple text prompts with string `input` and no tools or advanced fields. For native Codex Responses, the upstream controls output limits. The setting leaves skills and tool arguments intact. Model limits and request timeouts still apply.

If the client reports `max_output_tokens`, check **调用日志 → 详情**. Gateway truncation returns HTTP 200 with `incomplete` for Responses or `finish_reason: length` for Chat Completions. Ask the model to continue, split the output or adjust the applicable limit. **中转请求体上限** controls input size only.

### Outbound proxy selection

ChatGPT channels honor `HTTPS_PROXY`, `HTTP_PROXY` or `ALL_PROXY`. If all three are absent, Windows checks the current user's enabled system proxy. Automatic detection accepts only a single loopback HTTP proxy and skips PAC files, remote proxies, protocol-specific settings and explicit exclusions for the upstream host. The same selection applies to native requests and authorization subprocesses. Employees should connect directly to the LAN gateway.

### Troubleshoot administrator sign-in

These options apply to regular channels in the console. Employees should use the [employee authorization](#employee-authorization) procedure.

| Problem | Action |
| --- | --- |
| No automatic callback | Keep the gateway dialog open. Copy the full callback URL from the browser address bar into **手动填写回调**, even if the page failed to load. Submit and wait for account verification. |
| Partial callback | The administrator dialog accepts `code=…&state=…` or the code alone from your current sign-in. URLs and parameter pairs must include the matching `state`. Only the active local Codex sign-in receives the callback. Codex must still verify the account. |
| Port busy or manual callback unavailable | Select **设备码登录** and enter the device code on the official verification page after signing in. This avoids using the callback port. Availability depends on [account and workspace security settings](https://developers.openai.com/codex/auth/). |
| Saved credentials expired | Open the alert or [channels requiring reauthorization](http://127.0.0.1:27831/#channels?status=reauth). Select **重新授权** for browser sign-in or **编辑** for device codes. Saving replaces the old credentials. Reopen the channel to review any concurrent configuration changes. |

Keep sign-in links, callback URLs and codes private. In the local console, accept only this sign-in's `http://127.0.0.1:1455/auth/callback` or `http://localhost:1455/auth/callback`. Never paste tokens, passwords, cookies or the `/success` URL. Enter device codes only on the official verification page. The gateway clears the callback field on submission and excludes its contents from the database, audit log and browser storage. Check your system clipboard history separately.

Codex keeps each channel's credentials in its own directory under `.private\chatgpt`, separate from the user's normal Codex login. Protect that directory like a password. SQL backups exclude it. Canceling reauthorization preserves the existing account. Deleting the channel removes its local authorization directory.

## Usage windows

[Channels](http://127.0.0.1:27831/#channels) shows the **remaining percentage** for the five-hour and seven-day windows alongside the percentage used. Select the countdown for the exact reset time in Shanghai. A dash means the upstream omitted a reading. Percentages cannot predict a fixed number of remaining messages.

**后台每 3 分钟刷新** is enabled by default and persists across restarts. The gateway checks enabled, authorized ChatGPT channels at startup, when polling is enabled and every three minutes thereafter. Closing the page, changing filters or opening multiple tabs does not affect polling. At most two channels are queried concurrently. The gateway skips channels awaiting reauthorization and those with a query or reset in progress. Failed checks preserve the previous reading. Polling never invokes a model or spends a reset credit. [Audit records](http://127.0.0.1:27831/#audit?action=channel_quota) show setting changes.

Readings older than 15 minutes, failed queries, expired credentials and elapsed reset times mark the reading as historical (**上次**). The display does not assume a reset to 100%. The lowest valid window determines the warning. Zero means exhausted and more than zero through 20% means low. Filter **余量待更新** for channels with only historical data or **待重新授权** for expired authorizations. Warnings do not disable channels or change routing.

### Refresh and monitor accounts

- **Authorized ChatGPT channels.** Filter by name, email, authentication method or status. **刷新用量** queries enabled ChatGPT channels in the filtered results. **查询** checks one channel. During requests, a new Codex usage notification updates the cache only if it covers existing windows. The visible page syncs local readings every minute and on return. Query manually when notifications are absent. Use **重新授权** for expired sign-ins. Network and plan problems appear separately. Disabling a channel stops forwarding and polling while preserving credentials and models.
- **Local Codex.** **查询** runs `account/rateLimits/read` through `codex.exe app-server` using the current Windows user's CLI session. No credentials need to be entered into the gateway. This login is independent of managed channels and creates no channel. The first query may take over 10 seconds. Refresh after switching accounts. Plans with only a seven-day window leave the five-hour slot empty.
- **Sub2API.** In your own Sub2API settings, create a custom key under **安全 → 管理员访问密钥**. Choose OpenAI, OAuth and the target groups. Select **包含未分组账户** for ungrouped accounts. Grant only `openai.quota.read`, plus `openai.referrals.read` if you need invitation counts. In **添加 Sub2API 监测**, enter a name, numeric account ID, site root URL and administrator key beginning with `adm_sc_`. Only loopback HTTP and trusted HTTPS are accepted. The gateway encrypts credentials with its local key. Removing a monitor leaves the upstream account intact.
- **Independent monitors.** Local Codex and Sub2API use a separate **每 3 分钟刷新** switch that runs only while the page is visible. Queries return reset counts and points. Invitation counts require a manual check that refreshes Sub2API's display cache. These monitors are read-only. They cannot spend credits, send invitations or route employee traffic. Perform account actions at the original service.
- **API key channels.** Background polling excludes these channels. When a success or HTTP 429 response contains Codex usage headers with exact durations, the latest reading appears in the list. Some providers omit this information. Replacing a channel key clears old readings. Upstream windows and employee dollar budgets are tracked separately.

### Use a ChatGPT reset credit

1. Obtain the account holder's consent. As super administrator, find the account in [Channels](http://127.0.0.1:27831/#channels) and select **查询**. If authorization is valid, the email can be verified and the latest reading includes available credits, select **使用重置卡**.
2. Verify the channel ID, name, email and remaining credits before selecting **确认使用 1 张**. The gateway submits a reset through that channel's Codex login and checks usage again on success. The provider determines eligibility and scope. Employee budgets remain unchanged. Scheduled polling never spends credits.
3. Look up the channel ID in the [reset audit log](http://127.0.0.1:27831/#audit?action=use_reset). If the outcome is uncertain or usage has yet to sync, refresh the reading and ask the account holder to check their reset history in Codex. Avoid repeating the action.
