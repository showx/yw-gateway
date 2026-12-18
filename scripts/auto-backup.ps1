# Windows PowerShell 5.1. The guardian runs this in a separate process.
[CmdletBinding()]
param()
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
. (Join-Path $PSScriptRoot 'mysql.ps1') -Action backup -FunctionsOnly

$shanghai = [TimeSpan]::FromHours(8)
$culture = [Globalization.CultureInfo]::InvariantCulture
$backupDir = Join-Path $privateDir 'backups'
$statePath = Join-Path $privateDir 'auto-backup.json'
$lockPath = Join-Path $privateDir 'auto-backup.lock'
$state = [ordered]@{
    status = 'running'; checked_at = ''; last_success = ''; size_bytes = [long]0
    error = ''; sha256 = ''; file = ''
}

function Assert-BackupLocation([string]$Path) {
    if ((Test-Path -LiteralPath $Path) -and
        ((Get-Item -LiteralPath $Path -Force).Attributes -band [IO.FileAttributes]::ReparsePoint)) {
        throw '备份位置不能使用符号链接。'
    }
}

function Write-BackupState([string]$Status, [string]$Message = '') {
    $state.status = $Status
    $state.error = $Message
    $state.checked_at = [DateTimeOffset]::UtcNow.ToOffset($shanghai).ToString('o', $culture)
    $temp = "$statePath.$([Guid]::NewGuid().ToString('N')).tmp"
    try {
        [IO.File]::WriteAllText($temp, ($state | ConvertTo-Json -Compress), $utf8)
        if ([IO.File]::Exists($statePath)) {
            [IO.File]::Replace($temp, $statePath, [NullString]::Value)
        } else {
            [IO.File]::Move($temp, $statePath)
        }
    } finally {
        if (Test-Path -LiteralPath $temp) { Remove-Item -LiteralPath $temp -Force }
    }
}

function Remove-ExpiredDailyDumps([datetime]$Today) {
    # Never match manual yw_gateway_*.sql files, copies, directories or links.
    $oldest = $Today.AddDays(-13)
    Assert-BackupLocation $backupDir
    foreach ($item in Get-ChildItem -LiteralPath $backupDir -Filter 'yw_auto_*.sql*' -File) {
        if (($item.Attributes -band [IO.FileAttributes]::ReparsePoint) -or
            $item.Name -cnotmatch '\Ayw_auto_([0-9]{8})\.sql(?:\.[a-f0-9]{32}\.(?:invalid|partial))?\z') { continue }
        $date = [datetime]::MinValue
        if ([datetime]::TryParseExact($Matches[1], 'yyyyMMdd', $culture, [Globalization.DateTimeStyles]::None, [ref]$date) -and
            $date -lt $oldest -and $item.DirectoryName -eq $backupDir) {
            Remove-Item -LiteralPath $item.FullName -ErrorAction Stop
        }
    }
}

function Invoke-DailyBackup {
    $today = [DateTimeOffset]::UtcNow.ToOffset($shanghai).Date
    $day = $today.ToString('yyyyMMdd', $culture)
    $name = "yw_auto_$day.sql"
    $path = Join-Path $backupDir $name
    Assert-BackupLocation $statePath
    if ([IO.File]::Exists($statePath)) {
        try {
            $last = [IO.File]::ReadAllText($statePath, $utf8) | ConvertFrom-Json
            if ($last.file -cmatch '\Ayw_auto_[0-9]{8}\.sql\z' -and $last.sha256 -match '\A[a-f0-9]{64}\z') {
                $state.last_success = ([DateTimeOffset]$last.last_success).ToOffset($shanghai).ToString('o', $culture)
                $state.size_bytes = [long]$last.size_bytes
                $state.sha256 = [string]$last.sha256
                $state.file = [string]$last.file
            }
        } catch { } # Recover a missing or damaged status from the published SQL file.
    }

    $failure = '无法检查自动备份，请检查备份目录和磁盘空间。'
    try {
        Assert-BackupLocation $backupDir
        Assert-BackupLocation $path
        $hash = ''
        if ([IO.File]::Exists($path)) {
            if (Test-GatewayDump $path) {
                $hash = (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash
            }
            if (!$hash -or ($state.file -eq $name -and $state.sha256 -ne $hash)) {
                # Preserve the damaged file until its normal retention period ends.
                [IO.File]::Move($path, "$path.$([Guid]::NewGuid().ToString('N')).invalid")
                $hash = ''
            }
        }
        if (!$hash) {
            Write-BackupState 'running'
            $failure = '自动备份失败，请检查 MySQL、备份目录权限及磁盘空间。稍后自动重试。'
            Invoke-GatewayDatabase -AutoDay $day
            $hash = (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash
        }
        $file = Get-Item -LiteralPath $path
        $state.last_success = ([DateTimeOffset]$file.LastWriteTimeUtc).ToOffset($shanghai).ToString('o', $culture)
        $state.size_bytes = $file.Length
        $state.sha256 = $hash
        $state.file = $name
        $failure = '已备份，旧自动备份清理未完成。请检查目录权限。'
        Remove-ExpiredDailyDumps $today
        Write-BackupState 'ok'
    } catch {
        # Do not log command-line arguments, credentials, SQL or raw exceptions.
        Write-BackupState 'error' $failure
        throw $failure
    }
}

try {
    Assert-BackupLocation $privateDir
    Assert-BackupLocation $lockPath
    try {
        $guard = [IO.File]::Open($lockPath, 'OpenOrCreate', 'ReadWrite', 'None')
    } catch [IO.IOException] {
        if (($_.Exception.HResult -band 65535) -in @(32,33)) { exit 0 }
        throw
    }
    try { Invoke-DailyBackup } finally { $guard.Dispose() }
} catch { exit 1 }
exit 0
