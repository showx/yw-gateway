# Exercise start/open in a disposable directory. A stub stops before MySQL,
# the gateway process, or a browser can be launched.
$ErrorActionPreference='Stop'
Set-StrictMode -Version Latest
$name='.first-run-'+[guid]::NewGuid().ToString('N')
$root=Join-Path $PSScriptRoot $name
$scripts=Join-Path $root 'scripts'
$entry=Join-Path $scripts 'gateway.ps1'
$config=Join-Path $root 'config.yaml'
$sample=Join-Path $root 'config.example.yaml'
$privateDir=Join-Path $root '.private'
$shell=Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'

function Confirm-Bootstrap([string]$Action,[string]$Expected) {
    $output=& $shell -NoProfile -NonInteractive -ExecutionPolicy RemoteSigned -File $entry $Action
    if ($LASTEXITCODE -ne 1 -or !($output -like "*$Expected*")) {
        throw "Unexpected $Action result in first-run test."
    }
}

[void][IO.Directory]::CreateDirectory($scripts)
try {
    foreach ($scriptName in 'gateway.ps1','watchdog.ps1') {
        Copy-Item -LiteralPath (Join-Path $PSScriptRoot $scriptName) -Destination $scripts
    }
    [IO.File]::WriteAllText((Join-Path $scripts 'mysql.ps1'),"throw 'TEST_DB_SUPPRESSED'")
    [IO.File]::WriteAllText((Join-Path $root 'yw-gateway.exe'),'stub')
    Confirm-Bootstrap 'start' 'config.example.yaml'
    if (Test-Path -LiteralPath $config) {throw 'Created config without a template.'}

    Copy-Item -LiteralPath (Join-Path (Split-Path -Parent $PSScriptRoot) 'config.example.yaml') -Destination $sample
    [IO.File]::WriteAllText((Join-Path $privateDir 'mysql.lock'),'')
    Confirm-Bootstrap 'open' 'TEST_DB_SUPPRESSED'
    if ((Get-FileHash -LiteralPath $config).Hash -ne (Get-FileHash -LiteralPath $sample).Hash) {
        throw 'Template was not copied verbatim.'
    }
    $raw=[IO.File]::ReadAllText($config)
    if ($raw -notmatch '(?m)^lan_ip: ""\s*$' -or $raw -notmatch '(?m)^port: 27831\s*$') {
        throw 'Unexpected first-run network settings.'
    }

    [IO.File]::WriteAllText((Join-Path $privateDir 'mysql.json'),'{}')
    [IO.File]::WriteAllText($config,'port: 25999')
    Confirm-Bootstrap 'start' 'TEST_DB_SUPPRESSED'
    if ([IO.File]::ReadAllText($config) -ne 'port: 25999') {throw 'Existing config changed.'}
    Remove-Item -LiteralPath $config
    Confirm-Bootstrap 'start' 'config.example.yaml'
    if (Test-Path -LiteralPath $config) {throw 'Replaced missing config on an existing installation.'}
    Write-Host 'PASS first launch, local defaults, missing template, upgrade and missing local config.'
} finally {
    $resolved=(Resolve-Path -LiteralPath $root).Path
    if ((Split-Path -Parent $resolved) -ne $PSScriptRoot -or (Split-Path -Leaf $resolved) -ne $name -or
        ([IO.File]::GetAttributes($resolved) -band [IO.FileAttributes]::ReparsePoint)) {throw 'Invalid fixture path.'}
    Remove-Item -LiteralPath $resolved -Recurse -Force
}
