export const timeoutClasses = {
  chat:'普通聊天', codex:'Codex 编程', reasoning:'深度推理', default:'其他请求',
}
export type TimeoutClass = keyof typeof timeoutClasses
export interface ProgressThresholds {
  warn_seconds:number
  alert_seconds:number
}
export type TimeoutPolicy = ProgressThresholds & Record<Exclude<TimeoutClass,'default'>,number>
export interface RequestTimeout {
  timeout_class:TimeoutClass
  timeout_seconds:number
}
export interface ActiveRequest extends RequestTimeout {
  request_id:string
  model:string
  employee:string
  elapsed_ms:number
  quiet_ms:number
  phase:'waiting'|'reasoning'|'output'|'tool'
  warning:'none'|'slow'|'stalled'
}
export interface ActiveSnapshot extends ProgressThresholds {
  requests:ActiveRequest[]
}

// Never apply today's timeout policy retroactively to historical requests.
export function timeoutLabel(data?:Partial<RequestTimeout>) {
  const key = data?.timeout_class
  const seconds = data?.timeout_seconds
  return key && Object.hasOwn(timeoutClasses,key) && seconds && seconds>0
    ? timeoutClasses[key]+' · '+seconds+' 秒' : ''
}
export function progressThresholds({warn_seconds:warn, alert_seconds:alert}:ProgressThresholds) {
  return '连续无进展 '+warn+' 秒预警，'+alert+' 秒告警'
}

export function phaseLabel(phase:ActiveRequest['phase']) {
  switch (phase) {
    case 'waiting': return '等待首个事件'
    case 'reasoning': return '推理'
    case 'output': return '模型输出'
    case 'tool': return '工具调用'
    default: return '未记录'
  }
}
export function duration(ms:number) {
  if (!Number.isFinite(ms) || ms < 0) return '—'
  if (ms < 1000) return '<1 秒'
  const seconds = Math.floor(ms/1000)
  return seconds < 60 ? seconds+' 秒' : Math.floor(seconds/60)+' 分 '+seconds%60+' 秒'
}

// Only server-observed progress determines the level. An empty interval
// on a non-streaming request gives no evidence of a particular phase.
const severity = {none:0, slow:1, stalled:2}
export function requestActivity(snapshot?:ActiveSnapshot) {
  const rows = [...(snapshot?.requests ?? [])]
  rows.sort((a,b) => severity[b.warning]-severity[a.warning] || b.quiet_ms-a.quiet_ms || b.elapsed_ms-a.elapsed_ms)
  return {
    rows,
    slow:rows.filter(r => r.warning==='slow').length,
    stalled:rows.filter(r => r.warning==='stalled').length,
  }
}
