import type { Daily, ReportFiltersValue, UsageSummary } from './api'
import { secondsValue } from './duration.ts'

export const weekdays = ['周一','周二','周三','周四','周五','周六','周日']
export function hourLabel(hour:number) {
  return String(hour).padStart(2,'0')+':00–'+String(hour+1).padStart(2,'0')+':00'
}

export function logLink(active:ReportFiltersValue, where:ReportFiltersValue={}) {
  const query={...active,...where}
  if(where.status==='error' && ['limited','server_error','recorded_499','legacy_499','client_before_output','client_after_output','client_write_failed'].includes(active.status)) query.status=active.status
  return '#logs?'+new URLSearchParams(query)
}

export function successRate(row:UsageSummary) {
  const completed=row.success+row.failed
  return completed ? row.success/completed*100 : undefined
}
export function percent(value:number|undefined) {
  if(value===undefined)return '—'
  if(value>99.9 && value<100)return '>99.9%'
  if(value>0 && value<0.1)return '<0.1%'
  return Number(value.toFixed(1))+'%'
}
export function costPerCall(row:UsageSummary) {
  const completed=row.success+row.failed
  return completed ? row.cost/completed : undefined
}

// Show cents for larger totals, retaining more precision for small charges.
export function briefUSD(value:number) {
  if(value>0 && value<1e-9)return '<$0.000000001'
  const digits=value>=1 ? 2 : Math.min(9,Math.max(4,3-Math.floor(Math.log10(value || 1))))
  return '$'+value.toLocaleString('en-US',{minimumFractionDigits:2,maximumFractionDigits:digits})
}

// Export the displayed aggregate snapshot only. No labels or credentials from
// user input, per-call data, or extra API requests are needed for this report.
export function trendCSV(current:Daily[], previous?:Daily[], asOf?:string) {
  const header=['周期','开始时间（上海）','请求数','成功','失败','处理中','成功率（%）','平均耗时（秒）',
    '输入 Token','输出 Token','总 Token','结算金额（美元）','其中历史估算（美元）','预留金额（美元）','超额未扣（美元）','429','5xx',
    '输入中缓存读取 Token','输入中缓存写入 Token']
  const rows=[header.join(',')]
  for(const [i,t] of current.entries()) {
    if(asOf && t.date>asOf) continue
    for(const [label,d] of [['本期',t],['上期',previous?.[i]]] as const) {
      if(!d)continue
      rows.push([label,d.date,d.requests,d.success,d.failed,d.pending,successRate(d)?.toFixed(4),
        d.success+d.failed ? secondsValue(d.avg_ms) : '',d.input_tokens,d.output_tokens,d.tokens,d.cost.toFixed(9),
        d.estimated_cost.toFixed(9),d.held_cost.toFixed(9),d.overage_cost.toFixed(9),d.limited,d.server_error,
        d.cache_read_tokens ?? 0,d.cache_write_tokens ?? 0].join(','))
    }
  }
  return '\ufeff'+rows.join('\r\n')+'\r\n'
}
