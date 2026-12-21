import { ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'

export interface Session { setup: boolean; authenticated: boolean; api_base: string }
export interface EmployeeInfo {
  name: string; department: string; enabled: boolean; models: string[]
  channel_ids: number[] | null // null preserves legacy model access. [] grants no access.
  quota: number; daily_quota: number; weekly_quota: number; total_quota: number
}
export interface Employee extends EmployeeInfo {
  team_id: number; team_name: string
  id: number; keys: GatewayKey[]
  spent: number; daily_spent: number; weekly_spent: number; total_spent: number
}
export interface GatewayKey {
  expires_at?: string | null; replaced_by?: number | null
  id: number; name: string; prefix: string; enabled: boolean; created_at: string; last_used_at: string | null
}
export interface Channel {
  owner_employee_id?: number
  breaker?: ChannelIssue
  protocol: 'openai' | 'anthropic'
  auth_type: 'api_key' | 'chatgpt'
  email?: string
  plan?: string
  id: number; name: string; base_url: string; enabled: boolean; priority: number; has_key: boolean
}
export interface ChatGPTSession {
  method?: 'browser' | 'device'
  user_code?: string
  manual_callback?: boolean
  callback_submitted?: boolean
  reading_quota?: boolean
  quota?: Pick<UsageWindow, 'five' | 'seven' | 'updated_at' | 'credits' | 'resets' | 'plan'>
  id: string
  status: 'waiting' | 'authorized' | 'failed' | 'expired'
  auth_url?: string
  expires_at: string
  email?: string
  plan?: string
  error?: string
}
export interface ChannelAuthorization {
  ready: boolean
  quota?: ChatGPTSession['quota']
  id?: string
  email?: string
}
export interface WindowSample {
  percent: number
  reset_at?: string
}
export interface UsageWindow {
  id: string
  kind: 'codex' | 'sub2api' | 'header'
  name: string
  channel_id?: number
  account_id?: number
  base_url?: string
  updated_at?: string
  plan?: string
  credits?: string
  resets?: number
  invites?: number
  invites_at?: string
  five?: WindowSample
  seven?: WindowSample
  needs_reauth?: boolean
  previous_credits?: boolean
  previous_resets?: boolean
  error?: string
}
export interface Route {
  id: number; name: string; upstream_model: string; channel_id: number; enabled: boolean
  input_price: number; output_price: number
}
export const reviewLabels: Record<string,string> = {matched:'账单一致',variance:'存在差额',no_charge:'上游未计费'}
export interface LogEntry {
  reviewed_at?: string | null; review_result: string
  overage_cost:number; priced_cost:number; uncertain:boolean
  key_id: number; channel_id: number; upstream_model: string; auth_type: string; held_cost: number
  id: number; created_at: string; employee_id: number; employee: string; department: string
  key_name: string; model: string; channel: string; input_tokens: number; output_tokens: number
  cost: number; status: number; duration_ms: number; error: string; request_id: string; estimated: boolean
}
export interface UsageSummary {
  unreviewed:number; review:number; overage_cost:number; priced_cost:number
  requests:number; success:number; failed:number; pending:number; estimated:number
  input_tokens:number; output_tokens:number; tokens:number; cost:number; held_cost:number; avg_ms:number
  limited:number; server_error:number; estimated_cost:number
}
export type ReportFiltersValue = Record<string,string>
export function reportRange(label='本月') {
  const day = new Date((new Date()).toLocaleDateString('sv-SE',{timeZone:'Asia/Shanghai'})+'T00:00:00Z')
  const date = (offset:number) => new Date(day.getTime()+offset*86400000).toISOString().slice(0,10)
  const first=1-day.getUTCDate()
  switch(label) {
    case '今天':return {from:date(0),to:date(0)}
    case '昨天':return {from:date(-1),to:date(-1)}
    case '近 7 天':return {from:date(-6),to:date(0)}
    case '近 30 天':return {from:date(-29),to:date(0)}
    case '本周':return {from:date(-((day.getUTCDay()+6)%7)),to:date(0)}
    case '上月':return {from:date(first-1).slice(0,7)+'-01',to:date(first-1)}
    default:return {from:date(first),to:date(0)}
  }
}
export function reportParams(hash:string):ReportFiltersValue {
  const params = new URLSearchParams(hash.slice(hash.indexOf('?')+1))
  const fields = ['from','to','employee_id','team_id','department','department_empty','key_id','channel_id','channel','channel_empty','model','request_id','status','estimated','auth_type','review','weekday','hour','code','min_ms']
  return Object.fromEntries(fields.filter(k=>params.get(k)).map(k=>[k,params.get(k)!]))
}
export function reportPage(query:URLSearchParams) {
  const page=Number(query.get('page'))
  return Number.isInteger(page) && page>0 && page<=10000000 ? page : 1
}
export function saveReportView(view:'logs'|'dashboard', params:URLSearchParams) {
  const current=location.hash.slice(1).split('?')[0]||'dashboard'
  if (current!==view) return
  const hash='#'+view+(params.size?'?'+params:'')
  if(location.hash!==hash) history.replaceState(history.state,'',hash)
}
export interface Ranking extends UsageSummary { name:string;filter:ReportFiltersValue }
export interface Daily extends UsageSummary { date:string }
export interface HourUsage {
  weekday:number; hour:number; requests:number; tokens:number; cost:number; failed:number
}
export interface UsageQuality {
  p50_ms:number; p95_ms:number; p99_ms:number; max_ms:number
  peak_rpm:number; peak_rpm_at:string; peak_tpm:number; peak_tpm_at:string
  employees:number; models:number; channels:number
  statuses:{status:number;requests:number}[]
  heatmap:HourUsage[]
}
export interface Dashboard {
  as_of:string; quality:UsageQuality; previous_trend?:Daily[]
  previous?:UsageSummary; previous_from?:string; previous_to?:string; previous_aligned?:boolean
  active_employees: number; active_keys: number; active_channels: number; active_models: number
  trend:Daily[]; hourly:boolean; ranking:Ranking[]; group_total:number; summary:UsageSummary
}
export interface Settings {
  codex_usage_url?: string; codex_usage_bundle?: boolean; codex_usage_ca?: string
  api_base: string; lan_base: string; port: number; timezone: string; version: string
  concurrency: number; timeout: number; lan_enabled: boolean
}
export interface ChannelIssue {
  state:'degraded'|'open'|'half_open'; failures:number; reason:string; model?:string; retry_at?:string; probing:boolean
}
export interface Operations {
  watchdog:{state:'running'|'inactive'|'unknown';heartbeat_at:string;restart_count:number}
  backup:{status:'ok'|'running'|'stale'|'error'|'unknown';checked_at:string;last_success:string;size_bytes:number}
  lan_configured:boolean;lan_enabled:boolean;lan_tls:boolean;cert_expires?:string
  issues:Record<number,ChannelIssue>
}

export const session = ref<Session>()
export const settings = ref<Settings>()
export const reload = ref(0)
export const attentionRefresh = ref(0)
export async function api<T = unknown>(path: string, method = 'GET', body?: unknown, signal?: AbortSignal): Promise<T> {
  const options: RequestInit = { method, cache: 'no-store', credentials: 'same-origin' }
  if (method !== 'GET') {
    options.headers = { 'Content-Type': 'application/json' }
    options.body = JSON.stringify(body ?? {})
  }
  const controller = new AbortController()
  const timer = setTimeout(() => controller.abort(), path.startsWith('/windows/') || path.startsWith('/oauth/') ? 35000 : 25000)
  try {
    const res = await fetch('/admin/api' + path, { ...options, signal: signal ? AbortSignal.any([signal,controller.signal]) : controller.signal })
    const result = await res.json()
    signal?.throwIfAborted()
    if (res.status === 401 && session.value?.authenticated && result.error !== '密码错误') clearSession()
    if (!res.ok) throw new Error(result.error || '请求失败（' + res.status + '）')
    if (method !== 'GET' && /^\/(employees|keys|channels|logs)\//.test(path + '/')) attentionRefresh.value++
    return result as T
  } catch (e) {
    if (signal?.aborted) throw e
    const msg = controller.signal.aborted ? '请求超时，请稍后重试'
      : e instanceof TypeError || e instanceof DOMException || e instanceof SyntaxError
      ? '无法连接管理服务，请确认网关正在运行后重试'
      : e instanceof Error ? e.message : '请求失败，请重试'
    ElMessage.error({ message: msg, grouping: true, duration: 4500 })
    throw new Error(msg)
  } finally { clearTimeout(timer) }
}

export function clearSession() {
  settings.value = undefined
  session.value = { authenticated: false, setup: false, api_base: '' }
}
export function usd(value = 0): string {
  return '$' + Number(value).toLocaleString('en-US', { minimumFractionDigits: 2, maximumFractionDigits: 9 })
}
export function int(value = 0): string { return Number(value).toLocaleString('en-US') }
export function when(value?: string | null) {
  if (!value || value.startsWith('0001-')) return '—'
  return new Date(value).toLocaleString('sv-SE', { hour12: false, timeZone: 'Asia/Shanghai' })
}
export function passwordCheck(pwd: string, confirm: string) {
  if ([...pwd.trim()].length < 12 || new TextEncoder().encode(pwd).length > 72) {
    ElMessage.warning('密码至少 12 个字符，最多 72 字节')
    return false
  }
  if (pwd !== confirm) { ElMessage.warning('两次输入的密码不一致'); return false }
  return true
}
export async function ask(title: string, message: string, action: string) {
  try {
    await ElMessageBox.confirm(message, title, { type: 'warning', confirmButtonText: action, cancelButtonText: '取消',
      confirmButtonClass: 'danger-button', closeOnClickModal: false })
    return true
  } catch { return false }
}
export async function copy(value: string) {
  try {
    await navigator.clipboard.writeText(value)
    ElMessage.success('已复制')
  } catch { ElMessage.warning('浏览器无法访问剪贴板，请选中文本后手动复制') }
}
export function endpoint() {
  const s = settings.value
  return (s?.lan_enabled && s.lan_base) || s?.api_base || session.value?.api_base || ''
}
