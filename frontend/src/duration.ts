// Averages include tenths of a millisecond. Chart ticks can be as small as 0.025 ms.
export function secondsValue(ms:number) {
  return Number((ms / 1000).toFixed(6))
}

export function formatSeconds(ms:number) {
  return Number.isFinite(ms) && ms >= 0 ? secondsValue(ms) + ' 秒' : '—'
}

// A recorded phase or audit event can finish before the first whole millisecond.
export function measuredSeconds(ms:number) {
  return ms === 0 ? '<0.001 秒' : formatSeconds(ms)
}

// Keep min_ms exact when opening a saved URL and submitting the filter again.
export function filterSeconds(ms:string) {
  if (!/^\d+$/.test(ms)) return ''
  const digits = ms.padStart(4, '0')
  const whole = digits.slice(0, -3)
  const fraction = digits.slice(-3).replace(/0+$/, '')
  return fraction ? whole + '.' + fraction : whole
}

export function filterMilliseconds(seconds:string) {
  if (!/^(?:\d+(?:\.\d{0,3})?|\.\d{1,3})$/.test(seconds)) return
  const [whole, fraction=''] = seconds.split('.')
  const ms = Number(whole + fraction.padEnd(3, '0'))
  return Number.isSafeInteger(ms) ? String(ms) : undefined
}
