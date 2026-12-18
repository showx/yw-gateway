# Loaded by gateway.ps1 under Windows PowerShell 5.1. This is a session
# companion, not a system service. Only explicit start/open can arm it.
$watchFile=Join-Path $privateDir 'watchdog.json'
$watchShell=Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'

function Enter-YWControl {
    [void][IO.Directory]::CreateDirectory($privateDir)
    if ([IO.File]::GetAttributes($privateDir) -band [IO.FileAttributes]::ReparsePoint) {
        throw 'Invalid private directory.'
    }
    $path=Join-Path $privateDir 'gateway-control.lock'
    $timer=[Diagnostics.Stopwatch]::StartNew()
    do {
        try {return [IO.File]::Open($path,'OpenOrCreate','ReadWrite','None')}
        catch [IO.IOException] {Start-Sleep -Milliseconds 200}
    } while ($timer.Elapsed.TotalSeconds -lt 90)
    throw 'Another gateway operation is still running.'
}

function Get-YWWatchdog {
    if (Test-Path -LiteralPath $watchFile) {
        # A simultaneous atomic replacement can briefly deny reads on NTFS.
        for ($i=0; ; $i++) {
            try {return [IO.File]::ReadAllText($watchFile) | ConvertFrom-Json}
            catch [IO.IOException] {
                if ($i -ge 5) {throw}
                Start-Sleep -Milliseconds 50
            }
            catch {return $null}
        }
    }
}

function Set-YWWatchdog($State) {
    # Callers serialize updates with the control lock. Replace atomically so
    # the admin dashboard sees one complete heartbeat at a time.
    $State.heartbeat_at=[datetime]::UtcNow.ToString('o')
    $temp="$watchFile.next"
    [IO.File]::WriteAllText($temp,($State | ConvertTo-Json -Compress))
    if (!(Test-Path -LiteralPath $watchFile)) { [IO.File]::Move($temp,$watchFile);return }
    for ($i=0; ; $i++) {
        try { [IO.File]::Replace($temp,$watchFile,[NullString]::Value);return }
        catch [IO.IOException] {
            if ($i -ge 4) {throw}
            Start-Sleep -Milliseconds 100
        }
    }
}

function Test-YWWatchdog($State) {
    try {
        if (!$State -or $State.state -notin 'running','retrying') {return $false}
        $age=([datetime]::UtcNow - ([datetime]$State.heartbeat_at).ToUniversalTime()).TotalSeconds
        $guard=Get-Process -Id $State.watchdog_pid -ErrorAction SilentlyContinue
        return ($guard -and $guard.Path -eq $watchShell -and $age -ge -5 -and $age -lt 120 -and
            $guard.StartTime.ToUniversalTime().Ticks.ToString() -eq $State.watchdog_started)
    } catch {return $false}
}

function Start-YWWatchdog($Worker) {
    $prior=Get-YWWatchdog
    if ((Test-YWWatchdog $prior) -and $prior.state -eq 'running' -and $prior.worker_pid -eq $Worker.Id) {return}
    $generation=[guid]::NewGuid().ToString('N')
    $scriptPath=Join-Path $PSScriptRoot 'gateway.ps1'
    $arguments='-NoProfile -NonInteractive -ExecutionPolicy RemoteSigned -File "{0}" watchdog -Session {1}' -f $scriptPath,$generation
    $guard=Start-Process -FilePath $watchShell -ArgumentList $arguments -WorkingDirectory $project -WindowStyle Hidden -PassThru
    try {
        Set-YWWatchdog ([pscustomobject]@{
            state='running'; heartbeat_at=''; restart_count=0; failures=0; pause_reason=''
            watchdog_pid=$guard.Id; watchdog_started=$guard.StartTime.ToUniversalTime().Ticks.ToString()
            worker_pid=$Worker.Id; session=$generation; executable=(Get-FileHash -Algorithm SHA256 -LiteralPath $exe).Hash
        })
    } finally {$guard.Dispose()}
}

function Stop-YWWatchdog {
    if (!(Test-Path -LiteralPath $watchFile)) {return}
    # Invalidate before requesting shutdown, including while in backoff.
    # An older watcher can no longer launch a worker or touch newer state.
    $state=Get-YWWatchdog
    if ($state -and $state.PSObject.Properties['session'] -and $state.PSObject.Properties['state'] -and
        $state.PSObject.Properties['worker_pid'] -and $state.PSObject.Properties['watchdog_pid']) {
        $state.session=''
        $state.state='stopped'
        $state.worker_pid=0
        $state.watchdog_pid=0
        Set-YWWatchdog $state
    } else {
        Remove-Item -LiteralPath $watchFile -Force
    }
}

function Invoke-YWWatchdog([guid]$Generation) {
    if ($Generation -eq [guid]::Empty) {return}
    $schedule=@(5,15,30,60,120)
    $nextHeartbeat=$nextBackup=[datetime]::MinValue
    $started=[datetime]::UtcNow
    $retryAt=[datetime]::MaxValue
    $backupScript=Join-Path $PSScriptRoot 'auto-backup.ps1'
    $backupArgs='-NoProfile -NonInteractive -ExecutionPolicy RemoteSigned -File "{0}"' -f $backupScript
    while ($true) {
        $control=Enter-YWControl
        try {
            $s=Get-YWWatchdog
            if (!$s -or $s.session -ne $Generation.ToString('N') -or $s.watchdog_pid -ne $PID) {return}
            $now=[datetime]::UtcNow
            $worker=Get-YWProcess
            # Never terminate an unhealthy or busy worker. Restart only when
            # the executable really disappeared and the current session owns it.
            if (!$worker) {
                if ($s.failures -ge $schedule.Count) {
                    $s.state='paused'; $s.worker_pid=0; $s.pause_reason='retry_limit'
                    Set-YWWatchdog $s
                    return
                }
                if ($s.state -ne 'retrying') {
                    $s.state='retrying'; $s.worker_pid=0
                    $retryAt=$now.AddSeconds($schedule[$s.failures])
                    $nextHeartbeat=[datetime]::MinValue
                }
                if ($now -ge $retryAt) {
                    # Require manual start after a binary swap. Never provision
                    # a fresh database if this install has lost its settings.
                    if (!(Test-Path -LiteralPath $exe -PathType Leaf) -or
                        !(Test-Path -LiteralPath (Join-Path $privateDir 'mysql.json') -PathType Leaf) -or
                        (Get-FileHash -LiteralPath $exe -Algorithm SHA256).Hash -ne $s.executable) {
                        $s.state='paused'; $s.pause_reason='installation'
                        Set-YWWatchdog $s
                        return
                    }
                    $s.failures++
                    $s.restart_count++
                    Set-YWWatchdog $s
                    try {
                        $address=Get-YWAddress
                        & $mysqlScript start
                        $worker=Start-YWProcess $address
                    } catch {
                        if ($s.failures -lt $schedule.Count) {
                            $retryAt=[datetime]::UtcNow.AddSeconds($schedule[$s.failures])
                        }
                    }
                    $now=[datetime]::UtcNow
                }
            }
            if ($worker) {
                if ($s.state -ne 'running' -or $s.worker_pid -ne $worker.Id) {
                    $s.state='running'; $s.worker_pid=$worker.Id
                    $started=$now
                    $nextHeartbeat=[datetime]::MinValue
                }
                if (($now-$started).TotalMinutes -ge 5) { $s.failures=0 }
                if ($now -ge $nextBackup) {
                    # The child owns its own backup lock. Large dumps must
                    # never block worker supervision or a manual stop.
                    try {
                        Start-Process -FilePath $watchShell -ArgumentList $backupArgs -WorkingDirectory $project -WindowStyle Hidden
                        $nextBackup=$now.AddMinutes(15)
                    } catch { $nextBackup=$now.AddMinutes(1) }
                }
            }
            if ($now -ge $nextHeartbeat) {
                Set-YWWatchdog $s
                $nextHeartbeat=$now.AddSeconds(10)
            }
        } finally { $control.Dispose() }
        Start-Sleep -Seconds 2
    }
}
