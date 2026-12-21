#requires -Version 5.1
[CmdletBinding()]
param([switch]$CheckOnly)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
$gateway = '__YW_BASE_URL__'
$endpoint = '__YW_USAGE_URL__'
$fingerprint = '__YW_CA_SHA256__'

function Stop-YWUsage([string]$Reason) {
    throw [IO.InvalidDataException]::new($Reason)
}

function Get-YWUsageHash([byte[]]$Bytes) {
    $sha = [Security.Cryptography.SHA256]::Create()
    try { [BitConverter]::ToString($sha.ComputeHash($Bytes)).Replace('-', '') }
    finally { $sha.Dispose() }
}

# Only accept unambiguous, single-line selectors and URLs. Keep the original
# text (including comments, whitespace and other providers) byte-for-byte.
function New-YWUsagePlan([string]$Text, [string]$BaseURL, [string]$UsageURL) {
    $invalid = '无法安全识别配置。请检查文件编码、多行字符串、配置档和表名。'
    if ($Text -match '[\x00-\x08\x0B\x0C\x0E-\x1F\x7F\uFEFF]|\r(?!\n)') { Stop-YWUsage $invalid }
    $string = '"(?:[^"\\]|\\.)*"|''[^'']*'''
    $part = '(?:[a-zA-Z0-9_-]+|' + $string + ')'
    $path = $part + '(?:\s*\.\s*' + $part + ')*'
    $header = '^\s*(\[\[?)\s*(' + $path + ')\s*(\]\]?)\s*(?:#.*)?$'
    $entry = '^\s*(' + $path + ')\s*=\s*(.+)$'
    $provider = ''
    $root = $true
    $selected = $providerTable = $seenProviderTable = $false
    $values = @{}
    $insert = -1
    $offset = 0
    $depth = 0
    $newline = [string][char]10
    foreach ($line in $Text.Split([char]10)) {
        $offset += $line.Length + 1
        if ($line -match '^\s*(#|$)') { continue }
        # Brackets in string literals and comments cannot start a provider.
        $structure = ([regex]::Replace($line, $string, '@') -split '#',2)[0].Trim()
        if ($structure -match '["'']' -or $line -match '"""|''{3}') { Stop-YWUsage $invalid }
        $nested = $depth -gt 0
        foreach ($bracket in [regex]::Matches($structure, '[\[\]{}]')) {
            if ($bracket.Value -in '[','{') { $depth++ } else { $depth-- }
            if ($depth -lt 0) { Stop-YWUsage $invalid }
        }
        if ($nested) { continue }
        if ($structure.StartsWith('[')) {
            if ($line -cnotmatch $header -or $Matches[1].Length -ne $Matches[3].Length) { Stop-YWUsage $invalid }
            $array = $Matches[1].Length -eq 2
            $parts = @([regex]::Matches($Matches[2],$part) | ForEach-Object { $_.Value.Trim([char[]]@('"',"'")) })
            $root = $selected = $providerTable = $false
            if ($parts[0].Contains('\') -or $parts[0] -ieq 'model_provider') { Stop-YWUsage $invalid }
            if ($parts[0] -ine 'model_providers') { continue }
            if ($parts[0] -cne 'model_providers' -or $array) { Stop-YWUsage $invalid }
            if ($parts.Count -eq 1) {
                if ($seenProviderTable) { Stop-YWUsage $invalid }
                $providerTable = $seenProviderTable = $true
                continue
            }
            if ($parts[1].Contains('\')) { Stop-YWUsage $invalid }
            if ($parts[1] -ine $provider) { continue }
            if ($parts[1] -cne $provider) { Stop-YWUsage $invalid }
            if ($parts.Count -gt 2) {
                if ($parts[2] -in 'base_url','usage_url','name' -or $parts[2].Contains('\')) { Stop-YWUsage $invalid }
                continue
            }
            if ($insert -ge 0) { Stop-YWUsage '当前服务商配置段重复。' }
            $insert = $offset
            $selected = $true
            if ($line.EndsWith([char]13)) { $newline = [Environment]::NewLine }
            continue
        }
        if ($providerTable -or $line -cnotmatch $entry) { Stop-YWUsage $invalid }
        if (!$root -and !$selected) { continue }
        $rawKey = $Matches[1]
        $rawValue = $Matches[2]
        $field = [regex]::Match($rawKey,$part).Value.Trim([char[]]@('"',"'"))
        if ($field.Contains('\') -or ($root -and $field -in 'profile','model_providers')) { Stop-YWUsage $invalid }
        if (($root -and $field -ine 'model_provider') -or ($selected -and $field -notin 'name','base_url','usage_url')) { continue }
        if ($rawKey.Contains('.') -or $field -cne $field.ToLowerInvariant() -or
            $rawValue -cnotmatch '^("([^"\\]*)"|''([^'']*)'')\s*(?:#.*)?$') { Stop-YWUsage $invalid }
        $value = $Matches[1].Substring(1,$Matches[1].Length-2)
        if ($root) {
            if ($provider -or $value -cnotmatch '^[A-Za-z0-9_-]+$') { Stop-YWUsage '当前 model_provider 未明确指定或重复。' }
            $provider = $value
        } else {
            if ($values.ContainsKey($field)) { Stop-YWUsage "当前服务商的 $field 重复。" }
            $values[$field] = $value
        }
    }
    if ($depth -ne 0) { Stop-YWUsage $invalid }
    if (!$provider -or $insert -lt 0) { Stop-YWUsage '未找到当前 model_provider 对应的独立配置段。' }
    $reserved = 'openai','openai-chat','ollama','lmstudio','gcp','bedrock','amazon-bedrock'
    if ($provider -in $reserved -or ([string]$values['name']).Trim() -in $reserved) {
        Stop-YWUsage '当前服务商使用内置或保留名称。'
    }
    if (![string]::Equals(([string]$values['base_url']).TrimEnd('/'),$BaseURL.TrimEnd('/'),[StringComparison]::Ordinal)) {
        Stop-YWUsage '当前服务商的 base_url 与分发包中的网关不一致。'
    }
    $change = !$values.ContainsKey('usage_url')
    if ($change) { $Text = $Text.Insert($insert, 'usage_url = "' + $UsageURL + '"' + $newline) }
    elseif ($values['usage_url'] -cne $UsageURL) { Stop-YWUsage '当前服务商已有不同的 usage_url，不会覆盖。' }
    [pscustomobject]@{Provider=$provider; Text=$Text; Changed=$change}
}

function Test-YWUsageEnvironment([string]$Target) {
    foreach ($scope in 'Process','User','Machine') {
        foreach ($name in 'CODEX_CA_CERTIFICATE','SSL_CERT_FILE') {
            $current = [Environment]::GetEnvironmentVariable($name,$scope)
            if ($current -and $current -ine $Target) {
                Stop-YWUsage "已存在不同的 $name（$scope），不会替换现有信任配置。"
            }
        }
    }
    return ![Environment]::GetEnvironmentVariable('CODEX_CA_CERTIFICATE','User')
}

function Assert-YWUsageFile([string]$File) {
    $attr = [IO.File]::GetAttributes($File)
    if ($attr -band ([IO.FileAttributes]::ReparsePoint -bor [IO.FileAttributes]::Directory)) {
        Stop-YWUsage '目标不是普通文件，无法安全替换。'
    }
}

function Install-YWUsage {
    if ($gateway -cnotmatch '^https?://[A-Za-z0-9.:\[\]-]+/v1/*$' -or
        $endpoint -cnotmatch '^https://[A-Za-z0-9.:\[\]-]+/v1/usage/me$' -or
        ![Uri]::IsWellFormedUriString($gateway,'Absolute') -or ![Uri]::IsWellFormedUriString($endpoint,'Absolute') -or
        $fingerprint -notmatch '^[0-9a-f]{64}$') { Stop-YWUsage '分发包的地址或证书指纹无效。' }

    $source = Join-Path $PSScriptRoot 'usage-ca.pem'
    Assert-YWUsageFile $source
    $pem = [IO.File]::ReadAllBytes($source)
    if ((Get-YWUsageHash $pem) -ine $fingerprint -or
        [Text.Encoding]::ASCII.GetString($pem) -cnotmatch '^\s*(?:-----BEGIN CERTIFICATE-----\s+[A-Za-z0-9+/=\s]+-----END CERTIFICATE-----\s*)+$') {
        Stop-YWUsage '随附的 usage-ca.pem 校验失败，请向管理员重新获取分发包。'
    }
    $dir = if ($env:CODEX_HOME) { $env:CODEX_HOME } else { Join-Path $HOME '.codex' }
    if ($dir -notmatch '^[A-Za-z]:[\\/]' -or $dir.Contains('%')) { Stop-YWUsage 'CODEX_HOME 应为本机绝对路径。' }
    $dir = [IO.Path]::GetFullPath($dir)
    $config = Join-Path $dir 'config.toml'
    $caFile = Join-Path $dir 'yw-usage-ca.pem'
    if (![IO.File]::Exists($config)) { Stop-YWUsage '未找到当前用户的 config.toml，请先配置网关。' }
    if ([IO.File]::GetAttributes($dir) -band [IO.FileAttributes]::ReparsePoint) { Stop-YWUsage 'CODEX_HOME 指向链接目录。' }
    Assert-YWUsageFile $config
    $bytes = [IO.File]::ReadAllBytes($config)
    $bom = $bytes.Length -ge 3 -and $bytes[0] -eq 239 -and $bytes[1] -eq 187 -and $bytes[2] -eq 191
    $utf8 = [Text.UTF8Encoding]::new($bom,$true)
    $skip = $utf8.GetPreamble().Length
    try { $text = $utf8.GetString($bytes,$skip,$bytes.Length-$skip) }
    catch { Stop-YWUsage 'config.toml 必须为有效 UTF-8 编码。' }
    $plan = New-YWUsagePlan $text $gateway $endpoint
    $installCA = ![IO.File]::Exists($caFile)
    if (!$installCA) {
        Assert-YWUsageFile $caFile
        if ((Get-YWUsageHash ([IO.File]::ReadAllBytes($caFile))) -ine $fingerprint) {
            Stop-YWUsage '已有不同的 yw-usage-ca.pem，未覆盖。'
        }
    }
    $setUser = Test-YWUsageEnvironment $caFile
    if (!$plan.Changed -and !$installCA -and !$setUser) {
        Write-Host '个人余量查询已配置，无需更改。'
        return
    }
    Write-Host "当前服务商 $($plan.Provider) · 网关 $gateway"
    if ($plan.Changed) { Write-Host "将备份 config.toml，并只在该服务商下添加 usage_url = $endpoint" }
    if ($installCA) { Write-Host "将安装随附的 CA 公钥文件到 $caFile" }
    if ($setUser) { Write-Host '将为当前用户设置 CODEX_CA_CERTIFICATE，影响该用户的所有 Codex 连接，不修改 Windows 证书信任。' }
    if ($CheckOnly) { Write-Host '检查通过，未写入任何配置。'; return }
    Write-Host '请确认分发包来自可信管理员，并先关闭 Codex 和 CC Switch。'
    if ((Read-Host '输入 Y 确认配置，直接回车取消') -ine 'Y') { Write-Host '已取消，未更改配置。'; return }

    # Stage in the destination directory. The final Replace creates the
    # original backup and publishes the complete config in a single operation.
    $id = (Get-Date -Format 'yyyyMMdd-HHmmss') + '-' + [guid]::NewGuid().ToString('N')
    $backup = "$config.yw-usage-$id.bak"
    $stageConfig = "$config.$id.tmp"
    $stageCA = "$caFile.$id.tmp"
    $addedCA = $false
    $envAttempted = $false
    try {
        if ($plan.Changed) { [IO.File]::WriteAllText($stageConfig,$plan.Text,$utf8) }
        if ($installCA) { [IO.File]::WriteAllBytes($stageCA,$pem) }
        Assert-YWUsageFile $config
        if ((Get-YWUsageHash ([IO.File]::ReadAllBytes($config))) -cne (Get-YWUsageHash $bytes) -or
            (Test-YWUsageEnvironment $caFile) -ne $setUser) {
            Stop-YWUsage '等待确认期间配置发生变化，请重新检查。'
        }
        if ($installCA) {
            [IO.File]::Move($stageCA,$caFile)
            $addedCA = $true
        }
        Assert-YWUsageFile $caFile
        if ((Get-YWUsageHash ([IO.File]::ReadAllBytes($caFile))) -ine $fingerprint) {
            Stop-YWUsage '安装时证书发生变化。'
        }
        if ($setUser) {
            $envAttempted = $true
            [Environment]::SetEnvironmentVariable('CODEX_CA_CERTIFICATE',$caFile,'User')
        }
        # Environment change notifications can take time. Refuse to replace
        # a configuration edited by CC Switch while the notification ran.
        Assert-YWUsageFile $config
        if ((Get-YWUsageHash ([IO.File]::ReadAllBytes($config))) -cne (Get-YWUsageHash $bytes)) {
            Stop-YWUsage '配置期间 config.toml 被其他程序修改。'
        }
        if ($plan.Changed) { [IO.File]::Replace($stageConfig,$config,$backup) }
    } catch {
        try {
            if ([IO.File]::Exists($backup) -and ![IO.File]::Exists($config)) {
                [IO.File]::Move($backup,$config)
            }
            if ($envAttempted -and [Environment]::GetEnvironmentVariable('CODEX_CA_CERTIFICATE','User') -ieq $caFile) {
                [Environment]::SetEnvironmentVariable('CODEX_CA_CERTIFICATE',[NullString]::Value,'User')
            }
            if ($addedCA -and (Get-YWUsageHash ([IO.File]::ReadAllBytes($caFile))) -ieq $fingerprint) {
                Remove-Item -LiteralPath $caFile -ErrorAction Stop
            }
        } catch { Stop-YWUsage '配置失败且未能完全回滚，请联系管理员检查用户环境变量和证书文件。' }
        throw
    } finally {
        foreach ($temp in $stageConfig,$stageCA) {
            if ([IO.File]::Exists($temp)) { Remove-Item -LiteralPath $temp -ErrorAction SilentlyContinue }
        }
    }
    if ($plan.Changed) { Write-Host "原配置备份（请妥善保管） $backup" }
    Write-Host '配置完成。请完全退出并重新启动 Codex。CC Switch 切换配置后可能覆盖此设置。'
}

try { Install-YWUsage }
catch [IO.InvalidDataException] {
    Write-Host $_.Exception.Message -ForegroundColor Yellow
    Write-Host '已停止自动配置。请联系管理员核对，必要时按 README.txt 手动配置。'
    exit 1
} catch {
    # Never print exceptions that might include parts of the employee config.
    Write-Host '配置失败。请检查分发包、配置文件及目录权限，或按 README.txt 手动配置。' -ForegroundColor Red
    exit 1
}
