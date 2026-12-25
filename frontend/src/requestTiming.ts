import type { RequestTimeout } from './activeRequests'
import { measuredSeconds } from './duration.ts'

const speedFormat = new Intl.NumberFormat('en-US', { maximumFractionDigits:2 })
export function formatOutputSpeed(tps:number | null | undefined) {
  if (tps == null || !Number.isFinite(tps) || tps <= 0) return '—'
  return (tps < 0.01 ? '<0.01' : speedFormat.format(tps)) + ' Token/秒'
}

export interface ConnectionTiming {
  dns_ms?: number; tcp_ms?: number; tls_ms?: number
}
export interface NetworkSample extends ConnectionTiming {
  at: string; route: 'direct' | 'proxy' | 'unknown'
  status: 'ok' | 'timeout' | 'failed' | 'unsupported'
  stage?: 'dns' | 'tcp' | 'tunnel' | 'tls' | 'config' | 'other'
  total_ms: number; tunnel_ms?: number
}
export interface NetworkAttempt extends ConnectionTiming {
  channel_id: number; status: number; elapsed_ms: number; reused?: boolean
  conn_ms?: number; write_ms?: number; wait_ms?: number; first_byte_ms?: number
  stage?: string
}
export interface RequestTiming extends Partial<RequestTimeout> {
  total_ms: number; auth_ms: number; body_ms: number; route_ms: number
  reserve_ms: number; forward_ms: number
  first_output_ms?: number; output_ms?: number; max_gap_ms?: number
  after_last_output_ms?: number; response_status?: number
  end_reason?: 'completed' | 'incomplete' | 'client_before_output' | 'client_after_output'
    | 'client_write_failed' | 'upstream_timeout' | 'upstream_interrupted'
  codex_open_ms?: number; codex_start_ms?: number
  attempts?: NetworkAttempt[]; attempt_count?: number; probe?: NetworkSample
}

// Older calls may have timings but no evidence of how the request ended.
export function endLabel(status:number, t?:RequestTiming) {
  switch (t?.end_reason) {
    case 'completed': return '已完成'
    case 'incomplete': return '回复未完成'
    case 'client_before_output': return '首次输出前断开'
    case 'client_after_output': return '首次输出后断开'
    case 'client_write_failed': return '写回客户端失败'
    case 'upstream_timeout': return '上游超时'
    case 'upstream_interrupted': return '上游中断'
    default: return status === 499 ? '阶段未记录' : ''
  }
}

export function endDetails(status:number, t:RequestTiming) {
  return {
    responseStatus: t.response_status && t.response_status !== status ? t.response_status : undefined,
    afterOutput: status >= 400 || t.end_reason === 'incomplete' ? t.after_last_output_ms : undefined
  }
}

export function timingSegments(t:RequestTiming) {
  const stages = [{name:'网关准备', ms:Math.max(0, t.total_ms-t.forward_ms), color:'#7188aa'}]
  if (t.output_ms == null || t.first_output_ms == null) {
    stages.push({name:'转发与等待', ms:t.forward_ms, color:'#487aae'})
  } else {
    stages.push(
      {name:'转发至首次输出', ms:Math.max(0, t.forward_ms-t.output_ms), color:'#cb8432'},
      {name:'首次输出至结束', ms:t.output_ms, color:'#087968'}
    )
  }
  return stages
}

export const routes = {direct:'未使用显式代理', proxy:'通过代理', unknown:'路径未知'}
export const stages:Record<string,string> = {
  dns:'DNS 解析', tcp:'TCP 连接', tunnel:'代理协商', tls:'TLS 握手', config:'代理配置',
  other:'连接', connection:'获取连接', write:'发送请求', wait:'等待首字节', response:'接收响应'
}
export function sampleResult(s:NetworkSample) {
  if (s.status === 'ok') return measuredSeconds(s.total_ms)
  if (s.status === 'unsupported') return '代理配置暂不支持检测'
  return (stages[s.stage ?? 'other'] || '连接') + (s.status === 'timeout' ? '超时' : '失败')
}
export function connectionDetails(s:ConnectionTiming & {tunnel_ms?: number}) {
  return [
    ['DNS',s.dns_ms], ['TCP',s.tcp_ms], ['代理协商',s.tunnel_ms], ['TLS',s.tls_ms]
  ].filter((p):p is [string,number] => p[1] != null)
    .map(([label,value]) => label+' '+measuredSeconds(value)).join(' · ')
}
