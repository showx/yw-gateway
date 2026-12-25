# API and diagnostics

**English** · [简体中文](../zh-CN/api.md) · [YW Gateway](../../README.en.md)

[Client configuration](#client-configuration) · [Endpoints](#endpoints) · [Usage](#usage-and-reconciliation) · [Timeouts](#timeouts-and-progress-alerts) · [Latency](#investigate-slow-requests) · [Transcripts](#conversation-transcripts)

## Client configuration

Use the local links on the Windows host running YW Gateway. For other computers, replace `<gateway-ip>` with the host’s private IPv4 address. The examples use the default port, `27831`. Check **系统设置** (System settings) for the addresses in use.

| Destination | Address |
| --- | --- |
| Home | [Local](http://127.0.0.1:27831/) or `http://<gateway-ip>:27831/` |
| Admin console | [Local](http://127.0.0.1:27831/#dashboard) or `http://<gateway-ip>:27831/#dashboard` |
| Employee setup guide | [Local](http://127.0.0.1:27831/guide/) or `http://<gateway-ip>:27831/guide/` |
| OpenAI-compatible base URL | `http://<gateway-ip>:27831/v1` |
| Anthropic base URL for clients that append `/v1/messages` | `http://<gateway-ip>:27831` |
| Local health check | [Open /health](http://127.0.0.1:27831/health) |

> **Use [LAN HTTPS](operations.md#lan-https) before signing in from another computer.** Change the LAN URLs above to `https://` once configured. HTTP exposes passwords, sessions, keys and traffic in plaintext. Restrict HTTP to testing on a trusted LAN. Never expose the gateway to the public internet.

Set `lan_ip` in the host’s `config.yaml` and restart the gateway. If the IP changes, update the setting and restart again. Otherwise, the gateway falls back to local access. Set `lan_ip: ""` and restart to disable LAN access. The separate `usage_port` does not serve the admin console.

If a client cannot connect, check the address, confirm both machines are on the same trusted network and review inbound firewall rules. The gateway leaves Windows Firewall settings unchanged.

### Endpoints

Use the protocol supported by the selected channel. The gateway handles OpenAI-compatible and Anthropic requests separately, without translating between them. SSE stands for server-sent events.

| Method | Path | Purpose |
| --- | --- | --- |
| GET | `/v1/models` | List the employee’s model aliases without generating an upstream request. |
| GET | `/v1/usage/me` | Read monthly usage in USD for Codex. |
| GET | `/v1/usage/personal` | Read daily, weekly, monthly and lifetime usage and remaining budgets. |
| POST | `/v1/chat/completions` | OpenAI-compatible chat, including SSE. |
| POST | `/v1/responses` | Synchronous responses and SSE. Background jobs and WebSockets are unsupported. |
| POST | `/v1/responses/compact` | Compact Codex context. |
| POST | `/v1/alpha/search` | Run a standalone Codex search. |
| POST | `/v1/images/generations`, `/v1/images/edits` | Generate or edit images using JSON. |
| POST | `/v1/mcp?model=<alias>` | Route an image MCP request by ChatGPT chat alias using the same employee key. |
| POST | `/v1/embeddings` | Generate vector embeddings. |
| POST | `/v1/messages` | Native Anthropic Messages, including SSE. |

### Request size limits

The default limit is **16 MiB**. Conversation history, tool results and Base64 images all count toward the limit, even when the client resends them on later turns.

A super administrator can set **中转请求体上限** in [系统设置](http://127.0.0.1:27831/#settings) to a whole number from 1 to 512 MiB. Select **保存上限** to apply it immediately to Responses, compaction, standalone search, image generation and editing, and image MCP. Other relay endpoints keep the 16 MiB limit. Upstream providers may enforce their own limits.

The console override persists in MySQL across restarts. Select **恢复配置文件值** to remove it and immediately use the `responses_max_body_mib` value read at startup, defaulting to 16. File edits require a restart. Filter **操作审计** (Audit log) by **系统设置** to review changes.

- **413 — body too large.** Start a new conversation, compress images or split the request. Search `logs/` by request ID for gateway size errors and large request sizes. For chunked uploads, the gateway may only know that the limit was exceeded. These entries omit the request body.
- **429 — large requests in progress.** Parsing and forwarding can use several times the body size in memory. In-flight bodies larger than 16 MiB share a 512 MiB reservation limit. Retry later if that space is exhausted.

The gateway reserves no funds for these rejections before forwarding.

### Send a test message

Send `Authorization: Bearer <employee-key>` with each request. The Messages and model list endpoints also accept `x-api-key`. First follow the [quick start](../../README.en.md#quick-start) to verify that `GET /v1/models` returns the expected alias.

Use an OpenAI-compatible channel that supports Chat Completions. Replace `team-chat` with an alias available to your employee key. **This request reaches the provider and may incur charges.**

```powershell
$body = @{
    model = 'team-chat'
    messages = @(@{ role = 'user'; content = 'Reply with OK.' })
    stream = $false
} | ConvertTo-Json -Depth 4

$key = Read-Host 'Enter the employee key' -AsSecureString
try {
    $credential = [PSCredential]::new('employee', $key)
    $request = @{
        Uri = 'http://127.0.0.1:27831/v1/chat/completions'
        Method = 'Post'
        ContentType = 'application/json'
        Headers = @{ Authorization = 'Bearer ' + $credential.GetNetworkCredential().Password }
        Body = [Text.Encoding]::UTF8.GetBytes($body)
    }
    $reply = Invoke-RestMethod @request
    $reply.choices[0].message.content
} finally {
    $key.Dispose()
    Remove-Variable request, credential, key -ErrorAction SilentlyContinue
}
```

PowerShell prints the model’s reply. For HTTP 401, check that the employee key is valid. For HTTP 404, check the alias, protocol, channel status and employee permissions.

## Usage and reconciliation

### Read the dashboard

The [dashboard](http://127.0.0.1:27831/#dashboard) groups requests by start time in the Asia/Shanghai time zone. A query covers up to 366 days, including both end dates.

Select an overview figure or chart metric to plot requests, tokens, charges, failures, success rate or average duration. Select a day for an hourly breakdown. Hatching marks future periods. Active employees, models and channels have at least one matching call. Calls with no recorded channel do not increase the active channel count. The footer shows currently enabled resources separately.

- **Previous period (上期).** The comparison covers the same number of days immediately before the selected range with the same filters. If the range ends today, the comparison stops at the corresponding time on its last day. Success rate changes use percentage points. New usage after a zero baseline appears as **新增**.
- **Trend export (导出趋势).** Download daily or hourly summaries as CSV. The export includes the previous period when available, even when its dashed line is hidden. Future hours are excluded. Hover over a settled USD charge for more precision. CSV amounts retain nine decimal places. For individual calls, select **查看明细** and export the call log.
- **Response time (响应耗时).** Durations include streaming and use seconds. Sort all completed calls, including failures, from shortest to longest. P95 is the value at position `ceil(0.95 × completed calls)`, counting from 1. P50 and P99 follow the same rule. **慢请求明细** lists all calls at or above P95, including ties. Select another percentile to inspect its records.
- **Minimum duration (最短耗时).** Enter seconds with up to three decimal places. For example, `1.25` matches calls lasting at least 1.25 seconds. Call log and trend CSVs use seconds. The `min_ms` parameter in API requests and older links uses milliseconds.
- **Traffic peaks.** Peak RPM and TPM are the largest request and token counts in any clock minute. Ties show the earliest occurrence. The heatmap combines matching weekdays and hours over the date range. Select a cell and **时段明细** to inspect that interval. Select a code such as 429 or 503 under **请求状态** to inspect failures.
- **Rankings.** Compare employees, keys, teams, models or channels. Sort by failure rate to find unreliable channels or by cost per call to compare models. Both use completed calls as the denominator. The numerators are failures and settled employee charges, respectively. Select a failure count to open just those records.

### Reconcile charges and export records

1. Open [待核对费用](http://127.0.0.1:27831/#logs?review=pending) and compare each request ID against the provider’s bill. Choose **账单一致** (match), **存在差额** (discrepancy) or **上游未计费** (provider did not bill). Use **已核对** to reopen a review. The review updates the work queue and audit trail. It preserves charges, tokens and anomaly flags and triggers no debit or refund. The CSV ends with the review result and timestamp in Shanghai time.
2. For an employee total, select the employee and clear the key filter. To compare their keys, choose **统计** in **员工管理** or use the key ranking. Records follow employee and key IDs. Revoking a key preserves its history.
3. Check team scope. The super administrator’s dashboard, logs and exports use each employee’s current team, including for earlier calls. Refresh after renames or transfers. Usage and charges stay the same. Team leads and reporting administrators see only current members’ calls since they most recently joined the team.
4. In **更多**, filter by authentication method, request status, metering type, review status, weekday, hour, HTTP status code, minimum duration or request ID. Select **查询**. Summaries cover all matches. Each export includes up to 50,000 rows. Split larger queries by time. The export reruns the query, so pending calls may have settled by then. Protect files containing employee names and costs.

### Interpret call log columns

In the [call log](http://127.0.0.1:27831/#logs), select a column header to sort, select it again to reverse the order, and select it a third time to restore newest first. Sorting covers all matches and applies across pages and CSV exports. Most columns start with the highest value. Cache hit rate and output speed start with the lowest.

| Column | How to read it |
| --- | --- |
| [Input](http://127.0.0.1:27831/#logs?sort=input_tokens_desc) and [output](http://127.0.0.1:27831/#logs?sort=output_tokens_desc) tokens | Input includes cache reads and writes. Confirmed zeros sort normally. Historical estimates marked **≈** sort by the displayed count. Pending calls and calls with an unconfirmed count on the selected side sort last. |
| [Cache hit rate](http://127.0.0.1:27831/#logs?sort=cache_hit_rate_asc) | Cache reads divided by total input. For 1,000 input tokens, 600 reads and 100 writes, the hit rate is 60%. A zero denominator yields no rate. |
| [Cached](http://127.0.0.1:27831/#logs?sort=cached_input_tokens_desc) and [uncached](http://127.0.0.1:27831/#logs?sort=uncached_input_tokens_desc) input | Cached input equals cache reads (**其中缓存读取 Token** in CSV). Uncached input equals total input minus reads and includes writes. With 10,000 input tokens, 8,000 reads and 500 writes, 2,000 input tokens are uncached. |
| [Cache writes](http://127.0.0.1:27831/#logs?sort=cache_write_tokens_desc) | The CSV labels this subset of uncached input **其中缓存写入 Token**. |
| [Cost](http://127.0.0.1:27831/#logs?sort=cost_desc) | The settled employee charge excludes any excess left uncharged. Settled zeros sort normally. Pending calls show reservations and sort after settled calls. |
| Total duration, [time to first output](http://127.0.0.1:27831/#logs?sort=first_output_desc) and [remaining duration](http://127.0.0.1:27831/#logs?sort=output_desc) | Sort each independently. The last two sum to the detailed stage total. The list’s total starts later, at budget reservation. Remaining duration includes pauses and finalization after the first output. |
| [Output speed](http://127.0.0.1:27831/#logs?sort=output_tps_asc) | Confirmed output tokens divided by seconds from first output to completion. For example, 600 tokens in 12 seconds gives 50 tokens/s. Compare calls on the same model and inspect token counts, remaining duration and longest output gap. Pauses and finalization reduce the average. |

If the provider omits separate cache read or write counts, the gateway records zero for that field. Confirmed zero input yields zero cached and uncached tokens. Pending calls, unconfirmed input and missing or invalid cache details can leave cache metrics unavailable. Older records may lack the necessary detail.

Unavailable cache and timing values display as **—**, sort last in either direction and export as blank cells. Output speed requires a completed call with positive confirmed output and a positive measured duration after first output. The UI shows at most two decimal places for cache hit rate and speed. Sorting and CSV exports use unrounded values. CSV timing fields include **首次输出（秒）**, **首次输出至结束（秒）** and **输出速度（Token/秒）**.

### Understand the totals

- Total requests include pending, successful and failed calls. Success rate and average duration use completed calls only. A 429 can reflect concurrency, budget or upstream rate limits. Counts include calls that reached reservation and created a record. Early rejections for invalid credentials, denied models or malformed requests are excluded. Automatic retries count once under the final channel.
- The gateway merges cumulative streaming usage field by field. After a failure or interruption, only confirmed upstream usage is charged. Items marked **未确认** remain uncharged. Settled totals still include historical estimates. Zero-priced models can still accumulate tokens. The upstream 5-hour and 7-day windows are separate from token counts in the local report range.
- Since version 1.3, records include channel ID, authentication method and upstream model. A channel keeps its reporting history through a rename. Older records keep their original tokens and charges. Records without IDs are grouped by their original channel names, so old channels with identical names may be indistinguishable. Missing names appear under **未记录渠道**.

### Timeouts and progress alerts

Check the active limits in [系统设置](http://127.0.0.1:27831/#settings). Existing installations inherit these defaults. To customize them, copy `timeout_policy` from [config.example.yaml](../../config.example.yaml) into `config.yaml`, edit the values and restart the gateway.

| Request class | Default | Matching rules |
| --- | ---: | --- |
| Deep reasoning | 1,200 s | Explicit thinking, high reasoning effort such as `reasoning.effort=high` or `reasoning_effort=xhigh`, or a dedicated reasoning model. Takes priority over coding. |
| Codex coding | 900 s | A Codex model or client identifier, both thread and turn IDs, or Responses compaction. |
| Chat | 180 s | Other Chat Completions, Messages and Responses conversations. |
| Other | 300 s | The existing `timeout` setting covers images, embeddings, standalone searches outside Codex and other requests. |

The gateway checks the endpoint, request parameters, client identifiers and preferred model. It does not inspect prompt text for this decision. Tools, streaming and ChatGPT authorization alone do not extend the deadline. If a proxy strips client and turn identifiers, coding requests on general-purpose models may fall under chat. Check the class and seconds in a recent call’s details. Historical records keep their original data.

Each request has one forwarding deadline, configurable from **5 to 3,600 seconds**. Waiting for a response, reading a stream and switching channels all consume the same budget. New output leaves the deadline unchanged. Clients or providers may time out sooner. On cancellation or failure to write to the client, the gateway cancels upstream work and avoids replaying delivered output. Consult the provider’s records to check when computation stopped.

[全局活动请求](http://127.0.0.1:27831/#logs?status=pending) refreshes every five seconds. It shows requests in progress and the last observable activity. The gateway cannot see internal upstream work. A non-streaming request may deliver everything at once. Progress monitoring retains only stages and times, excluding reasoning text.

- The default warning threshold is 60 seconds without progress. The alert threshold is 120 seconds. Set `1 ≤ warn_seconds < alert_seconds ≤ 3600`. The console header checks once a minute, so notifications may lag.
- Reasoning updates, tool calls and meaningful output reset the inactivity timer. Heartbeats and empty messages do not count. Both notifications leave the request running without triggering a retry.

### Investigate slow requests

Open **详情** (Details) in the [call log](http://127.0.0.1:27831/#logs). **分阶段耗时** shows the timing breakdown for forwarded, settled calls. Older records, requests rejected at reservation and calls settled after an unexpected restart lack this breakdown.

#### Check how the request ended

**Incomplete 2xx responses.** Success rate uses the final status code. A gateway or provider generation limit can leave a successful response incomplete. The dashboard counts these separately under **请求状态**. Filter **更多 → 调用状态 → [2xx · 回复未完成](http://127.0.0.1:27831/#logs?status=incomplete)**. The CSV marks the status **回复未完成** and preserves the code and confirmed usage. The gateway makes no inference for older records without an end reason.

**Client disconnects.** Under **更多 → 调用状态**, inspect [499 calls with recorded stages](http://127.0.0.1:27831/#logs?status=recorded_499). Narrow the results to disconnects before first output, disconnects after first output or failures writing to the client. Compare client logs to distinguish cancellation, timeout and network loss. [Older 499 records](http://127.0.0.1:27831/#logs?status=legacy_499) preserve status and charges, but duration and usage alone cannot identify the stage.

**Streaming responses.** ChatGPT native Responses streams end as soon as the gateway forwards `response.completed` or `response.incomplete`. Both can return 200. The latter is marked incomplete. A successful write cannot confirm what the client received or displayed.

A stream may already have sent HTTP 200 headers before a client disconnect (499), upstream stream error (502) or upstream timeout (504). The timing breakdown shows both the header status and final record. On errors, also check the time between the last output and the end of the request.

#### Locate the delay

| Measurement | Interpretation |
| --- | --- |
| Gateway preparation (网关准备) | Authentication, body reading and parsing, routing and budget reservation. The detailed total runs from entry into the gateway handler until forwarding ends. It excludes settlement and transcript storage. The list, reports and CSV measure from reservation. |
| First output (首次输出) | Time from receipt to the first model content or tool call observed by the gateway. Streams on API key channels may include reasoning fragments. Non-streaming JSON cannot reveal when the model first produced output. |
| Longest output gap (最长输出间隔) | The longest wait between consecutive pieces of meaningful output. Network conditions, model generation and client read speed can all contribute. |
| API key channels | Actual connection acquisition, send time and wait for the first byte. New connections may also show DNS, TCP and TLS. Reused connections skip these steps. The first byte can be a header, and the wait includes upstream processing. Failover retains the last eight attempts. |
| ChatGPT channels | App Server calls show Codex startup and turn initiation. Native Responses show the interval from channel authorization to response headers. The log includes the closest independent network check completed by settlement, provided its start was within 75 seconds of the request start. |

#### Compare network checks

On the [dashboard](http://127.0.0.1:27831/#dashboard), open **ChatGPT 网络监测** and select **立即检测** or a historical bar. ChatGPT traffic triggers at most one automatic check per minute. Manual checks must be at least 10 seconds apart. Checks run asynchronously with a six-second timeout. The dashboard keeps the latest 60 samples until restart. Samples attached to call logs stay with those records.

The check uses the Codex proxy environment to connect to `chatgpt.com:443`, verifies TLS and disconnects. It sends no prompts or keys and makes no model call. Unsupported proxy settings or embedded proxy credentials cause the check to be skipped. With a proxy, TCP time usually measures the connection to the proxy. Tunnel setup and TLS may also reflect conditions beyond it.

If several slow calls coincide with slow checks, inspect the proxy and network first. If only first output is slow, check model queues, reasoning settings and input length. The check may use a different connection. Subtracting its time from a call cannot isolate model or proxy latency.

### Conversation transcripts

> **Capture is off by default.** Only the super administrator can enable capture and read transcripts. Tell employees what will be recorded and how long it will be kept before turning it on. A new request can resend conversations from before capture began.

1. Sign in as `admin`. In the [call log](http://127.0.0.1:27831/#logs), open **记录内容**. Select what to keep and choose **保存设置**. All categories are initially selected on a fresh installation or an upgrade from a version without these options. Saving the selection leaves **记录对话正文** (capture transcripts) unchanged. Both settings apply to all employees and survive restarts.
2. Choose **仅本轮问答** for the last user message and current reply, excluding recognizable code blocks, file context and embedded media. You can also select history, system and developer instructions, tool calls and arguments, and tool results separately. Tool settings also cover past calls and results included in a request.
3. Under **所选消息中的内容**, choose whether to keep fenced Markdown code, tagged files such as `<file>` or `<file_content>`, and inline image or video data such as `data:image/` and `data:video/`. Filtered regions show omission markers. Ordinary URLs remain. Plain, unmarked code can escape detection. To exclude source files read or written by tools, also clear **工具调用及参数** and **工具结果**. Structured attachments are always skipped. Filtering occurs before storage and leaves forwarding, replies and billing unchanged.
4. After a call, select **查看回复** in **本次回复**. Switch to **输入与历史** for context, or use **详情 → 查看正文**. Team leads with access to individual call details still cannot read transcripts. Employee usage pages, lists, CSVs and audit records omit transcript text. The [audit log](http://127.0.0.1:27831/#audit) records changes to capture settings and access to transcripts.
5. Changing the selection or turning capture off skips in-flight calls that have yet to be saved. Existing transcripts remain unchanged. The gateway stores transcripts encrypted for **seven days**, blocks access at expiry and purges expired content at startup and every 15 minutes. Usage statistics remain. Built-in manual and automatic SQL backups omit transcripts and capture settings. Review the settings after restoring to an empty database.

Capture supports text from ChatGPT channels, Chat Completions, Responses and Messages, including streams. Failed or interrupted calls may contain only input or a partial reply. Input and output each have limits of **256 KiB and 512 fragments**. The gateway favors the most recent input and the beginning of the reply. It skips individual upstream JSON payloads larger than 8 MiB and flags the transcript as truncated.

Only supported text and tool fields are extracted. Structured images, private reasoning, tool definitions, request headers and embeddings are excluded. Token counts cannot be reconstructed from a transcript. Credential masking is best effort. Tool arguments and results can still expose personal information, source code or secrets. Restrict access to the gateway host and `.private/vault.key`.
