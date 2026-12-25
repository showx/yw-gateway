import { ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { resetUnknown } from './channelReset.ts'
import type { RequestTiming } from './requestTiming'
import type { TimeoutPolicy } from './activeRequests'

export interface Session { setup: boolean; setup_blocked?: boolean; authenticated: boolean; api_base: string }
export function validSessionHours(hours:unknown): hours is number {
  return typeof hours === 'number' && Number.isInteger(hours) && hours >= 1 && hours <= 720
}
export interface EmployeeInfo {
  name: string; team_id: number; enabled: boolean; models: string[]
  rpm: number | null // null follows the global limit, 0 is unlimited.
  channel_ids: number[] | null // null keeps legacy access. [] has no personal grants.
  quota: number; daily_quota: number; weekly_quota: number; total_quota: number
}
export interface Employee extends EmployeeInfo {
  team_name: string
  revision: string
  team_channel_ids?: number[]; team_models?: string[]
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
  cache_read_price: number | null; cache_write_price: number | null
  effective_cache_read_price: number; effective_cache_write_price: number
}
export const reviewLabels: Record<string,string> = {matched:'账单一致',variance:'存在差额',no_charge:'上游未计费'}
export interface LogEntry {
  timing?: RequestTiming
  output_tps: number | null
  cache_hit_rate: number | null // Percentage of input tokens read from cache.
  cached_input_tokens: number | null
  uncached_input_tokens: number | null
  reviewed_at?: string | null; review_result: string
  overage_cost:number; priced_cost:number; uncertain:boolean
  key_id: number; channel_id: number; upstream_model: string; auth_type: string; held_cost: number
  id: number; created_at: string; employee_id: number; employee: string; team_id: number; team_name: string
  key_name: string; model: string; channel: string; input_tokens: number; output_tokens: number
  cache_read_tokens: number; cache_write_tokens: number
  input_estimated?: boolean; output_estimated?: boolean
  input_price?: number; output_price?: number; cache_read_price?: number; cache_write_price?: number
  cost: number; status: number; duration_ms: number; error: string; request_id: string; estimated: boolean
}
export interface UsageSummary {
  unreviewed:number; review:number; overage_cost:number; priced_cost:number
  requests:number; success:number; failed:number; pending:number; estimated:number
  input_tokens:number; output_tokens:number; tokens:number; cost:number; held_cost:number; avg_ms:number
  cache_read_tokens:number; cache_write_tokens:number
  limited:number; server_error:number; estimated_cost:number
}
export type ReportFiltersValue = Record<string,string>
export { reportRange } from './reportDates.ts'
export function reportParams(hash:string):ReportFiltersValue {
  const params = new URLSearchParams(hash.slice(hash.indexOf('?')+1))
  const fields = ['from','to','employee_id','team_id','key_id','channel_id','channel','channel_empty','model','request_id','status','estimated','auth_type','review','weekday','hour','code','min_ms']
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
  employees:number; models:number; channels:number; incomplete:number
  statuses:{status:number;requests:number}[]
  heatmap:HourUsage[]
}
export interface Dashboard {
  as_of:string; quality:UsageQuality; previous_trend?:Daily[]
  previous?:UsageSummary; previous_from?:string; previous_to?:string; previous_aligned?:boolean
  active_employees: number; active_keys: number; active_channels: number; active_models: number
  trend:Daily[]; hourly:boolean; ranking:Ranking[]; group_total:number; summary:UsageSummary
}
export interface ResponsesBodyLimit {
  max_mib: number; config_mib: number; overridden: boolean
}
export interface ChatGPTOutputLimit {
  max_kib: number; config_kib: number; overridden: boolean
}
export interface TrafficPolicy {
  chatgpt_concurrency: number; rpm: number; token_limit: number; cost_limit: number
}
interface UsageCertificateStatus { expires:string; legacy:boolean }
export interface Settings {
  session_hours: number
  usage_cert?:UsageCertificateStatus|null
  timeout_policy?: TimeoutPolicy
  traffic_policy: TrafficPolicy
  responses_body: ResponsesBodyLimit
  chatgpt_output: ChatGPTOutputLimit
  codex_usage_url?: string; codex_usage_bundle?: boolean; codex_usage_ca?: string
  api_base: string; lan_base: string; port: number; timezone: string; version: string
  concurrency: number; timeout: number; lan_enabled: boolean; lan_http_compat?: boolean
}
export interface ChannelIssue {
  state:'degraded'|'open'|'half_open'; failures:number; reason:string; model?:string; retry_at?:string; probing:boolean
}
export interface Operations {
  usage_tls_required?:boolean; usage_port_unavailable?:boolean; usage_cert?:UsageCertificateStatus|null
  watchdog:{state:'running'|'inactive'|'unknown';heartbeat_at:string;restart_count:number}
  backup:{status:'ok'|'running'|'stale'|'error'|'unknown';checked_at:string;last_success:string;size_bytes:number}
  lan_configured:boolean;lan_enabled:boolean;lan_tls:boolean;lan_http_compat?:boolean;cert_expires?:string
  lan_http_last_seen?:string|null
  issues:Record<number,ChannelIssue>
}

export const session = ref<Session>()
export const settings = ref<Settings>()
export const reload = ref(0)
export const attentionRefresh = ref(0)

// A success without a one-time credential cannot be treated as a usable receipt.
function validReceipt(path:string, method:string, data:unknown) {
  if (!data || typeof data !== 'object' || Array.isArray(data)) return false
  if (method === 'PUT' && path === '/settings/session') return 'session_hours' in data && validSessionHours(data.session_hours)
  if (method !== 'POST') return true
  const item = data as Record<string,unknown>
  const key = (value:unknown) => typeof value === 'string' && /^sk-yw-[A-Za-z0-9_-]{43}$/.test(value)
  if (path === '/employees/batch') return item.ok === true && typeof item.updated === 'number' &&
    Number.isSafeInteger(item.updated) && item.updated >= 0
  if (/^\/(employees|employees\/\d+\/keys|keys\/\d+\/rotate)$/.test(path)) return key(item.key)
  if (path === '/employees/import') return Array.isArray(item.skipped) && Array.isArray(item.created) &&
    item.created.every(row => row?.id && typeof row.name === 'string' && key(row.key))
  if (/^\/leaders(\/\d+\/reset-password)?$/.test(path)) return typeof item.username === 'string' &&
    typeof item.password === 'string' && item.password.length > 0
  return true
}

export async function api<T = unknown>(path: string, method = 'GET', body?: unknown, signal?: AbortSignal, feedback:'toast'|'inline'='toast'): Promise<T> {
  const started = session.value
  const options: RequestInit = { method, cache: 'no-store', credentials: 'same-origin' }
  if (method !== 'GET') {
    options.headers = { 'Content-Type': 'application/json' }
    options.body = JSON.stringify(body ?? {})
  }
  const controller = new AbortController()
  const useReset = method === 'POST' && /^\/channels\/\d+\/use-reset$/.test(path)
  const readOnly = method === 'GET' || /^\/(login|network\/probe|settings\/codex-cli\/refresh|windows\/[^/]+\/(refresh|invites))$/.test(path)
  // The server may already have committed a write. Do not suggest a blind retry.
  function unconfirmed(reason:string, readMessage = reason) {
    if (readOnly) return readMessage
    if (useReset) return resetUnknown
    if (path === '/logout') return reason+'，退出结果未确认，请刷新页面核对登录状态'
    return reason+'，操作结果未确认，请先刷新核对，勿重复提交'
  }
  const timeout = useReset ? 60000 : path.startsWith('/windows/') || path.startsWith('/oauth/') ? 35000 : 25000
  const timer = setTimeout(() => controller.abort(), timeout)
  let expired = false
  try {
    const res = await fetch('/admin/api' + path, { ...options, signal: signal ? AbortSignal.any([signal,controller.signal]) : controller.signal })
    // Error pages may have an empty or non-JSON body. Keep their HTTP status.
    const result = res.ok ? await res.json() : await res.json().catch(() => undefined)
    signal?.throwIfAborted()
    if (started !== session.value) throw new DOMException('登录状态已更新', 'AbortError')
    if (!res.ok) {
      const detail = typeof result?.error === 'string' ? result.error : ''
      expired = res.status === 401 && !!started?.authenticated && !(path === '/password' && detail === '密码错误')
      const reason = '请求失败（' + res.status + '）'
      if (expired) throw new Error('登录已失效，请重新登录')
      throw new Error(detail || (useReset || res.status >= 500 ? unconfirmed(reason) : reason))
    }
    if (method !== 'GET' && !validReceipt(path, method, result)) throw new SyntaxError()
    if (method !== 'GET' && /^\/(employees|keys|channels|logs)\//.test(path + '/')) attentionRefresh.value++
    return result as T
  } catch (e) {
    if (signal?.aborted || started !== session.value) throw e
    if (expired) clearSession()
    const msg = controller.signal.aborted && !expired ? unconfirmed('请求超时', '请求超时，请稍后重试')
      : e instanceof SyntaxError ? unconfirmed('无法读取返回数据', '无法读取返回数据，请刷新重试')
      : e instanceof TypeError || e instanceof DOMException ? unconfirmed('连接中断', '无法连接管理服务，请确认网关正在运行后重试')
      : e instanceof Error ? e.message : '请求失败，请重试'
    if (feedback === 'toast' || expired) ElMessage.error({ message: msg, grouping: true, duration: 4500 })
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
    return true
  } catch {
    ElMessage.warning('浏览器无法访问剪贴板，请选中文本后手动复制')
    return false
  }
}
export function endpoint() {
  const s = settings.value
  return (s?.lan_enabled && s.lan_base) || s?.api_base || session.value?.api_base || ''
}
