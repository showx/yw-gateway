export function authorizationLink(raw?: string): string {
  if (!raw) return ''
  try {
    const url = new URL(raw)
    if (url.protocol !== 'https:' || url.username || url.password || !['https://auth.openai.com', 'https://chatgpt.com'].includes(url.origin)) return ''
    return url.href
  } catch { return '' }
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
