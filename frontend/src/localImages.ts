// The user can inspect the whole stdio adapter in config.toml. Neither the
// endpoint nor the employee key is part of the command line or script.
const adapter = String.raw`
$ErrorActionPreference = 'Stop'
$utf8 = [Text.UTF8Encoding]::new($false)
[Console]::InputEncoding = $utf8
[Console]::OutputEncoding = $utf8
Add-Type -AssemblyName System.Net.Http
$handler = [Net.Http.HttpClientHandler]::new()
$handler.AllowAutoRedirect = $false
$handler.UseProxy = $false
$client = [Net.Http.HttpClient]::new($handler)
$client.Timeout = [TimeSpan]::FromSeconds(290)
$client.MaxResponseContentBufferSize = 64MB
$client.DefaultRequestHeaders.Authorization = [Net.Http.Headers.AuthenticationHeaderValue]::new('Bearer', $env:YW_GATEWAY_KEY)

function Save-YWImage($image) {
    $bytes = [Convert]::FromBase64String($image.data)
    $header = [BitConverter]::ToString($bytes,0,12)
    $extension = switch ($image.mimeType) {
        'image/png'  { if ($header -like '89-50-4E-47-0D-0A-1A-0A-*') { 'png' } }
        'image/jpeg' { if ($header -like 'FF-D8-FF-*') { 'jpg' } }
        'image/gif'  { if ($header -match '^47-49-46-38-3[79]-61-') { 'gif' } }
        'image/webp' { if ($header -like '52-49-46-46-*-57-45-42-50') { 'webp' } }
    }
    if (!$extension -or $env:USERPROFILE -notmatch '^[A-Za-z]:\\') { throw 'Invalid image or user profile' }
    $dir = $env:USERPROFILE
    foreach ($folder in 'Pictures','YW-Gateway') {
        $dir = [IO.Path]::Combine($dir,$folder)
        $info = [IO.Directory]::CreateDirectory($dir)
        if ($info.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw 'Redirected image folder' }
    }
    $path = [IO.Path]::Combine($dir,([guid]::NewGuid().ToString('N') + '.' + $extension))
    $file = [IO.File]::Open($path,'CreateNew','Write','None')
    try {
        try { $file.Write($bytes,0,$bytes.Length) } finally { $file.Dispose() }
    } catch {
        [IO.File]::Delete($path)
        throw
    }
    return $path.Replace('\','/')
}

while ($null -ne ($line = [Console]::ReadLine())) {
    $req = $null
    try {
        $req = ConvertFrom-Json -InputObject $line
        if ($null -eq $req.id) { continue }
        $body = [Net.Http.StringContent]::new($line,$utf8,'application/json')
        try { $reply = $client.PostAsync($env:YW_GATEWAY_MCP_URL,$body).GetAwaiter().GetResult() }
        finally { $body.Dispose() }
        try {
            if ([int]$reply.StatusCode -ne 200) { throw 'MCP request failed' }
            $rpc = ConvertFrom-Json -InputObject $reply.Content.ReadAsStringAsync().GetAwaiter().GetResult()
        } finally { $reply.Dispose() }
        if ($rpc.id -ne $req.id -or $rpc.jsonrpc -ne '2.0') { throw 'Invalid MCP response' }
        if ($req.method -eq 'initialize' -and $rpc.result) {
            $rpc.result.instructions = 'Use mcp__yw_gateway imagegen for image requests. For edits use num_last_images_to_include. Show the original image and read all text parts. In code mode use image(v) for image parts and text(v.text) for text parts. Include the returned local image Markdown verbatim in the final answer.'
        }
        if ($req.method -eq 'tools/call' -and $req.params.name -eq 'imagegen' -and !$rpc.error -and !$rpc.result.isError) {
            foreach ($image in @($rpc.result.content)) {
                if ($image.type -ne 'image') { continue }
                try {
                    $path = Save-YWImage $image
                    $note = '原图已保存，请在回复中原样展示这张本地图片。' + [char]10 + '![生成的图片](<' + $path + '>)'
                } catch {
                    $note = '原图未能保存到本机。请展示返回的图片，提示用户检查图片目录的写入权限，请勿重新生成。'
                }
                $rpc.result.content = @($rpc.result.content | Where-Object { $_.text -ne '图片已生成。' }) + @{type='text';text=$note}
            }
        }
        [Console]::WriteLine((ConvertTo-Json -InputObject $rpc -Depth 30 -Compress))
    } catch {
        $failure = @{jsonrpc='2.0';id=$req.id;error=@{code=-32603;message='请检查 YW Gateway 地址、员工 Key 和连接。请勿自动重试生图。'}}
        [Console]::WriteLine((ConvertTo-Json -InputObject $failure -Compress))
    }
}
`

export function localImageConfig(url:string, secret?:string) {
  return [
    '# Windows 本地保存。Codex 通过系统 PowerShell 把原图写入当前用户的 Pictures/YW-Gateway。',
    'command = "powershell.exe"',
    'env.YW_GATEWAY_MCP_URL = '+JSON.stringify(url),
    secret ? 'env.YW_GATEWAY_KEY = '+JSON.stringify(secret) : '# env.YW_GATEWAY_KEY = "在此填入同一员工 Key"',
    'args = '+JSON.stringify(['-NoProfile','-NonInteractive','-Command',adapter]),
  ]
}
