# Scan what Git will commit. Never echo matching file contents or credential values.
[CmdletBinding()]
param()

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
$root = Split-Path -Parent $PSScriptRoot
Push-Location -LiteralPath $root
try {
    $paths = @(git -c core.quotepath=false ls-files --cached)
    if ($LASTEXITCODE -ne 0 -or !$paths.Count) { throw 'Missing or empty Git index.' }
    $ignored = @(git -c core.quotepath=false ls-files --cached --ignored --exclude-standard)
    if ($LASTEXITCODE -ne 0) { throw 'Could not check ignored paths.' }

    # Check explicit rules too, even if .gitignore is edited or missing.
    $private = @($paths | Where-Object {
        $_ -match '(^|/)(\.private[^/]*|\.codex|\.ssh|mysql-data|backups?|logs?|node_modules|dist)/' -or
        $_ -match '(^|/)(\.env($|\.)|\.npmrc$|\.netrc$|auth\.json$|mysql.*\.json$|.*(credential|secret)s?\.json$|id_(rsa|ed25519)$)' -or
        ($_ -match '(^|/)config[^/]*\.ya?ml($|\.)' -and $_ -cne 'config.example.yaml') -or
        $_ -match '\.(key|pem|p12|pfx|crt|cer|jks|sqlite3?|db|dump|log|bak|exe|dll|csv|xlsx|zip|tgz|7z|sql)($|\.)'
    })
    $blocked = @(($private + $ignored) | Sort-Object -Unique)
    if ($blocked.Count) {
        $blocked | ForEach-Object { Write-Warning "Local-only path in the index: $_" }
        throw 'Unstage local files before publishing.'
    }

    $patterns = @(
        '-----BEGIN ([A-Z0-9 ]+ )?PRIVATE KEY-----',
        '(sk-(yw-|proj-)?|adm_sc_)[A-Za-z0-9_-]{12,}',
        '(gh[pousr]_|github_pat_|xox[baprs]-)[A-Za-z0-9_-]{16,}',
        '(AKIA|ASIA)[A-Z0-9]{16}',
        '[Bb]earer[[:space:]]+[a-zA-Z0-9_./+=-]{18,}',
        'https?://[^[:space:]/@:]+:[^[:space:]/@]+@',
        '(^|[^0-9.])(10\.[0-9]{1,3}|172\.(1[6-9]|2[0-9]|3[01])|192\.168)\.[0-9]{1,3}\.[0-9]{1,3}([^0-9.]|$)',
        '[A-Za-z]:[\\/]+(Users|Documents and Settings)[\\/]+[^[:space:]\\/]+'
    )
    $grepOptions = @('grep','--cached','-I','-l','-E')
    foreach ($pattern in $patterns) { $grepOptions += @('-e',$pattern) }
    $matchesFound = @(& git @grepOptions --)
    if ($LASTEXITCODE -gt 1) { throw 'Unable to scan the Git index.' }
    if ($matchesFound.Count) {
        $matchesFound | ForEach-Object { Write-Warning "Check staged content in $_" }
        throw 'Potential credentials, a private address or local path detected.'
    }
    $example = @(git show ':config.example.yaml')
    if ($LASTEXITCODE -ne 0 -or !($example -cmatch '^lan_ip:\s*""\s*$') -or
        @($example | Where-Object {$_ -match '^\s*lan_ip\s*:'}).Count -ne 1) {
        throw 'The public configuration must default to loopback only.'
    }
    Write-Host "Public-file checks passed for $($paths.Count) staged files."
} finally {
    Pop-Location
}
