# Windows PowerShell 5.1. Use a private, loopback-only process by default.
[CmdletBinding()]
param(
    [Parameter(Position=0)]
    [ValidateSet('start','stop','status','init-existing','backup')]
    [string]$Action = 'start',
    [string]$Bin = "$env:ProgramFiles\MySQL\MySQL Server 8.0\bin",
    [ValidateRange(1,65535)][int]$ExistingPort = 3306,
    [switch]$FunctionsOnly
)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
$project = Split-Path -Parent $PSScriptRoot
$privateDir = Join-Path $project '.private'
$settings = Join-Path $privateDir 'mysql.json'
$dataDir = Join-Path $privateDir 'mysql-data'
$adminFile = Join-Path $privateDir 'mysql-admin.xml'
$pidFile = Join-Path $privateDir 'mysql.pid'
$logFile = Join-Path $privateDir 'mysql.log'
$initFile = Join-Path $privateDir 'mysql-first.sql'
$server = Join-Path $Bin 'mysqld.exe'
$client = Join-Path $Bin 'mysql.exe'
$localPort = 27832
$utf8 = New-Object System.Text.UTF8Encoding($false)

function Initialize-PrivateDirectory {
    if (!(Test-Path -LiteralPath $privateDir)) {
        [void][IO.Directory]::CreateDirectory($privateDir)
    }
    if ((Get-Item -LiteralPath $privateDir -Force).Attributes -band [IO.FileAttributes]::ReparsePoint) {
        throw '不能将 .private 链接到其他目录。'
    }
    $currentUser = [Security.Principal.WindowsIdentity]::GetCurrent().User
    $acl = Get-Acl -LiteralPath $privateDir
    $rules = $acl.GetAccessRules($true, $true, [Security.Principal.SecurityIdentifier])
    if ($acl.AreAccessRulesProtected -and $rules.Count -eq 1 -and
        $rules[0].IdentityReference -eq $currentUser -and $rules[0].AccessControlType -eq 'Allow' -and
        $rules[0].FileSystemRights -eq 'FullControl' -and [int]$rules[0].InheritanceFlags -eq 3) {
        return
    }
    $acl.SetAccessRuleProtection($true, $false)
    foreach ($rule in $acl.Access) { $acl.RemoveAccessRuleSpecific($rule) }
    $acl.AddAccessRule((New-Object Security.AccessControl.FileSystemAccessRule(
        $currentUser, 'FullControl', 'ContainerInherit,ObjectInherit', 'None', 'Allow')))
    if ($PSVersionTable.PSVersion.Major -ge 7) {
        [IO.FileSystemAclExtensions]::SetAccessControl([IO.DirectoryInfo]::new($privateDir), $acl)
    } else {
        [IO.Directory]::SetAccessControl($privateDir, $acl)
    }
}

function New-MySqlPassword {
    $bytes = New-Object byte[] 30
    $rng = [Security.Cryptography.RandomNumberGenerator]::Create()
    try { $rng.GetBytes($bytes) } finally { $rng.Dispose() }
    return 'Gw5!' + [Convert]::ToBase64String($bytes)
}

function ConvertTo-MySqlOption([string]$Value) {
    if ($Value -match '[\r\n\x00]') { throw 'MySQL 登录信息中存在无效字符。' }
    return '"' + $Value.Replace('\','\\').Replace('"','\"') + '"'
}

# Keep passwords off both the process command line and the console. SQL goes
# to stdin. Do not inherit credentials from an unrelated MySQL installation.
function Invoke-MySqlCommand([int]$Port, [string]$User, [string]$Password, [string]$Sql, [string]$DumpPath, [string]$TestTable) {
    $optionFile = Join-Path $privateDir ([IO.Path]::GetRandomFileName())
    $process = New-Object Diagnostics.Process
    try {
        [IO.File]::WriteAllLines($optionFile, [string[]]@(
            '[client]', ('user=' + (ConvertTo-MySqlOption $User)),
            ('password=' + (ConvertTo-MySqlOption $Password))
        ), $utf8)
        $info = $process.StartInfo
        $info.Arguments = ('--defaults-file="{0}" --protocol=TCP --host=127.0.0.1 --port={1} --ssl-mode=REQUIRED' -f $optionFile, $Port)
        if ($DumpPath) {
            $info.FileName = Join-Path $Bin 'mysqldump.exe'
            $info.Arguments += (' --single-transaction --skip-lock-tables --skip-add-locks --skip-add-drop-table --no-tablespaces --set-gtid-purged=OFF --comments --dump-date --result-file="{0}"' -f $DumpPath)
            if ($TestTable) {
                if ($TestTable -cnotmatch '\Ayw_verify_[a-f0-9]{32}\z' -or $Port -ne $localPort -or $User -cnotmatch '\Aywgt_[a-f0-9]{12}\z') { throw 'Invalid restore fixture.' }
                $info.Arguments += " yw_gateway_test $TestTable"
            } else {
                # Restores must not revive portal sessions or extend transcript retention.
                $info.Arguments += ' --ignore-table=yw_gateway.transcript_records --ignore-table=yw_gateway.transcript_settings --ignore-table=yw_gateway.portal_sessions yw_gateway'
            }
        } else {
            $info.FileName = $client
            $info.Arguments += ' --connect-timeout=3 --skip-column-names --batch --raw --skip-reconnect --local-infile=0'
        }
        $info.UseShellExecute = $false
        $info.CreateNoWindow = $true
        $info.WorkingDirectory = $privateDir
        $info.EnvironmentVariables.Remove('MYSQL_PWD')
        $info.EnvironmentVariables['MYSQL_TEST_LOGIN_FILE'] = Join-Path $privateDir 'unused.mylogin.cnf'
        $info.RedirectStandardInput = $true
        $info.RedirectStandardOutput = $true
        $info.RedirectStandardError = $true
        [void]$process.Start()
        if ($Sql) { $process.StandardInput.WriteLine($Sql) }
        $process.StandardInput.Close()
        $result = $process.StandardOutput.ReadToEnd()
        $failure = $process.StandardError.ReadToEnd()
        $process.WaitForExit()
        if ($process.ExitCode -ne 0) {
            # SQL errors may include a statement containing a generated password.
            $code = [regex]::Match($failure, 'ERROR \d+').Value
            throw "MySQL $Port 操作失败 $code，请检查服务、TLS、数据库权限和配置。"
        }
        return $result.Trim()
    } finally {
        $process.Dispose()
        if (Test-Path -LiteralPath $optionFile) { Remove-Item -LiteralPath $optionFile -Force }
    }
}

function Test-ApplicationLogin($Config) {
    if ($Config.host -ne '127.0.0.1' -or $Config.database -ne 'yw_gateway') {
        throw '请核对 .private/mysql.json 的数据库设置。'
    }
    $result = Invoke-MySqlCommand $Config.port $Config.user $Config.password 'USE yw_gateway; SELECT 1;'
    if ($result -ne '1') { throw 'MySQL 登录验证失败。' }
}

function Initialize-ApplicationDatabase([int]$Port, [PSCredential]$Admin) {
    $secret = $Admin.GetNetworkCredential().Password
    $newPassword = New-MySqlPassword
    $appUser = 'ywg_' + [Guid]::NewGuid().ToString('N').Substring(0,12)
    $config = [ordered]@{
        host='127.0.0.1'; port=$Port; user=$appUser; password=$newPassword; database='yw_gateway'
    }
    # In standard MySQL grants "_" is a wildcard, unless partial_revokes is on.
    $partial = Invoke-MySqlCommand $Port $Admin.UserName $secret 'SELECT @@GLOBAL.partial_revokes;'
    $grantDb = if ($partial -eq '1') { 'yw_gateway' } else { 'yw\_gateway' }
    # No IF NOT EXISTS: mysql --batch must abort before granting access to a preexisting DB.
    $sql = @"
CREATE DATABASE yw_gateway CHARACTER SET utf8mb4;
CREATE USER '$appUser'@'127.0.0.1' IDENTIFIED BY '$newPassword';
GRANT SELECT, INSERT, UPDATE, DELETE, CREATE, ALTER, INDEX, REFERENCES ON ``$grantDb``.* TO '$appUser'@'127.0.0.1';
"@
    $pending = Join-Path $privateDir 'mysql.pending.json'
    if (Test-Path -LiteralPath $pending) { throw '检测到未完成的数据库配置，请检查 .private/mysql.pending.json。' }
    [IO.File]::WriteAllText($pending, ($config | ConvertTo-Json), $utf8)
    try {
        [void](Invoke-MySqlCommand $Port $Admin.UserName $secret $sql)
    } catch {
        if ($_.Exception.Message -match 'ERROR 1007\b') {
            Remove-Item -LiteralPath $pending
            throw 'yw_gateway 数据库已存在，未覆盖或授权。'
        }
        throw
    }
    Test-ApplicationLogin $config
    [IO.File]::Move($pending, $settings)
}

function Get-LocalMySqlProcess {
    if (!(Test-Path -LiteralPath $pidFile)) { return }
    $workerId = [int]([IO.File]::ReadAllText($pidFile).Trim())
    $worker = Get-Process -Id $workerId -ErrorAction SilentlyContinue
    if ($worker -and $worker.ProcessName -eq 'mysqld' -and $worker.Path -eq $server) {
        return $worker
    }
}

function Start-PrivateMySql {
    if (!(Test-Path -LiteralPath $server -PathType Leaf)) { throw "找不到 $server" }
    if (Get-LocalMySqlProcess) { return }
    if ([Net.NetworkInformation.IPGlobalProperties]::GetIPGlobalProperties().GetActiveTcpListeners().Port -contains $localPort) {
        throw "端口 $localPort 已占用，未连接占用该端口的程序。"
    }
    $argsList = @(
        '--no-defaults', ('--basedir="{0}"' -f (Split-Path -Parent $Bin)),
        ('--datadir="{0}"' -f $dataDir), ('--log-error="{0}"' -f $logFile),
        '--mysqlx=0', '--bind-address=127.0.0.1', "--port=$localPort",
        '--secure-file-priv=NULL', '--local-infile=OFF', '--skip-log-bin',
        '--innodb-buffer-pool-size=64M', '--max-connections=60'
    )
    $launch = @{FilePath=$server; WorkingDirectory=$privateDir; WindowStyle='Hidden'; PassThru=$true}
    if (!(Test-Path -LiteralPath $dataDir)) {
        if ((Test-Path -LiteralPath $settings) -or (Test-Path -LiteralPath $adminFile)) {
            throw '原数据库目录缺失，请恢复 .private/mysql-data。'
        }
        Write-Host "正在初始化本项目独立的 MySQL 8.0，端口 $localPort ..."
        $password = New-MySqlPassword
        $credential = New-Object PSCredential('root',(ConvertTo-SecureString $password -AsPlainText -Force))
        $credential | Export-Clixml -LiteralPath $adminFile -NoClobber
        # --initialize generates a temporary (expired) password. On first startup
        # change it to a new random one. Neither option exposes an empty account.
        [IO.File]::WriteAllText($initFile, "ALTER USER 'root'@'localhost' IDENTIFIED BY '$password';", $utf8)
        $init = Start-Process @launch -ArgumentList ($argsList + '--initialize') -Wait
        if ($init.ExitCode -ne 0) { throw '初始化失败，请检查 .private/mysql.log。' }
    }
    if (!(Test-Path -LiteralPath $adminFile)) { throw '缺少本项目独立数据库的管理凭据。' }
    if (Test-Path -LiteralPath $initFile) { $argsList += ('--init-file="{0}"' -f $initFile) }
    $argsList += ('--pid-file="{0}"' -f $pidFile)
    $running = Start-Process @launch -ArgumentList $argsList
    for ($i=0; $i -lt 100; $i++) {
        Start-Sleep -Milliseconds 300
        if ($running.HasExited) { throw 'MySQL 启动失败，请检查 .private/mysql.log。' }
        if ((Get-LocalMySqlProcess) -and ([Net.NetworkInformation.IPGlobalProperties]::GetIPGlobalProperties().GetActiveTcpListeners().Port -contains $localPort)) {
            return
        }
    }
    throw 'MySQL 未能在 30 秒内启动，请检查 .private/mysql.log。'
}

# Check bounded regions even for databases with very large INSERT lines.
# A successful process exit alone should not publish an empty or cut-off dump.
function Test-GatewayDump([string]$Path) {
    $stream = [IO.File]::OpenRead($Path)
    try {
        $reader = [IO.BinaryReader]::new($stream)
        $header = [Text.Encoding]::ASCII.GetString($reader.ReadBytes(8192))
        if ($header -notmatch '(?m)^-- Host: [^\r\n]*Database: yw_gateway[ \t]*\r?$' -or
            $header -notmatch '(?m)^CREATE TABLE `[a-z_]+`') { return $false }
        $stream.Position = [Math]::Max([long]0, $stream.Length - 256)
        $footer = [Text.Encoding]::ASCII.GetString($reader.ReadBytes(256))
        return ($footer -match '(?m)^-- Dump completed on \d{4}-\d{2}-\d{2} +\d{1,2}:\d{2}:\d{2}\s*\z')
    } finally { $stream.Dispose() }
}

function Invoke-GatewayDatabase([string]$AutoDay) {
    if (!(Test-Path -LiteralPath $client -PathType Leaf)) { throw "找不到 $client" }
    $config = $null
    if (Test-Path -LiteralPath $settings) {
        $config = [IO.File]::ReadAllText($settings, $utf8) | ConvertFrom-Json
    }
    if ($Action -eq 'init-existing') {
        if ($config -or (Test-Path -LiteralPath $dataDir)) { throw '已存在数据库配置，不会覆盖或切换。' }
        if ($ExistingPort -eq $localPort) { throw "端口 $localPort 留给独立实例。" }
        $admin = Get-Credential -UserName 'root' -Message "请输入本机 MySQL $ExistingPort 管理员凭据，仅用于创建新库和专用用户"
        if (!$admin) { throw '已取消。' }
        Initialize-ApplicationDatabase $ExistingPort $admin
        Write-Host "本机 MySQL $ExistingPort 数据库 yw_gateway 已就绪。"
        return
    }
    if ($Action -eq 'stop') {
        $worker = Get-LocalMySqlProcess
        if (!$worker) { Write-Host '本项目独立 MySQL 未运行。'; return }
        $admin = Import-Clixml -LiteralPath $adminFile
        $pwdText = $admin.GetNetworkCredential().Password
        $reported = Invoke-MySqlCommand $localPort $admin.UserName $pwdText 'SELECT @@pid_file;'
        if ([IO.Path]::GetFullPath($reported) -ne $pidFile) { throw 'MySQL 实例标识不匹配，未执行关闭操作。' }
        [void](Invoke-MySqlCommand $localPort $admin.UserName $pwdText 'SHUTDOWN;')
        if (!$worker.WaitForExit(30000)) { throw '正在等待 MySQL 正常关闭，请稍后检查。' }
        Write-Host "已停止本项目独立 MySQL $localPort。"
        return
    }
    if ($Action -eq 'start' -and (!$config -or $config.port -eq $localPort)) {
        Start-PrivateMySql
        if (!$config) {
            $admin = Import-Clixml -LiteralPath $adminFile
            Initialize-ApplicationDatabase $localPort $admin
            $config = [IO.File]::ReadAllText($settings, $utf8) | ConvertFrom-Json
        }
        if (Test-Path -LiteralPath $initFile) { Remove-Item -LiteralPath $initFile }
    }
    if (!$config) { throw '数据库未初始化。' }
    if ($config.port -eq $localPort -and !(Get-LocalMySqlProcess)) { throw '本项目独立 MySQL 未运行。' }
    Test-ApplicationLogin $config
    if ($Action -eq 'backup') {
        $directory = Join-Path $privateDir 'backups'
        [void][IO.Directory]::CreateDirectory($directory)
        if ((Get-Item -LiteralPath $directory -Force).Attributes -band [IO.FileAttributes]::ReparsePoint) {
            throw '备份目录不能链接到其他目录。'
        }
        $output = Join-Path $directory ('yw_gateway_{0}.sql' -f (Get-Date -Format 'yyyyMMdd_HHmmss_fff'))
        if ($AutoDay) {
            if ($AutoDay -cnotmatch '\A[0-9]{8}\z') { throw '备份日期格式错误。' }
            $output = Join-Path $directory "yw_auto_$AutoDay.sql"
        }
        $temporary = "$output.$([Guid]::NewGuid().ToString('N')).partial"
        try {
            [void](Invoke-MySqlCommand $config.port $config.user $config.password -DumpPath $temporary)
            if (!(Test-GatewayDump $temporary)) { throw 'SQL 备份不完整，请检查数据库和磁盘空间。' }
            [IO.File]::Move($temporary, $output)
        } finally {
            if (Test-Path -LiteralPath $temporary) { Remove-Item -LiteralPath $temporary }
        }
        if ($AutoDay) { return }
        Write-Host "已保存数据库备份 $output"
        Write-Host '恢复到其他设备还需单独保管 .private/vault.key。请勿分享备份。'
        return
    }
    Write-Host "MySQL 127.0.0.1:$($config.port) / yw_gateway 已就绪。"
}

if ($FunctionsOnly) { return }
Initialize-PrivateDirectory
$lock = [IO.File]::Open((Join-Path $privateDir 'mysql.lock'), 'OpenOrCreate', 'ReadWrite', 'None')
try { Invoke-GatewayDatabase } finally { $lock.Dispose() }
