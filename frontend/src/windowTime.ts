// Keep an unknown reset distinct from an elapsed reset and a reported 0%.
export function resetLabel(at: string | undefined, now: number): string {
  if (!at || at.startsWith('0001-')) return '重置时间未知'
  const remaining = Date.parse(at) - now
  if (!Number.isFinite(remaining)) return '重置时间未知'
  if (remaining <= 0) return '重置时间已到'
  if (remaining < 60000) return '不足 1 分钟'
  const minutes = Math.ceil(remaining / 60000)
  const hours = Math.floor(minutes / 60)
  if (hours >= 24) {
    const days = Math.floor(hours / 24)
    return days + ' 天' + (hours%24 ? ' ' + hours%24 + ' 时' : '')
  }
  if (!hours) return minutes + ' 分'
  return hours + ' 时' + (minutes%60 ? ' ' + minutes%60 + ' 分' : '')
}

export function usageLabel(percent: number | undefined) {
  if (percent == null || !Number.isFinite(percent) || percent < 0 || percent > 100) return '—'
  if (percent > 0 && percent < 0.1) return '<0.1%'
  if (percent > 99.9 && percent < 100) return '>99.9%'
  return Number(percent.toFixed(1)) + '%'
}
