export type LoginMethod = 'browser' | 'device'

export function authorizationLink(raw?:string, method:LoginMethod='browser'):string {
  if (!raw || /[\s\\\u0000-\u001f\u007f]/.test(raw)) return ''
  try {
    const url = new URL(raw)
    if (url.protocol !== 'https:' || url.username || url.password ||
        !['https://auth.openai.com','https://chatgpt.com'].includes(url.origin)) return ''
    if (method === 'device' && raw !== url.origin+'/codex/device') return ''
    return url.href
  } catch { return '' }
}

const callbackPrefix = /^http:\/\/(?:localhost|127\.0\.0\.1):1455\/auth\/callback\?/
const sensitive = '请勿提交密钥、Cookie 或令牌。请使用本次登录的回调地址。'

// Keep validation messages constant. The server independently checks ownership,
// the target channel, callback parameters and the ongoing authorization.
export function callbackError(input:string, loginURL:string, scope:'admin'|'employee'='admin'):string {
  const invalidCode = scope==='employee'
    ? '请粘贴本次登录的完整回调地址，或同时含有 code 和 state 的参数。'
    : '请输入本次登录返回的授权码 Code，或完整的回调地址。'
  const raw = input.trim()
  if (!raw) return invalidCode
  if (raw.length > 8192) return '内容过长，请检查是否误贴了其他信息。'
  if (/[\s#\\\u0000-\u001f\u007f]/.test(raw)) return invalidCode
  const login = authorizationLink(loginURL)
  const state = login && new URL(login).searchParams.get('state')
  if (!state) return scope==='employee' ? '当前授权无法手动回调，请重新授权。' : '当前授权无法手动回调，请重新授权或改用设备码登录。'
  let code = raw
  if (/[:/?=&]/.test(raw)) {
    const separator = raw.indexOf('?')
    if (separator > 0 && !callbackPrefix.test(raw)) return '仅支持本机 1455 端口的 /auth/callback 回调地址。'
    const query = raw.slice(separator+1)
    if (query.startsWith('?') || query.includes(';') || /%(?![\da-f]{2})/i.test(query)) return invalidCode
    const params = new URLSearchParams(query)
    for (const key of params.keys()) {
      if (!['code','state','scope','iss'].includes(key)) return sensitive
      if (params.getAll(key).length !== 1) return '回调参数重复，请重新复制完整的回调地址。'
    }
    if (!params.get('code') || !params.get('state')) return scope==='employee' ? invalidCode : '回调需要同时包含 code 和 state，也可以只粘贴 Code 的值。'
    if (params.get('state') !== state) return '回调与本次授权不匹配，请使用刚刚打开的授权页。'
    code = params.get('code')!
  } else if (scope==='employee') return invalidCode
  if (/^(?:sk-|eyJ|gh[pousr]_|github_pat_|xox[baprs]-|bearer|access_token|refresh_token|id_token|cookie|sess-)/i.test(code)) return sensitive
  if (!/^[a-zA-Z0-9._~-]{8,2048}$/.test(code)) return invalidCode
  return ''
}

export function remainingTime(deadline: number, now: number): string {
  if (!Number.isFinite(deadline)) return '00:00'
  const seconds = Math.max(0, Math.ceil((deadline - now) / 1000))
  return [Math.floor(seconds / 60), seconds % 60].map(n => String(n).padStart(2, '0')).join(':')
}

// Store only an opaque attempt ID scoped to this tab and target channel.
// If browser storage is blocked, the current in-memory login still works.
export function loginAttempt(channelID: number) {
  const key = 'yw:chatgpt:attempt:' + channelID
  function read() {
    try {
      const value = sessionStorage.getItem(key)
      if (value && /^[a-f0-9]{32}$/.test(value)) return value
    } catch { /* optional storage */ }
    return ''
  }
  function create() {
    const id = Array.from(crypto.getRandomValues(new Uint8Array(16)), b => b.toString(16).padStart(2, '0')).join('')
    try { sessionStorage.setItem(key,id) } catch { /* optional storage */ }
    return id
  }
  function forget(id:string) {
    try {
      if (id && read() === id) sessionStorage.removeItem(key)
    } catch { /* optional storage */ }
  }
  return {read, create, forget}
}
