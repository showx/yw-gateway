import type { UsageWindow } from './api'

export type QuotaStatus = 'exhausted' | 'low' | 'normal' | 'stale' | 'unknown'
const maxAge = 15 * 60_000

function validPercent(percent?: number): percent is number {
  return percent != null && Number.isFinite(percent) && percent >= 0 && percent <= 100
}

export function windowTimestamp(at?: string) {
  return typeof at === 'string' && !at.startsWith('0001-') ? Date.parse(at) : NaN
}

export function historical(source: UsageWindow | undefined, now: number): boolean {
  if (!source || source.error || source.needs_reauth) return true
  const age = now - windowTimestamp(source.updated_at)
  // A local clock tick can lag behind a just-completed request by several seconds.
  return !Number.isFinite(age) || Math.abs(age) > maxAge
}

export function windowStatus(source: UsageWindow | undefined, period: 'five' | 'seven', now: number): QuotaStatus {
  const sample = source?.[period]
  if (!source || !sample || !validPercent(sample.percent)) return 'unknown'
  if (historical(source, now)) return 'stale'
  if (windowTimestamp(sample.reset_at) <= now) return 'stale'
  if (sample.percent === 100) return 'exhausted'
  return sample.percent >= 80 ? 'low' : 'normal'
}

// Ignore absent or expired windows when the other period has a usable sample.
export function quotaStatus(source: UsageWindow | undefined, now: number): QuotaStatus {
  const statuses = [windowStatus(source, 'five', now), windowStatus(source, 'seven', now)]
  for (const status of ['exhausted', 'low', 'normal', 'stale'] as const) {
    if (statuses.includes(status)) return status
  }
  return 'unknown'
}

// Keep an unknown reset distinct from an elapsed reset and a reported 0%.
export function resetLabel(at: string | undefined, now: number): string {
  const remaining = windowTimestamp(at) - now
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

export function usageLabel(percent: number | undefined, remaining = false) {
  if (!validPercent(percent)) return '—'
  if (percent > 0 && percent < 0.1) return remaining ? '>99.9%' : '<0.1%'
  if (percent > 99.9 && percent < 100) return remaining ? '<0.1%' : '>99.9%'
  // Round once for both labels so the displayed values add up to exactly 100%.
  const tenths = Math.round(percent * 10)
  if (percent < 80 && tenths === 800) return remaining ? '>20%' : '<80%'
  return (remaining ? 1000 - tenths : tenths) / 10 + '%'
}
