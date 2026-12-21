#Requires -Version 5.1
[CmdletBinding()]
param()

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
$root = Split-Path -Parent $PSScriptRoot
$source = Join-Path (Split-Path -Parent $root) 'output'
$downloads = Join-Path $root 'downloads'

# Prefer the public layout. Accept a single prefixed folder from older installations.
$codexDir = 'Codex-Windows-x64'
if ((Test-Path -LiteralPath $source -PathType Container) -and
    !(Test-Path -LiteralPath (Join-Path $source $codexDir) -PathType Container)) {
    $folders = @(Get-ChildItem -LiteralPath $source -Directory -Filter '*-Codex-Windows-x64' -Attributes !ReparsePoint)
    if ($folders.Count -eq 1) {
        $codexDir = $folders[0].Name
    } elseif ($folders.Count -gt 1) {
        Write-Warning '找到多个 Codex 工具目录，请将需要发布的安装器放入 Codex-Windows-x64。'
    }
}

# Only copy individual tools. Do not publish proxy profiles, licenses or legacy packages.
$resources = [ordered]@{
    'ChatGPT-Installer.exe' = "$codexDir\ChatGPT Installer.exe"
    'CC-Switch-4.0.57.msi' = "$codexDir\CC-Switch-v4.0.57-Windows.msi"
    'Codex-CLI-0.179.0.tar.gz' = 'IT-离线部署-Windows-x64\codex-package-x86_64-pc-windows-msvc.tar.gz'
    'Clash-Verge-2.6.0.exe' = '可选工具-Windows-x64\Clash.Verge_2.6.0_x64-setup.exe'
}
# https://github.com/clash-verge-rev/clash-verge-rev/releases/tag/v2.6.0
$clashSha256 = '11c0acb973993910d49c85a6f8d3039372f4c88ddb64417005afc056656e93c0'

[void][IO.Directory]::CreateDirectory($downloads)
foreach ($name in $resources.Keys) {
    $path = Join-Path $source $resources[$name]
    if (!(Test-Path -LiteralPath $path -PathType Leaf)) {
        Write-Warning "未找到 $name 的源文件，跳过此项，保留现有下载。"
        continue
    }
    $stage = Join-Path $downloads ([guid]::NewGuid().ToString('N') + '.partial')
    try {
        Copy-Item -LiteralPath $path -Destination $stage
        if (!(Get-Item -LiteralPath $stage).Length) { throw "$name 为空文件。" }
        if ($name -eq 'Clash-Verge-2.6.0.exe' -and (Get-FileHash -Algorithm SHA256 -LiteralPath $stage).Hash -ne $clashSha256) {
            throw "$name 的 SHA-256 与官方发布值不符，已停止发布该文件。"
        }
        $destination = Join-Path $downloads $name
        Move-Item -LiteralPath $stage -Destination $destination -Force
        Get-Item -LiteralPath $destination | Select-Object Name, Length
    } finally {
        if (Test-Path -LiteralPath $stage -PathType Leaf) { Remove-Item -LiteralPath $stage -Force }
    }
}
