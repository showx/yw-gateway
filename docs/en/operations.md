# Operations and billing

**English** · [简体中文](../zh-CN/operations.md) · [YW Gateway](../../README.en.md)

[Service health](#service-health) · [LAN HTTPS](#lan-https) · [Billing](#budgets-and-billing) · [Commands and backups](#commands-and-backups) · [Integration tests](#integration-tests)

## Service health

Open [系统设置](http://127.0.0.1:27831/#settings) on the gateway host to check the watchdog heartbeat, restart count, daily SQL backup and LAN listener. The page refreshes these checks every 30 seconds while visible. The dashboard shows current faults in the console. Usage totals and employee warnings reflect the last query.

### Recover from an unexpected exit

Starting the gateway with `gateway.cmd start` or `gateway.cmd open` starts a local watchdog. After an unexpected exit it retries after 5, 15, 30, 60 and 120 seconds. Five consecutive failures or a change to the installation files pauses recovery. Five minutes of stable operation resets the failure count.

Run `.\gateway.cmd status` to check for a pause. Inspect `logs/` and MySQL, fix the underlying problem, then run `.\gateway.cmd start`. The watchdog respects manual shutdowns and leaves running processes alone, even if they stall. Launching the executable directly skips both the watchdog and scheduled backups.

### Investigate an unavailable channel

For API key channels, three consecutive connection failures temporarily suspend the channel. Three consecutive service errors for the same upstream model suspend that model. In [上游渠道](http://127.0.0.1:27831/#channels), filter by **近期故障** to review recent failures.

After 30 seconds the gateway lets one real request through to test recovery. Further failures extend the delay to a maximum of five minutes. If all candidates are suspended, the gateway returns HTTP 503 with `Retry-After`. Recovery checks generate no extra billable requests. Restarting the gateway clears the in-memory failure state.

## LAN HTTPS

Set the super administrator password on the gateway host before sharing access. In `config.yaml`, set `lan_ip` to the host’s private IPv4 address. See [client configuration](api.md#client-configuration) for network and firewall checks.

1. Place the PEM certificate chain in `.private/lan.crt`, server certificate first. The IP subject alternative name must cover `lan_ip`. Confirm that clients trust the chain.
2. Place the matching PEM private key in `.private/lan.key`. Restrict access to both files.
3. Set `lan_tls: true`, restart the gateway and copy the HTTPS address from **系统设置**. The port stays the same.

Invalid certificates disable the LAN listener at startup. Local administration remains available over loopback. Restart after replacing a certificate. The gateway leaves system trust and firewall rules unchanged.

### Reuse the usage certificate

If the dedicated usage listener already has a [current certificate](codex.md#windows-browser-trust-and-certificate-rotation), the main port can reuse its identity and signed OCSP responses. Back up the installation, keep `lan_ip`, `port` and `usage_port` unchanged, apply these settings and restart during a quiet period.

```yaml
lan_tls: true
lan_tls_use_usage_cert: true
lan_http_compat: false  # Enable only if legacy clients still require HTTP.
```

A missing, invalid, revoked or legacy common-name certificate prevents the main TLS listener from starting. The gateway will neither issue a replacement automatically for that port nor fall back to HTTP.

### Keep older HTTP clients working

With `lan_http_compat: true`, the main port accepts HTTP and HTTPS for chat, MCP, health checks, the setup guide, personal usage and both consoles. Clients choose the protocol. There is no redirect.

- **HTTP exposes passwords, sessions, keys and content in plaintext.** Use HTTPS or local loopback for administration. Sign in separately on each protocol.
- The guide, generated settings and usage package follow the LAN protocol used to access them. Loopback access defaults to HTTPS for LAN links. Employee authorization and the Codex monthly usage endpoint still require HTTPS on the LAN. Existing dedicated port links continue to work.
- Existing HTTP chat clients need no changes. To migrate, verify certificate trust and change the scheme to `https` in `base_url` and the relevant MCP URLs. Keep the paths, port, key and model. Save the provider settings in CC Switch if applicable.
- **运行保障** shows the last LAN HTTP API request since startup, including failed authentication attempts. Restarting clears the timestamp. This indicator never disables either protocol.

## Budgets and billing

### When a request starts

All keys for one employee share a budget. The request start time determines the calendar day, week starting Monday and month in Shanghai time. A lifetime limit can also apply. By default, `concurrency` in `config.yaml` allows five concurrent requests per employee. ChatGPT channels also enforce a shared [per-account limit](administration.md#rate-limits-and-alerts) of two by default. Exceeding a budget or concurrency limit returns HTTP 429.

The gateway reserves funds per employee before forwarding. It estimates input from the size of the request body plus a margin. It uses the client’s maximum output token count, or 4,096 if omitted. The reservation covers the most expensive candidate route and the highest applicable input, cache read or cache write rate. Large attachments can increase the temporary hold. The ChatGPT default reply size controls returned bytes separately.

### How the final charge is calculated

When the request ends, the gateway releases the hold and applies the actual channel’s rates to confirmed upstream usage. It never bills by the byte size of the request, Base64 data, history or output.

- Input and output are verified independently. A missing count can be inferred exactly from a total and the other count. A generation request with only a combined total incurs no charge.
- Invalid cache counts, including counts above total input, prevent an input charge. Confirmed output still counts. When the provider reports total input without cache details, the regular input rate applies.
- **Total input includes cache reads and writes.** For OpenAI-compatible APIs the gateway splits these amounts out of total input. For Anthropic Messages it adds the separately reported counts to regular input to obtain the total.

Multiply ordinary input, cache reads, cache writes and output by their respective USD rates per million tokens. Sum the four products, divide by one million and round once to nine decimal places. The log and CSV retain the rates used for that request.

Blank cache prices use [ratios by upstream model ID](../../pricing.go). For GPT-6.1 Sol and Terra, GPT-6.2 Sol and Astra, and GPT-6.3 Astra, the default read and write rates are 5% and 125% of the channel’s input price. Unrecognized IDs use the regular input rate. Override either price independently, enter zero to waive it or clear the field to restore automatic pricing.

For example, take a GPT-6.3 Astra channel configured at USD 8 per million input tokens and USD 40 per million output tokens.

| Component | Tokens | USD per million | Charge in USD |
| --- | ---: | ---: | ---: |
| Regular input | 10,000 | 8.00 | 0.080 |
| Cache reads | 90,000 | 0.40 | 0.036 |
| Cache writes | 0 | 10.00 | 0.000 |
| Output | 1,000 | 40.00 | 0.040 |
| **Total** | | | **0.156** |

The gateway uses a single cache write rate regardless of duration. Compare with the provider invoice for separate charges such as tools and images.

### When a limit is reached

Since version 1.4, the gateway allocates the remaining budget in settlement order. It uses the periods in effect at request start and the limits configured at settlement. The smallest remaining applicable balance caps the employee charge. Administrators can review any difference between that amount and the calculated cost. Token counts remain intact and raising a limit never collects the difference retroactively.

Lowering a budget below the amount already used blocks new requests and leaves previous charges unchanged. **员工管理** highlights enabled employees at 80% of any configured budget.

After an unexpected restart, the gateway releases outstanding holds and records unfinished requests as HTTP 503 for review, without charging them. Previously settled requests keep their original charges. Open **调用日志 → 更多 → 费用核对** to [reconcile charges](api.md#usage-and-reconciliation), including interrupted calls, uncharged differences and upstream errors. A successful fallback can still leave a failed attempt to investigate. CSV exports include the calculated cost, difference and upstream billing flags.

## Commands and backups

Run these commands from the repository root under the Windows account that owns the installation.

| Command | Effect |
| --- | --- |
| `.\gateway.cmd start` | Start the dedicated MySQL instance and gateway. Repeated calls reuse running instances. |
| `.\gateway.cmd open` or `启动.cmd` | Start the services and open the local home page. |
| `.\gateway.cmd status` | Check MySQL, gateway health and watchdog status. |
| `.\gateway.cmd backup` or `备份.cmd` | Write a manual SQL backup to `.private\backups`. |
| `.\gateway.cmd stop` | Stop the gateway and leave MySQL running. |
| `.\gateway.cmd stop-all` or `停止.cmd` | Wait for requests to finish, then stop the gateway and its dedicated MySQL instance. |
| `.\gateway.cmd build` or `build.cmd` | After you stop the gateway, install frontend dependencies, build Vue, run Go tests and compile the executable. |

### MySQL options

The default installation uses the binaries in `%ProgramFiles%\MySQL\MySQL Server 8.0\bin`, a private data directory at `.private\mysql-data` and database `yw_gateway` on `127.0.0.1:27832`. The scripts leave the default MySQL port available and do not register a Windows service. Start the gateway again after rebooting.

To use an existing local MySQL server, **before the first launch** copy [config.example.yaml](../../config.example.yaml) to `config.yaml`, then run `.\scripts\mysql.ps1 init-existing -ExistingPort 3306`. Supply administrator credentials at the prompt to create a new database and dedicated user. The script refuses to overwrite an initialized installation. Shutdown commands leave the external server running.

### Protect recovery data

The watchdog checks for a daily backup at startup and every 15 minutes. It writes `.private/backups/yw_auto_YYYYMMDD.sql` using the Shanghai date and retries failures on the next check. It checks the schema, dump completion marker and file hash. A successful backup retains the most recent 14 calendar days of automatic backups. Manual backups are kept separately.

Backups run only while the gateway is running. Keep a protected copy off the host and make an extra manual backup before an upgrade or a large batch change.

- The built-in SQL dump excludes conversation transcripts, transcript settings and portal sessions. Restore it into an empty, isolated database. Never overwrite a live database or use production credentials in a demo.
- Save the matching `.private/vault.key`, database connection settings and `config.yaml` separately. The local ChatGPT authorization directory and LAN certificates and keys are outside the SQL dump. Protect these files or arrange to authorize accounts again.
- Restrict `.private` to the Windows account running the gateway. The gateway encrypts upstream keys with AES-GCM, stores digests of employee keys and hashes administrator passwords with bcrypt. Never distribute the installation directory.

## Integration tests

The Go backend uses Gin and GORM. It embeds the Vue 3, TypeScript and Element Plus frontend with `go:embed`. A built installation runs without Go, Node.js, Docker, Redis or PostgreSQL. Startup logs are in `logs/`.

> [!WARNING]
> Integration tests rebuild tables in `yw_gateway_test`. Use a separate development checkout and its dedicated MySQL instance. Keep tests away from the production database and run suites that share a test database sequentially.

Build the frontend and start the dedicated MySQL instance with `.\scripts\mysql.ps1 start` first. In PowerShell, run the following from the repository root. These tests use local mock providers.

```powershell
.\scripts\testdb.ps1
if (-not $?) { throw 'Test database setup failed' }
$env:YW_TEST_MYSQL = '1'
try {
    go vet -tags nomsgpack ./...
    if ($LASTEXITCODE -ne 0) { throw 'Go vet failed' }
    go test -tags nomsgpack -count=1 ./...
    if ($LASTEXITCODE -ne 0) { throw 'Integration tests failed' }
    .\scripts\test-restore.ps1
} finally { Remove-Item Env:YW_TEST_MYSQL }
```

The restore check uses a restricted test account and a temporary table of synthetic charges. Run the integration suite first to create the schema. The watchdog and backup checks in [test-watchdog.ps1](../../scripts/test-watchdog.ps1) and [test-auto-backup.ps1](../../scripts/test-auto-backup.ps1) use disposable directories.

In `frontend`, run `node --test tests/*.test.mjs` with Node.js 24 for offline checks. Go tests use simulated sign-ins by default. Set `YW_CHECK_OAUTH=1` for the Codex browser flow check or `YW_CHECK_DEVICE=1` for the device code protocol check. The device check requires network access. Neither check submits personal login credentials.

To exercise tool calls, use an installed Codex CLI, the dedicated test database prepared above and the loopback-only mock model. The tests use temporary directories and require no live account. They cover attachments, image edits through MCP, search results in the same turn and the isolated tool adapter.

```powershell
$env:YW_CHECK_CODEX_TOOLS = '1'
$env:YW_TEST_MYSQL = '1'
try {
    go test -tags nomsgpack -run '^Test(ChatGPTToolsCLI|NativeCodexClientCLI|NativeEmployeeToolsMySQL)$' -count=1 -v .
} finally {
    Remove-Item Env:YW_CHECK_CODEX_TOOLS
    Remove-Item Env:YW_TEST_MYSQL
}
```
