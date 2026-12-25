import { progressThresholds, type ProgressThresholds } from './activeRequests.ts'

export interface UsageAlert {
  id: number
  employee_id: number
  employee: string
  tokens: number
  priced_cost: number
  token_limit: number
  cost_limit: number
  detected_at: string
  window_start: string
  window_end: string
  first_call_at?: string
}

export interface ChannelFailure {
  channel_id: number
  name: string
  failures: number
  timeouts: number
  first_call_at: string
  last_failure_at: string
}

export interface AttentionAlerts extends Partial<ProgressThresholds> {
  slow_requests?: number
  stalled_requests?: number
  channel_failures?: ChannelFailure[] | null
  reauth_channels?: {id:number; name:string}[] | null
  usage_alerts?: UsageAlert[] | null
}

export function quietTask(data?:AttentionAlerts) {
  const slow = data?.slow_requests ?? 0
  const stalled = data?.stalled_requests ?? 0
  if (!slow && !stalled) return
  const levels = [stalled && '告警 '+stalled, slow && '预警 '+slow].filter(Boolean).join(' · ')
  const warn_seconds = data?.warn_seconds, alert_seconds = data?.alert_seconds
  return {
    name:'请求无进展 · '+levels, count:slow+stalled, href:'#logs?status=pending',
    description:warn_seconds && alert_seconds ? progressThresholds({warn_seconds,alert_seconds}) : '查看活动请求',
    urgent:stalled>0,
  }
}

// The ledger indexes request start times, even for calls that finish the next day.
const day = (at:string) => new Date(at).toLocaleDateString('sv-SE',{timeZone:'Asia/Shanghai'})

export function failureLogLink(alert:ChannelFailure) {
  return '#logs?' + new URLSearchParams({
    channel_id:String(alert.channel_id),
    status:'server_error',
    from:day(alert.first_call_at),
    to:day(alert.last_failure_at)
  })
}

export function usageLogLink(alert:UsageAlert) {
  const query = new URLSearchParams({
    employee_id:String(alert.employee_id),
    from:day(alert.first_call_at || alert.window_start),
    to:day(alert.window_end)
  })
  return '#logs?' + query
}

// Remember only active event IDs in this tab. A recovered channel drops out
// of the next snapshot so a subsequent failure gets a fresh notification.
export function attentionTracker() {
  const key = 'yw.admin.attention.v1'
  let seen = new Set<string>()
  try {
    const stored = JSON.parse(sessionStorage.getItem(key) || '[]')
    if (Array.isArray(stored)) seen = new Set(stored)
  } catch { /* Storage is optional. */ }
  function update(data:AttentionAlerts) {
    const active = new Set<string>()
    function fresh(id:string) {
      const isNew = !seen.has(id) && !active.has(id)
      active.add(id)
      return isNew
    }
    const channels = (data.reauth_channels || []).filter(c => fresh('c'+c.id))
    const usage = (data.usage_alerts || []).filter(a => fresh('u'+a.id))
    const failures = (data.channel_failures || []).filter(a => fresh('f'+a.channel_id))
    // These are aggregate, disjoint counts. Notify once on the first warning,
    // and once on escalation, without repeating for every change in count.
    const quiet = quietTask(data)
    const first = quiet && fresh('quiet')
    const escalated = quiet?.urgent && fresh('quiet:alert')
    seen = active
    try {
      if (seen.size) sessionStorage.setItem(key,JSON.stringify([...seen]))
      else sessionStorage.removeItem(key)
    } catch { /* Continue deduplicating in memory. */ }
    return {channels,usage,failures,...(first || escalated ? {quiet} : {})}
  }
  return {update,clear:() => update({})}
}
