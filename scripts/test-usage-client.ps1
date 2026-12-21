#requires -Version 5.1
# Only load the pure TOML planner. No installation, environment or real user profile.
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
$path = Join-Path $PSScriptRoot 'usage-client.ps1'
$tokens = $syntax = $null
$ast = [Management.Automation.Language.Parser]::ParseFile($path,[ref]$tokens,[ref]$syntax)
if ($syntax.Count) { throw 'Invalid PowerShell syntax.' }
foreach ($node in $ast.EndBlock.Statements) {
    if ($node -is [Management.Automation.Language.FunctionDefinitionAst] -and
        $node.Name -in 'New-YWUsagePlan','Stop-YWUsage') {
        . ([scriptblock]::Create($node.Extent.Text))
    }
}

$base = 'http://gateway.example.invalid:27831/v1'
$usage = 'https://gateway.example.invalid:27832/v1/usage/me'
$line = 'usage_url = "' + $usage + '"'
$fixture = @'
model_provider = 'demo-1' # selected
model = "example"
args = [
    "# include literal brackets []",
    "value",
]
[model_providers]
[model_providers.other]
base_url = "https://another.example.invalid/v1"
usage_url = "https://another.example.invalid/v1/usage/me"
[model_providers."demo-1"] # target
name = "Custom"
base_url = "http://gateway.example.invalid:27831/v1/" # keep trailing slash
env_key = "EXAMPLE_VARIABLE"
[model_providers.demo-1.http_headers]
Demo = "xyz"
[projects.'D:\demo']
trust_level = "trusted"
'@
foreach ($eol in [string][char]10, [Environment]::NewLine) {
    $before = $fixture -replace '\r?\n',$eol
    $expected = $before.Replace('# target'+$eol, '# target'+$eol+$line+$eol)
    $plan = New-YWUsagePlan $before $base $usage
    if (!$plan.Changed -or $plan.Provider -cne 'demo-1' -or $plan.Text -cne $expected) { throw 'Incorrect edit.' }
    $second = New-YWUsagePlan $plan.Text $base $usage
    if ($second.Changed -or $second.Text -cne $expected) { throw 'Second run is not idempotent.' }
}

$reject = @(
    $fixture.Replace('Custom','OpenAI')
    $fixture.Replace('demo-1','gcp')
    $fixture.Replace('demo-1','bedrock')
    $fixture.Replace('demo-1','openai')
    $fixture.Replace('27831','27830')
    $fixture.Replace('/v1/"','/V1/"')
    $fixture.Replace('base_url = "http:', 'missing = "http:')
    $fixture.Replace('env_key =', 'usage_url =')
    $fixture.Replace('env_key =', 'base_url =')
    $fixture.Replace('env_key =', '"base_url" =')
    $fixture.Replace('model =','model_provider =')
    $fixture.Replace('env_key =', '"usage\u005furl" =')
    $fixture.Replace('env_key =', 'usage_url.field =')
    $fixture.Replace('model =','profile =')
    $fixture.Replace('example"', 'example"""')
    ($fixture + [char]10 + '[model_providers.demo-1]')
    ($fixture + [char]0)
    ($fixture + [char]10 + 'other = [')
    ($expected.Replace('env_key =', 'usage_url ='))
)
for ($i=0; $i -lt $reject.Count; $i++) {
    try {
        $null = New-YWUsagePlan $reject[$i] $base $usage
        throw "Expected refusal for case $i"
    } catch [IO.InvalidDataException] {}
}
Write-Host 'Offline usage configuration checks passed.'
