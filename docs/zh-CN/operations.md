# 运行维护与计费

**简体中文** · [English](../en/operations.md) · [YW Gateway](../../README.md)

[运行保障](#运行保障) · [内网 HTTPS](#可选的局域网-https) · [额度与计费](#额度口径) · [启停与备份](#启停备份与开发) · [集成测试](#集成测试)

## 运行保障

在 [系统设置](http://127.0.0.1:27831/#settings) 查看守护心跳、重启次数、每日 SQL 备份和局域网监听状态。页面可见时每 30 秒检查一次。看板提示当前故障，调用统计与员工预警按上一次查询时的数据展示。提示仅在管理后台显示。

- 通过 `gateway.cmd start` 或 `open` 启动后，本机隐藏守护进程会监测网关退出。异常退出时分别等待 5、15、30、60、120 秒重试。连续失败 5 次或安装文件变化时暂停。稳定运行 5 分钟后重新计算连续失败次数。手动停机不会触发重启。不会自动终止仍在运行的慢请求或卡住的进程。可用 `gateway.cmd status` 检查，如已暂停，请先检查日志和数据库，解决故障后执行 `gateway.cmd start`。直接运行 EXE 不包含守护和备份。
- 对 API Key 渠道，连续 3 次连接失败会暂时跳过整个渠道，连续 3 次同一上游模型发生服务错误会暂时跳过该模型。初次暂停 30 秒，到期后用下一笔真实请求验证，每次只放行一笔。恢复失败逐次延长至最多 5 分钟。若所有候选都在暂停，返回 503 和 `Retry-After`。不发送额外付费请求。状态在内存中保存，重启后清空。可到 [上游渠道](http://127.0.0.1:27831/#channels) 筛选「近期故障」。
- 自动备份在守护启动时检查，之后每 15 分钟检查一次。按上海日期每天生成一份 `.private/backups/yw_auto_YYYYMMDD.sql`，失败后下轮重试，检查表结构、结束标记和当日文件哈希。成功后保留最近 14 个自然日的自动备份。手动备份单独保留。关闭电脑或网关时不执行。备份在同一台电脑上，无法防止整机或磁盘损坏。
- 网关导出的 SQL 来自业务库，不含对话正文、正文记录设置和后台登录会话。异机恢复需要在隔离的空库导入 SQL，配套保管并恢复 `.private/vault.key`、数据库连接配置和 `config.yaml`。ChatGPT 本机授权目录和局域网 HTTPS 证书、私钥也不在 SQL 中。请单独安全保存，必要时重新授权。不要将真实凭据导入演示环境或覆盖运行中的数据库。

### 可选的局域网 HTTPS

首次开放局域网访问前，先在网关本机设置管理员密码，并将 `config.yaml` 的 `lan_ip` 设为本机私有 IPv4 地址。详见[客户端地址](api.md#客户端)。

要启用 HTTPS，在 `.private/lan.crt` 放入受员工客户端信任的 PEM 格式证书链（服务器证书在前，IP SAN 覆盖 `lan_ip`），在 `.private/lan.key` 放入匹配的 PEM 私钥，妥善限制文件访问。将 `config.yaml` 中的 `lan_tls` 设为 `true` 并重启网关。客户端地址改为系统设置中显示的 `https://` 地址，端口不变。启动时证书无效会关闭局域网入口，回环管理页面仍可使用。更换证书后需重启。程序不修改系统信任或防火墙。

#### 复用余量证书与兼容 HTTP

已使用新版余量证书的网关可复用同一份身份和签名的 OCSP 状态。保持原 `lan_ip`、`port` 和 `usage_port`，在备份后修改下列配置并在空闲时重启。缺少证书、旧版通用名称证书、证书失效或停用时，主端口不会自动重新签发证书或降级为 HTTP。

```yaml
lan_tls: true
lan_tls_use_usage_cert: true
lan_http_compat: false  # 仅在必须保留 HTTP 客户端时改为 true
```

若将 `lan_http_compat` 设为 `true`，请注意以下行为。

1. 聊天、MCP、健康检查、接入指南、员工自查、团队工作台和管理后台均可在同一端口任选 HTTP 或 HTTPS。网关不强制跳转。内网 HTTP 和 HTTPS 使用各自的登录会话，切换协议后需要分别登录。HTTP 的密码、会话、Key 和内容为明文。管理操作建议使用 HTTPS 或网关本机回环地址。
2. 接入指南、后台生成的配置和余量包沿用访问时选择的内网协议。通过本机回环访问时，默认给出 HTTPS 内网地址。内网员工自助授权和 Codex 月度余量地址仍使用 HTTPS。原有独立端口链接继续可用。
3. HTTP 聊天无需安装证书或改动配置。选择 HTTPS 时请先确认客户端信任证书，再把服务商 `base_url` 和相关 MCP 地址的协议改为 `https`，保留原路径、端口、Key 与模型。使用 CC Switch 时在对应服务商内保存。
4. 「运行保障」显示本次启动后最后一次内网 HTTP API 请求时间。该值包含未通过鉴权的请求，重启后清空，不会自动关闭任一协议。

## 额度口径

- 以请求开始时间计入上海时区自然日、自然周（周一开始）、自然月以及累计额度。按员工加锁预留，所有 Key 合并计算，`config.yaml` 中的 `concurrency` 默认每人最多 5 个并发。使用 ChatGPT 授权渠道还须满足[每个账号的并发上限](administration.md#请求限制与用量告警)，默认每个账号 2 个。超额或超过并发限制返回 429。
- 预留按请求体字节数加余量估算输入，并使用客户端指定的最大输出，缺省为 4096 Token。按候选渠道中最高可能费用预留，输入侧取普通输入、缓存读取、缓存写入三者中的最高单价。ChatGPT 默认回复上限只控制返回字节数。大附件可能占用较高的临时预留，完成后释放预留，按实际渠道和上游返回的 usage 结算。
- 未收到 usage 时不按请求体、Base64、历史消息或回复字节数扣费。输入、输出分别核对，能用总量和另一项准确推算时照常结算。生成类请求仅有总量时无法分摊，整笔不扣。缓存明细无效或超过总输入时，输入侧不扣，仍结算已确认的输出。仅上报总输入且无缓存明细时，输入按普通价计算。
- **缓存读写已包含在总输入中。** OpenAI 兼容接口从总输入中拆出缓存，Anthropic Messages 将独立的读写量与普通输入相加得到总输入。费用为普通输入、缓存读取、缓存写入和输出各自的 Token 数乘对应单价，求和后除以一百万，整笔四舍五入至小数点后九位。日志和 CSV 保留当次单价，旧记录维持原金额。
- 缓存价格留空时按[上游模型 ID 的内置比例](../../pricing.go)计算，跟随该渠道的输入价。GPT-6.1 Sol / Terra、GPT-6.2 Sol / Astra 和 GPT-6.3 Astra 默认读价为输入价的 5%，写价为 125%。未匹配的模型沿用普通输入价。手动填写可分别覆盖，填 0 免费，清空恢复自动。以 GPT-6.3 Astra 每百万 Token 输入 8 美元、输出 40 美元为例，输入 10 万含缓存读取 9 万、输出 1,000，无缓存写入时，费用为 0.156 美元。这里按统一写价结算，不区分缓存时长，也不单列工具、图片等附加费。请同步核对上游账单。
- 1.4 起，按请求开始时所属周期、结算时的额度设置和结算顺序分配剩余额度。员工结算金额最多为日、周、月、累计各项有效额度的最小剩余值。按单价计算的费用等于员工结算金额加超额未扣部分。差额由管理员核对，不抹去 Token，也不会在提高额度后追扣。历史已结算记录保持原样。若下调额度到已用金额以下，旧账保留、后续请求被拦截。员工管理对任一周期已用达到 80% 的启用员工显示预警。
- 异常重启后，未完成的请求释放预留，记为 503 并进入待核对列表，不扣费。已结算记录不会重复扣款。看板或「调用日志 → 更多 → 费用核对」可查超额未扣、中断及上游异常等记录。即使备用渠道成功，前一次服务错误仍可能需要核对。筛选标识留作历史记录。CSV 同步列出差额、按单价计算的金额和上游费用标记。

## 启停、备份与开发

在仓库根目录执行以下命令。无需 Docker、Redis 或 PostgreSQL。运行时使用当前 Windows 用户、应用 EXE 和本机已安装的 MySQL 8.0。

| 命令 | 作用 |
|---|---|
| `.\gateway.cmd start` | 先启动独立 MySQL 再启动网关，重复执行不会另开实例 |
| `.\gateway.cmd open` 或双击「启动」 | 启动服务并打开本机首页 |
| `.\gateway.cmd status` | 检查数据库和网关健康状态 |
| `.\gateway.cmd backup` 或双击「备份」 | 导出业务库到 `.private\backups` |
| `.\gateway.cmd stop` | 只停止网关，保留数据库进程 |
| `.\gateway.cmd stop-all` 或双击「停止」 | 等待请求结束后停止本网关和专属 MySQL |
| `.\build.cmd` | 请先停止网关。脚本重新安装前端依赖、构建 Vue、执行 Go 单测并编译 EXE |

- 默认复用 `C:\Program Files\MySQL\MySQL Server 8.0\bin` 的程序文件。数据存放在 `.private\mysql-data`，库名 `yw_gateway`，只监听 `127.0.0.1:27832`。不会注册 Windows 服务。电脑重启后需双击启动。使用独立的数据目录，不占用默认 MySQL 端口。
- 使用现有本机 MySQL 实例时，首次启动前请先将 `config.example.yaml` 复制为 `config.yaml`，再执行 `.\scripts\mysql.ps1 init-existing -ExistingPort 3306`，使用交互凭据在已有 MySQL 中**新建**库和专用账号。已初始化的项目会拒绝覆盖配置。此模式下停止命令不关闭外部 MySQL。
- `.private` 只授予当前 Windows 账号访问。上游 Key 用 AES-GCM 加密，员工 Key 存摘要，管理员密码存 bcrypt 哈希。备份时除了 SQL，还须另行安全保管 `.private\vault.key`、`config.yaml` 和数据库连接配置，妥善保护所有副本。切勿将运行目录打包发给员工。建议升级或大批量更改前额外手动备份。
- 源码为 Go、Gin、GORM 和 Vue 3、TypeScript、Element Plus。Go 使用 go.mod 指定的工具链。前端构建产物由 go:embed 嵌入。运行时不需要 Node.js 或 Go。启动日志位于 `logs`。

### 集成测试

> [!WARNING]
> 测试会重建 `yw_gateway_test` 中的表。请使用独立开发目录和项目专用 MySQL，避免连接业务库或并行运行共用测试库的测试。

在仓库根目录构建前端，运行 `.\scripts\mysql.ps1 start` 启动独立 MySQL 后，使用 PowerShell 依次执行。测试通过本机模拟服务调用上游，无需真实厂商凭据。

```powershell
.\scripts\testdb.ps1
if (-not $?) { throw '测试库初始化失败' }
$env:YW_TEST_MYSQL = '1'
try {
    go vet -tags nomsgpack ./...
    if ($LASTEXITCODE -ne 0) { throw '静态检查失败' }
    go test -tags nomsgpack -count=1 ./...
    if ($LASTEXITCODE -ne 0) { throw '集成测试失败' }
    .\scripts\test-restore.ps1
} finally { Remove-Item Env:YW_TEST_MYSQL }
```

在 `frontend` 目录用 Node.js 24 运行 `node --test tests/*.test.mjs`，可离线检查登录链接、手动回调、授权恢复、余量和重置时间。Go 默认使用模拟登录，`YW_CHECK_OAUTH=1` 和 `YW_CHECK_DEVICE=1` 分别启用独立 Codex 浏览器与设备码协议检查，后者需联网。两者均不会提交个人登录凭据。

要离线验证工具调用，可在网关目录执行以下测试。它使用真实的本机 Codex CLI、独立临时目录和仅监听回环地址的模拟模型，不需要登录真实账号。`TestNativeCodexClientCLI` 使用上面准备的独立测试库，验证员工端附件、MCP 编辑和搜索结果能在同一轮对话中返回。`TestChatGPTToolsCLI` 覆盖原有的隔离工具适配器。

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

`test-restore.ps1` 使用 `yw_gateway_test` 的受限账号和新生成的模拟账单，在测试库中完成导出、回读与金额校验。测试仅使用独立的临时表，运行前需执行上面的集成测试以建立表结构。`scripts/test-watchdog.ps1` 和 `scripts/test-auto-backup.ps1` 在临时目录中模拟启动、恢复和备份故障。
