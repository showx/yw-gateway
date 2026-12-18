# Run entirely in a new directory with a simulated MySQL process and fabricated SQL.
[CmdletBinding()]
param()
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

$workspace = [IO.Path]::GetFullPath($PSScriptRoot)
$fixture = Join-Path $workspace ('backup-fixture-' + [Guid]::NewGuid().ToString('N'))
$scripts = Join-Path $fixture 'scripts'
$testDir = Join-Path $fixture '.private'
$data = Join-Path $testDir 'backups'
$entry = Join-Path $scripts 'auto-backup.ps1'
$stateFile = Join-Path $testDir 'auto-backup.json'
$attempts = Join-Path $testDir 'attempts'
$today = [DateTimeOffset]::UtcNow.ToOffset([TimeSpan]::FromHours(8)).Date
$invariant = [Globalization.CultureInfo]::InvariantCulture
$target = Join-Path $data ('yw_auto_' + $today.ToString('yyyyMMdd',$invariant) + '.sql')
$old = Join-Path $data ('yw_auto_' + $today.AddDays(-14).ToString('yyyyMMdd',$invariant) + '.sql')
$keeper = Join-Path $data ('yw_auto_' + $today.AddDays(-13).ToString('yyyyMMdd',$invariant) + '.sql')
$manual = Join-Path $data 'yw_gateway_20100101_085025_012.sql'
$copy = Join-Path $data 'yw_auto_20100101.sql.extra'
$badDate = Join-Path $data 'yw_auto_20100230.sql'
$mock = @'
param([string]$Action, [switch]$FunctionsOnly)
. (Join-Path $PSScriptRoot 'mysql-core.ps1') -Action backup -FunctionsOnly -Bin $PSScriptRoot
$client = $PSCommandPath
function Invoke-MySqlCommand([int]$Port,[string]$User,[string]$Password,[string]$Sql,[string]$DumpPath) {
    if (!$DumpPath) { return '1' }
    [IO.File]::AppendAllText((Join-Path $privateDir 'attempts'), '1')
    $mode = [IO.File]::ReadAllText((Join-Path $privateDir 'mode'))
    if ($mode -eq 'error') { throw 'do-not-leak-this-fake-secret' }
    if ($mode -eq 'slow') { Start-Sleep -Milliseconds 1800 }
    $dump = @(
        '-- MySQL dump 10.13 Distrib 8.0.32, for Win64'
        '-- Host: 127.0.0.1    Database: yw_gateway'
        'CREATE TABLE `admins` ('
        '  `id` bigint unsigned NOT NULL'
        ');'
        ('-- ' + ('x' * 10000))
        '-- Dump completed on 2026-01-01  8:47:00'
    ) -join "`r`n"
    if ($mode -eq 'truncated') { $dump = $dump.Substring(0,$dump.Length-10) }
    if ($mode -eq 'wrongdb') { $dump = $dump.Replace('yw_gateway','yw_gateway_test') }
    [IO.File]::WriteAllText($DumpPath,$dump,$utf8)
}
'@

function Assert-BackupTest([bool]$Condition,[string]$Description) {
    if (!$Condition) { throw "Backup check failed - $Description" }
}
function Start-MockBackup([string]$Mode) {
    [IO.File]::WriteAllText((Join-Path $testDir 'mode'), $Mode)
    $shell = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
    return Start-Process -FilePath $shell -WindowStyle Hidden -WorkingDirectory $fixture -PassThru -ArgumentList @(
        '-NoProfile', '-NonInteractive', '-ExecutionPolicy', 'RemoteSigned', '-File', ('"' + $entry + '"')
    )
}
function Wait-MockBackup($Process,[int]$Expected) {
    if (!$Process.WaitForExit(20000)) { throw 'Simulated backup timed out' }
    if ($Process.ExitCode -ne $Expected) { throw "Simulated backup returned $($Process.ExitCode), expected $Expected" }
}
function Test-MockState([string]$Status) {
    $json = [IO.File]::ReadAllText($stateFile)
    Assert-BackupTest ($json -notmatch 'do-not-leak-this-fake-secret') 'credentials in status'
    $obj = $json | ConvertFrom-Json
    Assert-BackupTest ($obj.status -eq $Status) "unexpected status $($obj.status)"
    Assert-BackupTest ($json -match '"checked_at":"[^"]+\+08:00"') 'wrong time zone'
    if ($Status -eq 'ok') {
        Assert-BackupTest ($obj.sha256 -eq (Get-FileHash -LiteralPath $target -Algorithm SHA256).Hash) 'digest'
        Assert-BackupTest ($obj.size_bytes -eq (Get-Item -LiteralPath $target).Length) 'SQL size'
        Assert-BackupTest ($json -match '"last_success":"[^"]+\+08:00"') 'success timestamp'
    }
}

[void][IO.Directory]::CreateDirectory($fixture)
try {
    [void][IO.Directory]::CreateDirectory($scripts)
    [void][IO.Directory]::CreateDirectory($data)
    Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'mysql.ps1') -Destination (Join-Path $scripts 'mysql-core.ps1')
    Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'auto-backup.ps1') -Destination $entry
    [IO.File]::WriteAllText((Join-Path $scripts 'mysql.ps1'), $mock, [Text.Encoding]::UTF8)
    [IO.File]::WriteAllText((Join-Path $testDir 'mysql.json'), '{"host":"127.0.0.1","port":1,"database":"yw_gateway","user":"fixture","password":"mock"}')
    foreach ($path in @($manual,$keeper,$old,$copy,$badDate)) { [IO.File]::WriteAllText($path, 'preserve') }
    foreach ($mode in @('error','truncated','wrongdb')) {
        Wait-MockBackup (Start-MockBackup $mode) 1
        Test-MockState 'error'
        Assert-BackupTest (!(Test-Path -LiteralPath $target)) 'invalid SQL published'
        Assert-BackupTest (Test-Path -LiteralPath $old) 'pruning before successful backup'
        Assert-BackupTest (@(Get-ChildItem -LiteralPath $data -Filter '*.partial').Count -eq 0) 'leftover partial dump'
    }
    $first = Start-MockBackup 'slow'
    $second = Start-MockBackup 'slow'
    Wait-MockBackup $first 0
    Wait-MockBackup $second 0
    Test-MockState 'ok'
    Assert-BackupTest (!(Test-Path -LiteralPath $old)) 'expired file retained'
    foreach ($path in @($manual,$keeper,$copy,$badDate)) {
        Assert-BackupTest ([IO.File]::ReadAllText($path) -eq 'preserve') 'unrelated or recent file removed'
    }
    Wait-MockBackup (Start-MockBackup 'error') 0
    Test-MockState 'ok'
    Assert-BackupTest ([IO.File]::ReadAllText($attempts).Length -eq 4) 'same day or concurrent duplicate'
    $damaged = [IO.File]::ReadAllText($target).Replace('bigint','tamper')
    [IO.File]::WriteAllText($target,$damaged)
    Wait-MockBackup (Start-MockBackup 'ok') 0
    Test-MockState 'ok'
    Assert-BackupTest ([IO.File]::ReadAllText($attempts).Length -eq 5) 'damaged copy not repaired'
    Assert-BackupTest (@(Get-ChildItem -LiteralPath $data -Filter '*.invalid').Count -eq 1) 'damaged copy not preserved'
    # The manual command still creates a separate file after today's scheduled job.
    & {
        . (Join-Path $scripts 'mysql.ps1') -Action backup -FunctionsOnly
        Invoke-GatewayDatabase 6>$null
    }
    $newManual = @(Get-ChildItem -LiteralPath $data -Filter 'yw_gateway_*.sql' -File |
        Where-Object { $_.FullName -ne $manual })
    Assert-BackupTest ($newManual.Count -eq 1) 'manual backup naming'
    Assert-BackupTest ((Get-FileHash -LiteralPath $newManual[0].FullName).Hash -eq
        (Get-FileHash -LiteralPath $target).Hash) 'simulated manual export'
    [IO.File]::WriteAllText($stateFile, '{incomplete')
    Wait-MockBackup (Start-MockBackup 'error') 0
    Test-MockState 'ok'
    Assert-BackupTest ([IO.File]::ReadAllText($attempts).Length -eq 6) 'state recovery triggered an unnecessary dump'
    Write-Host 'PASS - failed command, truncated and wrong database, retry, overlapping runs, daily deduplication, 14-day retention, manual files, integrity, repair and state recovery.'
} finally {
    # Delete only files directly within the dedicated, uniquely named test directories.
    if ([IO.Path]::GetDirectoryName($fixture) -ne $workspace -or
        [IO.Path]::GetFileName($fixture) -cnotmatch '\Abackup-fixture-[a-f0-9]{32}\z') { throw 'Bad test directory' }
    foreach ($dir in @($data,$testDir,$scripts,$fixture)) {
        if (Test-Path -LiteralPath $dir -PathType Container) {
            foreach ($file in Get-ChildItem -LiteralPath $dir -File -Force) { Remove-Item -LiteralPath $file.FullName -Force }
            [IO.Directory]::Delete($dir,$false)
        }
    }
}
