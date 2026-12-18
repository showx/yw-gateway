# Restore only the synthetic table created by this invocation. Never read a production dump.
[CmdletBinding()]
param()
. (Join-Path $PSScriptRoot 'mysql.ps1') -FunctionsOnly
$target = Join-Path $privateDir 'test-mysql.json'
$cfg = [IO.File]::ReadAllText($target,$utf8) | ConvertFrom-Json
if ($cfg.host -ne '127.0.0.1' -or $cfg.port -ne $localPort -or
    $cfg.database -cne 'yw_gateway_test' -or $cfg.user -cnotmatch '\Aywgt_[0-9a-f]{12}\z') {
    throw 'Expected the local test database only.'
}
function Invoke-RestoreFixture([string]$Statement) {
    Invoke-MySqlCommand $localPort $cfg.user $cfg.password ("USE yw_gateway_test; " + $Statement)
}
if ((Invoke-RestoreFixture 'SELECT DATABASE();') -cne 'yw_gateway_test') {throw 'Wrong database.'}
$name = 'yw_verify_' + [guid]::NewGuid().ToString('N')
$original = $name + '_original'
$dump = Join-Path $privateDir "$name.sql"
$created = $false
try {
    [void](Invoke-RestoreFixture "CREATE TABLE $name LIKE calls;")
    $created = $true
    [void](Invoke-RestoreFixture "INSERT INTO $name (request_id, employee_id, key_id, amount, overage, uncertain, status, input_tokens, output_tokens) VALUES ('accepted',3,5,150000,50000,1,200,180,20), ('rejected',3,6,0,0,0,429,0,0);")
    [void](Invoke-MySqlCommand $localPort $cfg.user $cfg.password -DumpPath $dump -TestTable $name)
    $sql = [IO.File]::ReadAllText($dump, $utf8)
    if ($sql -notmatch '(?m)^-- Host: .*Database: yw_gateway_test\s*$' -or
        $sql -notmatch '(?m)^-- Dump completed on ' -or $sql -match '(?im)^\s*(USE |DROP |CREATE DATABASE )') {
        throw 'Unexpected dump format.'
    }
    [void](Invoke-RestoreFixture "RENAME TABLE $name TO $original;")
    Write-Host 'Synthetic table exported. Restoring in yw_gateway_test.'
    [void](Invoke-RestoreFixture $sql)
    $check = "SELECT CONCAT_WS(',',COUNT(*),SUM(amount),SUM(overage),SUM(uncertain),SUM(input_tokens+output_tokens),SUM(status=429),COUNT(DISTINCT key_id)) FROM $name;"
    if ((Invoke-RestoreFixture $check) -cne '2,150000,50000,1,200,1,2') {throw 'Usage mismatch after restore.'}
    Write-Host 'PASS isolated mysqldump restore: 2 keys, amounts, overage, uncertainty, tokens and 429.'
} finally {
    if ($created) { [void](Invoke-RestoreFixture "DROP TABLE IF EXISTS $name, $original;") }
    if (Test-Path -LiteralPath $dump) { Remove-Item -LiteralPath $dump -Force }
}
