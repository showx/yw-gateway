[CmdletBinding()]
param(
    [ValidateSet('start','open','status','stop','stop-all','backup','build','watchdog')]
    [string]$Action='start',
    [guid]$Session=[guid]::Empty
)
$ErrorActionPreference='Stop'
Set-StrictMode -Version Latest
$project=Split-Path -Parent $PSScriptRoot
$exe=Join-Path $project 'yw-gateway.exe'
$privateDir=Join-Path $project '.private'
$pidFile=Join-Path $privateDir 'gateway.pid'
$mysqlScript=Join-Path $PSScriptRoot 'mysql.ps1'
Set-Location -LiteralPath $project
. (Join-Path $PSScriptRoot 'watchdog.ps1')

function Get-YWProcess {
    # A PID may be stale or recycled. Also handle the short startup interval
    # before the process has registered its PID, or a missing PID file.
    if (Test-Path -LiteralPath $pidFile) {
        $number=0
        try { [void][int]::TryParse([IO.File]::ReadAllText($pidFile).Trim(),[ref]$number) } catch [IO.IOException] {}
        if ($number -gt 0) {
            $worker=Get-Process -Id $number -ErrorAction SilentlyContinue
            if ($worker -and $worker.Path -eq $exe) {return $worker}
        }
    }
    Get-Process -Name 'yw-gateway' -ErrorAction SilentlyContinue | Where-Object { $_.Path -eq $exe } | Select-Object -First 1
}
function Initialize-YWConfig {
    $target=Join-Path $project 'config.yaml'
    if (Test-Path -LiteralPath $target -PathType Leaf) {return}
    # Build and status can create lock files even before the first launch.
    $prior=Get-ChildItem -LiteralPath $privateDir -Force | Where-Object {
        $_.Name -notin 'gateway-control.lock','mysql.lock'
    } | Select-Object -First 1
    if ($prior) {
        throw '检测到已有本机数据，但缺少 config.yaml。请恢复原配置，或核对 config.example.yaml 后手动复制为 config.yaml。'
    }
    $sample=Join-Path $project 'config.example.yaml'
    if (!(Test-Path -LiteralPath $sample -PathType Leaf)) {
        throw '缺少 config.yaml 和 config.example.yaml，请从完整源码恢复配置示例。'
    }
    [IO.File]::Copy($sample,$target,$false)
    Write-Host '首次启动已生成 config.yaml。默认仅本机可用。'
}
function Get-YWAddress {
    if (!(Test-Path -LiteralPath (Join-Path $project 'config.yaml') -PathType Leaf)) {
        throw '缺少 config.yaml，请检查本地配置文件。'
    }
    $text=[IO.File]::ReadAllText((Join-Path $project 'config.yaml'))
    if ($text -notmatch '(?m)^port:\s*(\d+)\b') {throw '请检查 config.yaml 端口。'}
    return ('http://127.0.0.1:' + $Matches[1])
}
function Test-YWHealth {
    param([string]$Address)
    try{
        $r=Invoke-RestMethod -Uri "$Address/health" -TimeoutSec 2
        return ($r.service -eq 'yw-gateway' -and $r.status -eq 'ok')
    }catch{return $false}
}
function Start-YWProcess {
    param([string]$Address)
    $worker=Get-YWProcess
    if (!$worker) {
        $logs=Join-Path $project 'logs'
        [void][IO.Directory]::CreateDirectory($logs)
        $log=Join-Path $logs ('gateway-' + (Get-Date -Format 'yyyyMMdd-HHmmssfff') + '.log')
        $worker=Start-Process -FilePath $exe -WorkingDirectory $project -WindowStyle Hidden -PassThru -RedirectStandardError $log
        $timer=[Diagnostics.Stopwatch]::StartNew()
        do {
            Start-Sleep -Milliseconds 250
            if ($worker.HasExited) {throw "网关启动失败，请查看 $log"}
            if ((Test-Path -LiteralPath $pidFile) -and (Test-YWHealth $Address)) {return $worker}
        } while ($timer.Elapsed.TotalSeconds -lt 25)
    }
    if (!(Test-YWHealth $Address)) {throw "请核对端口配置及 logs 目录。$Address/health 未就绪。"}
    return $worker
}
function Stop-YWProcess {
    $worker=Get-YWProcess
    if (!$worker) {Write-Host '网关未运行。';return}
    $stopPath=Join-Path $project ('.private\stop-' + $worker.Id)
    [IO.File]::WriteAllText($stopPath,'stop')
    if (!$worker.WaitForExit(35000)){throw '网关仍在等待运行中的请求，稍后请重新查看状态。'}
    Write-Host '网关已停止。'
}
function Build-YWGateway {
    if (Get-YWProcess) {throw '请先停止网关再构建，防止替换运行中的文件。'}
    Push-Location (Join-Path $project 'frontend')
    try {
        & npm.cmd ci --no-fund --no-audit
        if ($LASTEXITCODE) {throw '前端依赖安装失败。'}
        & npm.cmd run build
        if ($LASTEXITCODE) {throw '管理界面构建失败。'}
    } finally {Pop-Location}
    & go test -tags nomsgpack ./...
    if ($LASTEXITCODE) {throw 'Go 测试未通过。'}
    & go build -tags nomsgpack -trimpath -ldflags '-s -w' -o $exe .
    if ($LASTEXITCODE) {throw '网关编译失败。'}
    Write-Host "已构建 $exe"
}
try {
    switch ($Action) {
        'watchdog' {Invoke-YWWatchdog $Session;return}
        'backup' {& $mysqlScript backup;return}
        'status' {
            $guard=Get-YWWatchdog
            if ($guard -and $guard.PSObject.Properties['state'] -and $guard.state -eq 'paused') {
                if ($guard.PSObject.Properties['pause_reason'] -and $guard.pause_reason -eq 'installation') {
                    Write-Warning '程序已更换或缺少安装文件，自动恢复已暂停。确认程序和数据库配置后执行 gateway.cmd start。'
                } else {
                    Write-Warning '连续恢复失败，自动恢复已暂停。请核对数据库和 logs 目录，排除故障后执行 gateway.cmd start。'
                }
            } elseif (Test-YWWatchdog $guard) {
                if ($guard.state -eq 'retrying') {Write-Warning "网关异常退出，正在自动恢复，已尝试 $($guard.restart_count) 次。"}
                else {Write-Host '异常退出自动恢复已启用。'}
            } else {Write-Warning '自动恢复未启用，执行 gateway.cmd start 即可启用。'}
            & $mysqlScript status
            $address=Get-YWAddress
            if ((Get-YWProcess) -and (Test-YWHealth $address)) {Write-Host "网关已就绪 $address"}
            else {throw '网关未启动或健康检查未通过。'}
            return
        }
    }
    $control=Enter-YWControl
    try {
        if ($Action -in 'stop','stop-all') {
            Stop-YWWatchdog
            Stop-YWProcess
            if ($Action -eq 'stop-all') {& $mysqlScript stop}
            return
        }
        if ($Action -eq 'build') {
            if (Get-YWProcess) {throw '请先停止网关再构建，防止替换运行中的文件。'}
            Stop-YWWatchdog
            Build-YWGateway
            return
        }
        if (!(Test-Path -LiteralPath $exe)) {throw '缺少 yw-gateway.exe，请执行 build.cmd。'}
        Initialize-YWConfig
        $address=Get-YWAddress
        & $mysqlScript start
        $worker=Start-YWProcess $address
        Start-YWWatchdog $worker
    } finally { $control.Dispose() }
    Write-Host "管理后台 $address"
    if ($Action -eq 'open'){Start-Process -FilePath $address}
}catch{Write-Host $_.Exception.Message -ForegroundColor Red;exit 1}
