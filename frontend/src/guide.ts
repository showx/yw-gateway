export type GuideInfo = {
  base: string
  usageURL: string
  files: Record<string, number>
}
export const tools = [
  {
    name: 'ChatGPT 桌面版', icon: 'codex', version: '在线安装', format: 'EXE',
    file: 'ChatGPT-Installer.exe',
    description: '联网安装包含 Codex 的桌面应用，已安装的用户可跳过。'
  },
  {
    name: 'CC Switch', icon: 'switch', version: 'v4.0.57', format: 'MSI',
    file: 'CC-Switch-4.0.57.msi',
    description: '管理 Codex 供应商，随时切换到 YW Gateway。'
  },
  {
    name: 'Codex CLI', icon: 'cli', version: 'v0.179.0', format: 'TAR.GZ', optional: true,
    file: 'Codex-CLI-0.179.0.tar.gz',
    description: '在命令行中使用 Codex。解压后请保留完整目录。'
  },
  {
    name: 'Clash Verge Rev', icon: 'proxy', version: 'v2.6.0', format: 'EXE', optional: true,
    file: 'Clash-Verge-2.6.0.exe',
    description: '安装或更新时无法联网？请按 IT 指引配置代理，内网网关保持直连。'
  }
]
export function fileSize(bytes: number) {
  return bytes < 1048576 ? Math.round(bytes / 1024) + ' KB' : (bytes / 1048576).toFixed(1) + ' MB'
}

export function modelError(model: string) {
  if (/^(sk-|bearer\s)/i.test(model)) return '这里仅填写模型名，请勿输入密钥。'
  if (/[\s\p{Cc}]/u.test(model)) return '模型名不能包含空格或换行。'
  return ''
}

export const questions: { q: string; a: string; link?: 'health' | 'usage' | 'authorize' }[] = [
  {
    q: '第一次接入，员工密钥和模型名在哪里领？',
    a: '请联系管理员，私下领取本人的 API Key 和可用模型名，也可以请管理员直接发一份 Codex 配置。无需注册网关账号。以前在其他中转站创建的 Key 不能直接使用。'
  },
  {
    q: '首次打开 ChatGPT 卡在更新，需要开 Clash 吗？',
    a: '不一定。桌面版在线安装、下载更新和登录官方账号需要访问外网。能正常完成就不用开 Clash。若一直卡住，请先向 IT 确认网络限制。需要代理时，可从「工具下载」获取 Clash Verge Rev，按 IT 提供的配置使用。安装器不含代理配置。请让 YW Gateway 的内网地址保持直连。'
  },
  {
    q: '访问网关要开代理吗？在家可以用吗？',
    a: '在公司办公网络内可以直连。若开了代理，请确认它没有接管网关的内网地址。外出时请使用公司批准的内网接入方式。健康检查显示 ok 说明网关可达，模型权限需要另行确认。',
    link: 'health'
  },
  {
    q: '安装器打不开，或启动时提示找不到 Codex CLI，怎么办？',
    a: '确认系统是 Windows x64。桌面安装器需要联网，CC Switch 可直接运行 MSI 安装。若单独下载了 CLI，请完整解压并保留目录结构。仍然找不到 CLI、缺少管理员权限或无法访问微软商店时，请联系 IT 协助安装。'
  },
  {
    q: '切换了 CC Switch，为什么 Codex 还在用原来的账号？',
    a: '在 CC Switch 的「Codex → 直连」里，确认 YW Gateway 显示「使用中」。核对接口地址和模型名，保存后彻底退出 Codex，包括托盘进程。重新打开并新建对话，再查看个人用量中的请求数是否变化。',
    link: 'usage'
  },
  {
    q: '用网关可以生图、搜索或使用其他技能吗？',
    a: '使用 ChatGPT 授权渠道时，现有 Codex 配置可以直接请求生图，无需个人 OpenAI API Key。生图会消耗授权账号额度。要开启独立搜索和生图 MCP，请在接入配置中选择本地保存或远程生图。文件、命令、浏览器、插件和其他 MCP 工具由你的客户端提供，仍需在本机安装、登录或授权。账号专属的云端功能取决于工作区和上游服务。'
  },
  {
    q: '怎样自动保存原图，避免下载链接过期？',
    a: '在「接入配置」填写模型名，选择「自动保存原图到本机（Windows）」。已有配置可点「仅复制生图配置」，按教程填好员工 Key 并重启 Codex。用该工具生成或编辑的新图片会保存在 %USERPROFILE%\\Pictures\\YW-Gateway，关闭网关后文件仍在。若看到「打开原图」，说明这次用了临时链接，请在 10 分钟内保存。链接过期后，可在原对话单独发送「重新显示上一张图」尝试恢复。'
  },
  {
    q: '需要给自己的 ChatGPT 账号授权吗？',
    a: '已经领到员工密钥和可用模型时，通常无需授权。需要接入自己的账号时，在自助授权页点「使用 ChatGPT 授权」。保留原页，在新标签页登录，回到原页核对账号后点「确认授权」。网关会保存登录凭据，管理员核对并启用渠道后才能使用。遇到证书警告请先联系 IT 核验。',
    link: 'authorize'
  },
  {
    q: '登录 ChatGPT 后，localhost:1455 回调页打不开怎么办？',
    a: '只有在网关电脑上才能自动回调。在其他电脑上，即使页面打不开，也可以复制地址栏中包含 code 和 state 的完整回调地址。粘贴到刚才的自助授权页，点「提交回调」，等账号显示后核对并确认。切勿将回调地址或授权码发给他人。'
  },
  {
    q: '提示 401 或 403，如何检查密钥和权限？',
    a: '401 时请核对是否使用了完整、有效的员工 Key，去掉多余空格。客户端的 API Key 栏只填密钥本身，避免重复配置鉴权。403 时请直连公司内网，并请管理员确认员工状态、渠道和模型权限。'
  },
  {
    q: '提示 404 或找不到模型，接口地址该怎么填？',
    a: 'Codex 的 Base URL 应以 /v1 结尾，不能重复拼接，也无需附加 /responses。核对管理员下发的模型名，包含大小写和符号。用兼容客户端刷新模型列表，列表为空时请管理员检查渠道与模型是否已启用。'
  },
  {
    q: '还有余额，为什么会收到 429？',
    a: '同一员工的所有密钥共用并发上限、每分钟请求上限和额度。使用 ChatGPT 授权渠道时，同一邮箱下的所有员工还共用账号并发上限。满额时网关不会自动切换账号，请等已有请求结束后重试。若提示额度不足，请检查日、周、月和累计额度。处理中请求会预留一部分金额，可以适当降低最大输出。若仍频繁出现 429，请管理员检查上游限流。',
    link: 'usage'
  },
  {
    q: '遇到 502、503、超时或反复断流怎么办？',
    a: '等待片刻后重试，若返回 Retry-After 请按提示等待。持续失败时，请将客户端名称、发生时间、模型名、错误码和请求编号（如有 X-Request-Id）发给管理员。截图前请遮住密钥和对话内容。'
  },
  {
    q: '怎样查个人用量？Codex 为什么没显示月度余量？',
    a: '用任一有效员工密钥查询名下所有密钥合计的请求数、费用、剩余额度和重置时间。若 Codex 没有显示月度余量，请确认客户端支持此功能、配置保留了 usage_url，并请管理员核对 HTTPS 证书。其他周期的额度以个人用量页为准。',
    link: 'usage'
  },
  {
    q: '员工密钥丢了、过期或误发到群里怎么办？',
    a: '立即联系管理员停用旧密钥并换发，在使用它的所有客户端更新密钥后重启。请勿把密钥写入网址、发到群里、上传代码仓库或贴进工单。'
  },
]

export function searchQuestions(value: string) {
  const terms = value.toLowerCase().trim().split(/\s+/)
  return questions.filter(({q,a}) => terms.every(term => (q + a).toLowerCase().includes(term)))
}
