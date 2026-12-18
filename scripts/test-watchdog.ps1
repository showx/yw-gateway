# Windows PowerShell 5.1 integration check. Only the disposable project
# below is used. It has a loopback-only Go stub and no MySQL credentials.
$ErrorActionPreference='Stop'
Set-StrictMode -Version Latest
$name='.watchdog-test-'+[guid]::NewGuid().ToString('N')
$root=Join-Path $PSScriptRoot $name
$scripts=Join-Path $root 'scripts'
$privateDir=Join-Path $root '.private'
$shell=Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
$entry=Join-Path $scripts 'gateway.ps1'
$stub=Join-Path $root 'yw-gateway.exe'
$statusPath=Join-Path $privateDir 'watchdog.json'
$workerPath=Join-Path $privateDir 'gateway.pid'
$crashPath=Join-Path $privateDir 'test-crash'
$failedPath=Join-Path $privateDir 'db-failed'
$backupPath=Join-Path $privateDir 'backup-ran'
$watchers=@()

function Invoke-Fixture([string]$Action) {
    & $shell -NoProfile -NonInteractive -ExecutionPolicy RemoteSigned -File $entry $Action
    if ($LASTEXITCODE -ne 0) { throw "Failed: $Action" }
}
function Read-Fixture {
    for ($i=0; ; $i++) {
        try { return [IO.File]::ReadAllText($statusPath) | ConvertFrom-Json }
        catch [IO.IOException] {
            if ($i -ge 5) {throw}
            Start-Sleep -Milliseconds 50
        }
    }
}
function Wait-Fixture([scriptblock]$Condition,[int]$Seconds=20) {
    $timer=[Diagnostics.Stopwatch]::StartNew()
    while ($timer.Elapsed.TotalSeconds -lt $Seconds) {
        if (& $Condition) {return}
        Start-Sleep -Milliseconds 250
    }
    throw "Timed out: $Condition"
}
function Confirm-Stopped {
    if (Test-Path -LiteralPath $workerPath) {throw 'Worker is still active.'}
    if ((Read-Fixture).state -ne 'stopped') { throw 'Watchdog still armed.' }
    Wait-Fixture { !($watchers | Where-Object {Get-Process -Id $_ -ErrorAction SilentlyContinue}) } 8
}

[void][IO.Directory]::CreateDirectory($scripts)
[void][IO.Directory]::CreateDirectory($privateDir)
try {
    Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'gateway.ps1') -Destination $entry
    # Exercise all retry states without a four-minute wait.
    $source=[IO.File]::ReadAllText((Join-Path $PSScriptRoot 'watchdog.ps1'))
    [IO.File]::WriteAllText((Join-Path $scripts 'watchdog.ps1'),$source.Replace('@(5,15,30,60,120)','@(3,1,1,1,1)'))
    [IO.File]::WriteAllText((Join-Path $privateDir 'mysql.json'),'{}')
    @'
param($Action)
if ($Action -eq 'start' -and (Test-Path -LiteralPath '.private\db-failed')) {throw 'fake outage'}
if ($Action -eq 'stop') { [IO.File]::WriteAllText((Join-Path (Get-Location) '.private\db-stopped'),'yes') }
'@ | Set-Content -LiteralPath (Join-Path $scripts 'mysql.ps1') -Encoding Ascii
    @'
[IO.File]::WriteAllText((Join-Path (Get-Location) '.private\backup-ran'),'yes')
'@ | Set-Content -LiteralPath (Join-Path $scripts 'auto-backup.ps1') -Encoding Ascii
    $goFile=Join-Path $root 'worker.go'
    @'
package main
import ("fmt";"net";"net/http";"os";"strconv";"strings";"time")
func main() {
    raw,_:=os.ReadFile("config.yaml")
    sock,e:=net.Listen("tcp4","127.0.0.1:"+strings.TrimSpace(strings.TrimPrefix(string(raw),"port: ")))
    if e!=nil {panic(e)}
    defer sock.Close()
    pid:=strconv.Itoa(os.Getpid())
    os.WriteFile(".private/gateway.pid",[]byte(pid),0600)
    defer os.Remove(".private/gateway.pid")
    http.HandleFunc("/health",func(w http.ResponseWriter,r *http.Request){
        w.Header().Set("Content-Type","application/json")
        fmt.Fprint(w,`{"service":"yw-gateway","status":"ok"}`)
    })
    go http.Serve(sock,nil)
    for i:=0;i<2400;i++ {
        if os.Remove(".private/stop-"+pid)==nil {return}
        if os.Remove(".private/test-crash")==nil {os.Exit(3)}
        time.Sleep(50*time.Millisecond)
    }
}
'@ | Set-Content -LiteralPath $goFile -Encoding Ascii
    & go build -o $stub $goFile
    if ($LASTEXITCODE -ne 0) {throw 'Go stub build failed'}
    $socket=[Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback,0)
    $socket.Start()
    try { [IO.File]::WriteAllText((Join-Path $root 'config.yaml'),"port: $($socket.LocalEndpoint.Port)") }
    finally { $socket.Stop() }
    # Seed a different process ID. A stale PID cannot be a valid worker.
    [IO.File]::WriteAllText($workerPath,[string]$PID)
    Invoke-Fixture 'start'
    $first=Read-Fixture
    $watchers+=$first.watchdog_pid
    if ($first.worker_pid -eq $PID) {throw 'Accepted a stale PID'}
    Wait-Fixture {Test-Path -LiteralPath $backupPath}
    Invoke-Fixture 'start'
    $again=Read-Fixture
    if ($first.session -ne $again.session -or $first.worker_pid -ne $again.worker_pid) {throw 'Duplicate start'}
    Invoke-Fixture 'status'
    Write-Host 'PASS startup, backup trigger, stale PID, idempotent start'
    [IO.File]::WriteAllText($crashPath,'1')
    Wait-Fixture { $s=Read-Fixture; $s.state -eq 'running' -and $s.restart_count -eq 1 -and $s.worker_pid -ne $first.worker_pid }
    Invoke-Fixture 'status'
    Write-Host 'PASS automatic crash recovery'
    [IO.File]::WriteAllText($crashPath,'1')
    Wait-Fixture {(Read-Fixture).state -eq 'retrying'}
    Invoke-Fixture 'stop'
    # Stale PID files may remain after a hard crash.
    if ((Read-Fixture).state -ne 'stopped') {throw 'Stop ignored'}
    Wait-Fixture {!(Get-Process -Id $first.watchdog_pid -ErrorAction SilentlyContinue)}
    if ((Get-Process -Name 'yw-gateway' -ErrorAction SilentlyContinue | Where-Object {$_.Path -eq $stub})) {throw 'Restart after stop'}
    Write-Host 'PASS stop during pending recovery'
    Invoke-Fixture 'start'
    $watchers+=(Read-Fixture).watchdog_pid
    [IO.File]::WriteAllText($failedPath,'1')
    [IO.File]::WriteAllText($crashPath,'1')
    Wait-Fixture {(Read-Fixture).state -eq 'paused'} 32
    if ((Read-Fixture).restart_count -ne 5 -or (Read-Fixture).pause_reason -ne 'retry_limit') {throw 'Wrong restart count'}
    Remove-Item -LiteralPath $failedPath
    Write-Host 'PASS outage backoff and retry limit'
    Invoke-Fixture 'start'
    $watchers+=(Read-Fixture).watchdog_pid
    Wait-Fixture {(Read-Fixture).state -eq 'running'}
    Invoke-Fixture 'stop-all'
    Confirm-Stopped
    if (!(Test-Path -LiteralPath (Join-Path $privateDir 'db-stopped'))) {throw 'DB stop skipped'}
    Write-Host 'PASS manual resume and graceful stop-all'
    Invoke-Fixture 'start'
    $watchers+=(Read-Fixture).watchdog_pid
    [IO.File]::WriteAllText($crashPath,'1')
    Wait-Fixture {(Read-Fixture).state -eq 'retrying'}
    [IO.File]::AppendAllText($stub,'changed fixture')
    Wait-Fixture {(Read-Fixture).state -eq 'paused'}
    if ((Read-Fixture).restart_count -ne 0 -or (Read-Fixture).pause_reason -ne 'installation') {throw 'Unexpected binary launch'}
    Write-Host 'PASS binary replacement requires explicit start'
} finally {
    if (Test-Path -LiteralPath $statusPath) {
        if ((Read-Fixture).state -ne 'stopped') {Invoke-Fixture 'stop'}
        Wait-Fixture { !($watchers | Where-Object {Get-Process -Id $_ -ErrorAction SilentlyContinue}) } 10
    }
    $resolved=(Resolve-Path -LiteralPath $root).Path
    if ((Split-Path -Parent $resolved) -ne $PSScriptRoot -or (Split-Path -Leaf $resolved) -ne $name -or
        ([IO.File]::GetAttributes($resolved) -band [IO.FileAttributes]::ReparsePoint)) {throw 'Invalid test path'}
    Remove-Item -LiteralPath $resolved -Recurse -Force
}
