# 参与 YW Gateway 开发

项目采用 [MIT 许可证](LICENSE)。请从 `main` 创建分支。一个拉取请求集中解决一个问题，并说明复现步骤、预期结果、实际验证和未覆盖的场景。涉及计费、权限或故障恢复时，请提供能复现原问题的测试。

## 本地检查

在仓库根目录使用 PowerShell。准备 Node.js 24 和 [go.mod](go.mod) 指定的 Go 工具链。Go 在编译时嵌入管理界面，全新检出后须先构建前端。

```powershell
npm.cmd --prefix frontend ci --no-audit --no-fund
npm.cmd --prefix frontend run build
go vet -tags nomsgpack ./...
go test -tags nomsgpack -count=1 ./...
```

具备支持 cgo 的 C 编译器时，可运行 `go test -race -tags nomsgpack -count=1 ./...`。修改启动、备份或恢复脚本时，运行相应的 Windows PowerShell 5.1 模拟测试。

```powershell
powershell.exe -NoProfile -NonInteractive -ExecutionPolicy RemoteSigned -File .\scripts\test-first-run.ps1
powershell.exe -NoProfile -NonInteractive -ExecutionPolicy RemoteSigned -File .\scripts\test-auto-backup.ps1
powershell.exe -NoProfile -NonInteractive -ExecutionPolicy RemoteSigned -File .\scripts\test-watchdog.ps1
```

[CI](.github/workflows/ci.yml) 在推送到 `main` 和向 `main` 提交拉取请求时检查已跟踪文件、前端、Go、Windows 编译和上述脚本。默认关闭需要本地 MySQL 或真实 Codex 授权的测试。

## 独立 MySQL 集成测试

**测试会重建 `yw_gateway_test` 中的表。** 仅在专用开发目录中操作，使用项目的本机独立 MySQL 实例。不要将测试连接指向业务库，也不要并行运行共享该库的测试。完成前端构建并安装 MySQL 8.0 后，依次执行以下命令，每步成功后再继续。

```powershell
.\scripts\mysql.ps1 start
.\scripts\testdb.ps1
$env:YW_TEST_MYSQL = '1'
try {
    go test -tags nomsgpack -count=1 ./...
    if ($LASTEXITCODE -ne 0) { throw '集成测试失败' }
    .\scripts\test-restore.ps1
} finally {
    Remove-Item Env:YW_TEST_MYSQL
}
```

恢复演练只导出并回读测试库中新建的模拟账单表。不要导入真实备份。

## 提交前检查

可在本仓库运行 `git config --local core.hooksPath .githooks` 启用本地提交检查。请先确认不会覆盖你自己的钩子路径。钩子使用 PowerShell 7 或 Windows PowerShell。规则只能识别部分敏感格式，仍需人工复核。

- 暂存准备提交的修改后，在仓库根目录运行 `.\scripts\check-public.ps1`，扫描整个 Git 索引。若检测到敏感信息，请先移出暂存区并清理，再重新检查。
- 运行 `git status --short`、`git diff --cached --stat` 和 `git diff --cached`，逐项检查文件名与内容。
- 配置变动只提交脱敏后的 [示例配置](config.example.yaml)。请勿提交 `config.yaml`、`.private/`、环境变量文件、数据库、备份、日志、证书私钥、构建产物或本机编辑器设置。
- 问题描述、截图和测试样例使用虚构数据。删除员工身份、内网地址、API Key、Cookie、令牌和完整授权回调地址。若凭据已经泄露，请立即撤销或轮换。
