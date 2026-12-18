# Provision the isolated integration-test DB. Never use mysql.json here.
[CmdletBinding()]
param([string]$Bin = "$env:ProgramFiles\MySQL\MySQL Server 8.0\bin")
. (Join-Path $PSScriptRoot 'mysql.ps1') -Bin $Bin -FunctionsOnly

function Test-IntegrationLogin($Config) {
    if ($Config.host -ne '127.0.0.1' -or $Config.port -ne $localPort -or
        $Config.database -cne 'yw_gateway_test' -or $Config.user -cnotmatch '^ywgt_[0-9a-f]{12}$') {
        throw '测试库连接配置不符合预期，已停止。'
    }
    $result = Invoke-MySqlCommand $localPort $Config.user $Config.password 'USE yw_gateway_test; SELECT DATABASE();'
    if ($result -cne 'yw_gateway_test') { throw '测试库登录验证失败。' }
}

function Initialize-TestDatabase {
    if (!(Get-LocalMySqlProcess)) {
        throw '请先执行 scripts/mysql.ps1 start 启动项目独立 MySQL。'
    }
    $target = Join-Path $privateDir 'test-mysql.json'
    if (Test-Path -LiteralPath $target) {
        Test-IntegrationLogin ([IO.File]::ReadAllText($target, $utf8) | ConvertFrom-Json)
        return
    }
    $pending = Join-Path $privateDir 'test-mysql.pending.json'
    if (Test-Path -LiteralPath $pending) { throw '检测到未完成的测试库配置，请检查 .private/test-mysql.pending.json。' }
    $admin = Import-Clixml -LiteralPath $adminFile
    $secret = $admin.GetNetworkCredential().Password
    $reported = Invoke-MySqlCommand $localPort $admin.UserName $secret 'SELECT @@pid_file;'
    if ([IO.Path]::GetFullPath($reported) -ne $pidFile) { throw '项目实例标识不匹配。' }
    $appUser = 'ywgt_' + [Guid]::NewGuid().ToString('N').Substring(0,12)
    $newPassword = New-MySqlPassword
    $config = [ordered]@{
        host='127.0.0.1'; port=$localPort; user=$appUser; password=$newPassword; database='yw_gateway_test'
    }
    $partial = Invoke-MySqlCommand $localPort $admin.UserName $secret 'SELECT @@GLOBAL.partial_revokes;'
    $grantDb = if ($partial -eq '1') { 'yw_gateway_test' } else { 'yw\_gateway\_test' }
    $sql = @"
CREATE DATABASE yw_gateway_test CHARACTER SET utf8mb4;
CREATE USER '$appUser'@'127.0.0.1' IDENTIFIED BY '$newPassword';
GRANT SELECT, INSERT, UPDATE, DELETE, CREATE, ALTER, INDEX, REFERENCES, DROP ON ``$grantDb``.* TO '$appUser'@'127.0.0.1';
"@
    [IO.File]::WriteAllText($pending, ($config | ConvertTo-Json), $utf8)
    try {
        [void](Invoke-MySqlCommand $localPort $admin.UserName $secret $sql)
    } catch {
        if ($_.Exception.Message -match 'ERROR 1007\b') {
            Remove-Item -LiteralPath $pending
            throw 'yw_gateway_test 测试库已存在，未覆盖或授权。'
        }
        throw
    }
    Test-IntegrationLogin $config
    [IO.File]::Move($pending, $target)
}

Initialize-PrivateDirectory
$lock = [IO.File]::Open((Join-Path $privateDir 'mysql.lock'), 'OpenOrCreate', 'ReadWrite', 'None')
try {
    Initialize-TestDatabase
    Write-Host "MySQL 127.0.0.1:$localPort / yw_gateway_test 已就绪。"
} finally {
    $lock.Dispose()
}
