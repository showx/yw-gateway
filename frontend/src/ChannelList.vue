<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { ElMessage, ElSwitch } from 'element-plus'
import { Boxes, Copy, KeyRound, Network, RefreshCw, Search, ShieldCheck, Ticket } from 'lucide-vue-next'
import { api, ask, attentionRefresh, copy, endpoint, settings, when, type Channel, type Route, type UsageWindow, type ChatGPTSession } from './api'
import { resetReceipt, resetRequest, type ResetResult } from './channelReset'
import { historical, quotaStatus, type QuotaStatus } from './windowTime'
import { employeeUnbound } from './employeeChannels'
import WindowBars from './WindowBars.vue'
import {useOperations} from './useOperations'

const props = defineProps<{
  channels:Channel[]; models:Route[]; now:number
  busy:boolean; editing:boolean; loaded:boolean; failed:boolean
}>()
const emit = defineEmits<{
  edit:[channel:Channel, needsReauth:boolean]; remove:[channel:Channel]; pick:[channel:Channel]
  reauthorize:[channel:Channel, needsReauth:boolean]; enabled:[id:number, enabled:boolean]; retry:[]
}>()
const initialFilters = new URLSearchParams(location.hash.split('?')[1])
const initialID = initialFilters.get('channel_id') || ''
const query = ref(/^[1-9]\d*$/.test(initialID) ? '#'+initialID : '')
const type = ref<'' | Channel['auth_type']>('')
const initialStatus = initialFilters.get('status') || ''
const quotaOptions = [
  {key:'exhausted',label:'余量已用尽'},
  {key:'low',label:'余量偏低 ≤20%'},
  {key:'stale',label:'余量待更新'}
] as const
const status = ref(['enabled','disabled','personal','unbound','empty','reauth','incident','window_error',...quotaOptions.map(q=>q.key)].includes(initialStatus) ? initialStatus : '')
watch([status,query],([value,search])=>{
  if (location.hash.split('?')[0]!=='#channels') return
  const params=new URLSearchParams(location.hash.split('?')[1])
  if (value) params.set('status',value)
  else params.delete('status')
  if (/^#[1-9]\d*$/.test(search.trim())) params.set('channel_id',search.trim().slice(1))
  else params.delete('channel_id')
  history.replaceState(history.state,'','#channels'+(params.size?'?'+params:''))
})
const {state:health,failed:stale}=useOperations()
const incidents=computed<Record<number,Channel['breaker']>>(()=>health.value?.issues ?? Object.fromEntries(props.channels.map(c=>[c.id,c.breaker])))
const fetching = ref(new Set<number>())
const toggling = ref(new Set<number>())
const resetting = ref(0)
const windows = ref<Record<number,UsageWindow>>({})
const received = ref(false)
const updated = new Map<number,number>()
const readAt = new Map<number,number>()
const failedRefresh = new Set<number>()
const cacheFailed = ref(false)
const sampledAt = ref(0)
const stats = computed(() => {
  const count:Record<number,number> = {}
  for (const m of props.models) count[m.channel_id] = (count[m.channel_id] || 0) + 1
  return count
})
const hasOAuth = computed(() => props.channels.some(c=>c.auth_type==='chatgpt'))
function needsLogin(c:Channel) {
  return c.auth_type==='chatgpt' && !employeeUnbound(c) && (!c.has_key || !!windows.value[c.id]?.needs_reauth)
}
function sampleFailed(c:Channel) {
  return c.auth_type==='chatgpt' && c.has_key && !needsLogin(c) && !!windows.value[c.id]?.error
}
const expired = computed(()=>props.channels.filter(needsLogin).length)
const errors = computed(()=>props.channels.filter(sampleFailed).length)
const quotaByChannel = computed(() => {
  const byID:Record<number,QuotaStatus> = {}
  const counts = {exhausted:0,low:0,stale:0,unknown:0,normal:0}
  for (const c of props.channels) {
    const state = employeeUnbound(c) || needsLogin(c) ? 'unknown' : quotaStatus(windows.value[c.id], Math.max(sampledAt.value,props.now))
    byID[c.id]=state
    counts[state]++
  }
  return {byID,counts}
})
const byQuota = computed(()=>quotaOptions.some(o=>o.key===status.value))
const visibleAlerts = computed(()=>quotaOptions.filter(o=>quotaByChannel.value.counts[o.key] || status.value===o.key))
function showExpired() {
  clear()
  status.value='reauth'
}
const filtered = computed(() => {
  const q = query.value.trim().toLowerCase()
  return props.channels.filter(c=>{
    if (type.value && c.auth_type!==type.value) return false
    if (status.value==='enabled' && !c.enabled || status.value==='disabled' && c.enabled) return false
    if (status.value==='personal' && !c.owner_employee_id || status.value==='unbound' && !employeeUnbound(c)) return false
    if (status.value==='empty' && stats.value[c.id]) return false
    if (status.value==='reauth' && !needsLogin(c)) return false
    if (status.value==='window_error' && !sampleFailed(c)) return false
    if (byQuota.value && quotaByChannel.value.byID[c.id]!==status.value) return false
    if (status.value==='incident' && !(c.enabled && incidents.value[c.id])) return false
    if (/^#\d+$/.test(q)) return q==='#'+c.id
    return !q || [c.name,c.email,c.base_url,c.plan,c.owner_employee_id && '员工 #'+c.owner_employee_id].some(value=>value && value.toLowerCase().includes(q))
  })
})
const targets = computed(()=>filtered.value.filter(c=>c.auth_type==='chatgpt' && c.enabled && c.has_key))
const emptyMessage = computed(()=>{
  if (!props.loaded) return '正在加载…'
  if ((byQuota.value || status.value==='reauth' || status.value==='window_error') && !received.value) return '尚未取得登录和用量状态'
  if (query.value || type.value) return '没有匹配的渠道'
  if (status.value==='reauth') return '暂无需要重新授权的渠道'
  if (status.value==='window_error') return '暂无用量查询异常'
  return status.value ? '没有匹配的渠道' : '还没有渠道'
})
function clear() {
  query.value = type.value = status.value = ''
}
function saved(id:number, replaced:boolean, quota?:ChatGPTSession['quota']) {
  // Stay in the queue while other accounts still need attention.
  if (status.value!=='reauth' || !filtered.value.some(c=>c.id!==id)) clear()
  if (replaced) {
    updated.set(id,performance.now())
    failedRefresh.delete(id)
    if (quota) windows.value[id] = {id:'ch-'+id,channel_id:id,name:'',kind:'header',...quota}
    else delete windows.value[id]
  }
}
// A slower list request must not overwrite a just-refreshed quota or a new grant.
function receive(samples:UsageWindow[], startedAt:number) {
  received.value=true
  for (const sample of samples) {
    const id = sample.channel_id
    if (!id || Math.max(updated.get(id) || 0, readAt.get(id) || 0) > startedAt) continue
    readAt.set(id,startedAt)
    if (failedRefresh.has(id) && !sample.error && !sample.needs_reauth && windows.value[id]?.updated_at===sample.updated_at) continue
    failedRefresh.delete(id)
    windows.value[id] = sample
  }
}

let alive = true
const auto = ref<boolean>()
const savingAuto = ref(false)
const autoFailed = ref(false)
let autoRevision = 0
async function syncAuto(enabled?:boolean) {
  if (!hasOAuth.value || savingAuto.value) return
  // A cache sync started before a change must not undo the saved switch.
  const request = ++autoRevision
  const saving = enabled !== undefined
  savingAuto.value = saving
  autoFailed.value = false
  try {
    const state = await api<{enabled:boolean}>('/settings/channel-quota', saving ? 'PUT' : 'GET',
      saving ? {enabled} : undefined, undefined, saving ? 'toast' : 'inline')
    if (!alive || request !== autoRevision) return
    if (typeof state?.enabled !== 'boolean') throw new Error()
    auto.value = state.enabled
    if (saving) ElMessage.success(state.enabled ? '已开启后台刷新，适用于全部已启用且授权有效的 ChatGPT 渠道' : '已关闭渠道用量自动刷新')
  } catch {
    if (alive && request === autoRevision) {
      auto.value = undefined
      autoFailed.value = true
    }
  } finally {
    if (request === autoRevision) savingAuto.value = false
  }
}
watch(hasOAuth, available=>{ if (available) void syncAuto() }, {immediate:true})

// The gateway queries providers. This page only polls local state.
let syncing = false
async function syncCache() {
  if (syncing || !alive || !props.channels.length || props.busy || props.editing || document.hidden) return
  syncing = true
  void syncAuto()
  const started = performance.now()
  try {
    const rows = await api<UsageWindow[]>('/windows')
    if (alive) {
      receive(rows.filter(row=>row.kind==='header'),started)
      cacheFailed.value = false
    }
  } catch { cacheFailed.value = true }
  finally { syncing=false }
}
const cacheTimer = window.setInterval(syncCache,60000)
document.addEventListener('visibilitychange',syncCache)
const queued = new Set<number>()
async function refresh(c:Channel) {
  if (!alive || c.auth_type!=='chatgpt' || !c.has_key || fetching.value.has(c.id) || resetting.value===c.id) return
  // Manual queries take a queued channel out of the next batch slot.
  queued.delete(c.id)
  const startedAt=performance.now()
  fetching.value.add(c.id)
  try {
    const item = await api<UsageWindow>('/windows/ch-'+c.id+'/refresh','POST')
    if (alive && item.channel_id===c.id && (updated.get(c.id) || 0)<=startedAt) {
      if (!!windows.value[c.id]?.needs_reauth !== !!item.needs_reauth) attentionRefresh.value++
      windows.value[c.id]=item
      failedRefresh.delete(c.id)
      updated.set(c.id,performance.now())
      sampledAt.value=Date.now()
    }
  } catch {
    if (alive && (updated.get(c.id) || 0)<=startedAt) {
      const last = windows.value[c.id] ?? {id:'ch-'+c.id,channel_id:c.id,name:c.name,kind:'header'}
      windows.value[c.id]={...last,error:'本次查询未完成，请稍后重试。'}
      failedRefresh.add(c.id)
      updated.set(c.id,performance.now())
    }
  }
  finally { fetching.value.delete(c.id) }
}
function channelBusy(id:number) {
  return props.busy || fetching.value.has(id) || toggling.value.has(id) || resetting.value===id
}
async function useReset(c:Channel) {
  const id = c.id
  if (!alive || resetting.value || channelBusy(id) || props.editing || props.failed) return
  const request = resetRequest(c,windows.value[id],Date.now())
  if (!request) return ElMessage.warning('请先查询最新用量并核对授权账号')
  resetting.value=id
  queued.delete(id)
  try {
    const confirmed = await ask('确认使用 1 张重置卡？',
      '渠道 #'+id+'「'+request.name+'」将使用 '+request.email+' 的 1 张重置卡（当前可用 '+request.resets+' 张）。重置后无法撤销，请确认已获得账号本人同意。',
      '确认使用 1 张')
    if (!confirmed || !alive) return
    // The local cache, authorization or channel name may have changed during confirmation.
    const current = resetRequest(props.channels.find(row=>row.id===id),windows.value[id],Date.now())
    if (props.failed || props.busy || props.editing || !current || current.email!==request.email ||
        current.name!==request.name || current.updated_at!==request.updated_at || current.resets!==request.resets) {
      return ElMessage.warning('渠道或用量信息已变化，请查询后重新核对')
    }
    let item:UsageWindow|undefined
    try {
      const result = resetReceipt(id,await api<ResetResult>('/channels/'+id+'/use-reset','POST',request))
      item=result.window
      ElMessage({type:result.warning?'warning':'success',message:'渠道 #'+id+' · '+result.message,duration:result.warning?7000:3500})
    } catch { /* api reports errors. Do not retry a possibly completed redemption. */ }
    if (!alive) return
    updated.set(id,performance.now())
    sampledAt.value=Date.now()
    if (item) {
      windows.value[id]=item
      failedRefresh.delete(id)
    } else {
      windows.value[id]={...windows.value[id],error:'请查询最新用量并核对重置卡使用记录。'}
      failedRefresh.add(id)
      void syncCache()
    }
  } finally { resetting.value=0 }
}
const batch = ref(false)
async function refreshList() {
  if (batch.value || props.busy || props.editing || !alive || document.hidden) return
  const ids = targets.value.filter(c=>!fetching.value.has(c.id)).map(c=>c.id)
  if (!ids.length) return
  ids.forEach(id=>queued.add(id))
  batch.value=true
  // Bound the number of Codex processes even with many enabled accounts.
  async function worker(){
    while (ids.length && alive && !document.hidden && !props.editing && !props.busy) {
      const id = ids.shift()!
      if (!queued.delete(id)) continue
      const c = targets.value.find(c=>c.id===id)
      if (c && !toggling.value.has(id)) await refresh(c)
    }
  }
  try {await Promise.all([worker(),worker()])}
  finally {queued.clear();batch.value=false}
}
onBeforeUnmount(()=>{
  alive=false
  window.clearInterval(cacheTimer)
  document.removeEventListener('visibilitychange',syncCache)
})
async function toggle(c:Channel) {
  if (toggling.value.has(c.id) || props.busy || resetting.value===c.id || employeeUnbound(c)) return
  toggling.value.add(c.id)
  const enabled = !c.enabled
  try {
    await api('/channels/'+c.id+'/enabled','PUT',{enabled})
    emit('enabled',c.id,enabled)
    ElMessage.success(enabled ? '渠道已启用' : '渠道已停用')
  } catch { /* The displayed switch stays unchanged on failure. */ }
  finally { toggling.value.delete(c.id) }
}
defineExpose({saved,refresh,receive})
</script>
<template>
  <section class="panel channels" aria-label="转发渠道">
    <div class="filters">
      <div class="with-icon search"><Search/><input type="search" v-model="query" placeholder="名称、邮箱、地址或 #编号" aria-label="搜索渠道"/></div>
      <select v-model="type" aria-label="认证方式筛选">
        <option value="">全部认证方式</option>
        <option value="chatgpt">ChatGPT 授权</option>
        <option value="api_key">API Key</option>
      </select>
      <select v-model="status" aria-label="状态筛选">
        <option value="">全部状态</option><option value="enabled">已启用</option><option value="disabled">已停用</option>
        <option value="personal">员工专属</option><option value="unbound">员工已解绑</option>
        <option value="empty">未配置模型</option>
        <option value="reauth">待重新授权{{received?' ('+expired+')':''}}</option>
        <option value="window_error">用量查询异常{{received?' ('+errors+')':''}}</option>
        <option v-for="o in quotaOptions" :key="o.key" :value="o.key">{{o.label}}{{received?' ('+quotaByChannel.counts[o.key]+')':''}}</option>
        <option value="incident">近期故障</option>
      </select>
      <div v-if="hasOAuth" class="tools">
        <button v-if="autoFailed" class="link" @click="syncAuto()">自动刷新状态未知，重新读取</button>
        <label v-else title="开启后，网关立即查询全部已启用且授权有效的 ChatGPT 渠道，之后每 3 分钟刷新一次。关闭页面或更改筛选条件不影响后台刷新。">
          <ElSwitch size="small" aria-label="自动刷新全部已启用的 ChatGPT 渠道用量" :model-value="auto ?? false"
            :loading="savingAuto || auto===undefined" :disabled="savingAuto || auto===undefined" @change="syncAuto(!auto)"/>
          后台每 3 分钟刷新
        </label>
        <button class="btn small" :disabled="batch || !targets.length || busy" @click="refreshList()"
          title="查询当前筛选结果中已启用的 ChatGPT 渠道">
          <RefreshCw :class="{spin:batch}"/>{{ batch?'刷新中…':'刷新用量' }}
        </button>
      </div>
    </div>
    <div v-if="received && visibleAlerts.length" class="quota-alerts" aria-label="余量筛选">
      <span>全部渠道</span>
      <button type="button" v-for="o in visibleAlerts" :key="o.key" :class="o.key"
        :aria-pressed="status===o.key" @click="status=status===o.key?'':o.key">
        {{o.label}} <b>{{quotaByChannel.counts[o.key]}}</b>
      </button>
      <span>按可用窗口中余量最低的一项判断</span>
    </div>
    <div class="notice" v-if="failed" role="alert">加载渠道失败，已保留上次列表。<button class="link" @click="emit('retry')">重试</button></div>
    <div class="notice" v-if="stale" role="alert">状态更新失败，当前显示上次检查结果。</div>
    <div class="notice" v-if="cacheFailed" role="alert">未能同步渠道余量，当前显示上次记录。<button class="link" @click="syncCache">重试</button></div>
    <div class="notice" v-if="expired && status!=='reauth'" role="status">
      <span>{{expired}} 个 ChatGPT 渠道需要重新授权。<template v-if="auto">后台自动刷新会跳过这些渠道。</template></span>
      <button class="link" @click="showExpired">查看渠道</button>
    </div>
    <div class="table-wrap" v-if="filtered.length">
      <table>
        <thead><tr>
          <th>渠道名称 <span class="badge">{{filtered.length}}</span></th><th>用量窗口 · 剩余比例 / 距重置</th>
          <th>优先级</th><th>模型</th><th>启用</th><th class="right">操作</th>
        </tr></thead>
        <tbody>
          <tr v-for="c in filtered" :key="c.id">
            <td class="identity">
              <strong>{{c.name}} <span class="badge">#{{c.id}}</span></strong>
              <template v-if="c.auth_type==='chatgpt'">
                <small v-if="c.email && c.email!==c.name">{{c.email}}</small>
                <div class="pills">
                  <span class="oauth"><ShieldCheck/>ChatGPT</span>
                  <a v-if="c.owner_employee_id" class="owner" :href="'#employees?employee_id='+c.owner_employee_id" title="查看所属员工">员工 #{{c.owner_employee_id}} 专属</a>
                  <span class="plan" v-if="!employeeUnbound(c) && (windows[c.id]?.plan || c.plan)">{{windows[c.id]?.plan || c.plan}}</span>
                  <button v-if="endpoint() && !employeeUnbound(c)" class="address" :title="'复制网关地址 '+endpoint()" @click="copy(endpoint())">{{settings?.lan_enabled ? '局域网地址' : '本机地址'}}<Copy/></button>
                </div>
              </template>
              <template v-else>
                <small><code>{{ c.base_url }}</code></small>
                <div class="pills"><span><KeyRound/>API Key</span>{{c.protocol==='anthropic'?'Anthropic':'OpenAI 兼容'}}</div>
              </template>
            </td>
            <td v-if="employeeUnbound(c)" class="unbound">
              <strong>员工已解绑</strong>
              <small>模型配置已保留。请员工在授权页选择「管理已有专属绑定」重新绑定。</small>
            </td>
            <td v-else class="usage">
              <WindowBars :source="needsLogin(c) ? {...windows[c.id],needs_reauth:true} : windows[c.id]" :now="Math.max(sampledAt,now)" compact/>
              <div class="query-line">
                <small v-if="windows[c.id]?.updated_at">{{historical(windows[c.id],now) || needsLogin(c) ? '上次采样 ' : '更新于 '}}{{when(windows[c.id]?.updated_at)}}</small>
                <small v-else-if="c.auth_type==='api_key'">随调用更新，取决于上游响应头</small>
                <small v-else>{{fetching.has(c.id)?'正在读取用量…':windows[c.id]?.five || windows[c.id]?.seven?'采样时间未知':'尚无用量记录'}}</small>
                <button v-if="c.auth_type==='chatgpt' && c.has_key" class="link" :disabled="fetching.has(c.id) || resetting===c.id || busy"
                  @click="refresh(c)" :aria-label="'查询 '+c.name+' 的用量'">
                  <RefreshCw :class="{spin:fetching.has(c.id)}"/>{{fetching.has(c.id)?'查询中':'查询'}}
                </button>
              </div>
              <div class="extras" v-if="windows[c.id]?.credits != null || windows[c.id]?.resets != null">
                <span v-if="windows[c.id]?.credits != null">{{windows[c.id].previous_credits || needsLogin(c) || historical(windows[c.id],now) ? '上次点数' : '剩余点数'}} {{windows[c.id].credits}}</span>
                <span v-if="windows[c.id]?.resets != null">{{windows[c.id].previous_resets || needsLogin(c) || historical(windows[c.id],now) ? '上次可用重置次数' : '可用重置次数'}} {{windows[c.id].resets}}</span>
                <template v-if="c.auth_type==='chatgpt' && !needsLogin(c) && (windows[c.id]?.resets ?? 0)>0">
                  <span v-if="!c.email?.trim()">缺少账号邮箱，请重新授权</span>
                  <span v-else-if="!resetRequest(c,windows[c.id],now)">使用前请先查询用量</span>
                  <button v-else type="button" class="link use-reset" :disabled="!!resetting || channelBusy(c.id) || failed || editing"
                    :aria-label="'为渠道 #'+c.id+' '+c.name+' 使用重置卡'" @click="useReset(c)">
                    <RefreshCw v-if="resetting===c.id" class="spin"/><Ticket v-else/>{{resetting===c.id?'处理中…':'使用重置卡'}}
                  </button>
                </template>
              </div>
              <small v-if="needsLogin(c)" class="danger" role="status">{{c.owner_employee_id?'登录已失效，请员工在授权页选择「管理已有专属绑定」重新绑定。':'登录已失效，请重新授权。'}}</small>
              <small v-else-if="windows[c.id]?.error" class="danger" role="status">{{windows[c.id].error}}</small>
              <template v-if="c.enabled && incidents[c.id]">
                <small class="danger" role="status">{{incidents[c.id]!.reason}} · 连续 {{incidents[c.id]!.failures}} 次</small>
                <small v-if="incidents[c.id]!.model">受影响模型 {{incidents[c.id]!.model}}</small>
                <small v-if="incidents[c.id]!.probing">恢复检测中</small>
                <small v-else-if="incidents[c.id]!.retry_at">{{Date.parse(incidents[c.id]!.retry_at!)>now?'暂停至 '+when(incidents[c.id]!.retry_at):'等待下一次请求验证恢复'}}</small>
              </template>
            </td>
            <td data-field="优先级">{{c.priority}}</td>
            <td data-field="模型"><a class="model-count" :href="'#models?channel='+c.id" :title="'管理 '+c.name+' 的模型'">{{stats[c.id] || 0}} 个</a></td>
            <td class="switch">
              <ElSwitch size="small" :aria-label="'启用 '+c.name" :model-value="c.enabled" :loading="toggling.has(c.id)"
                :disabled="busy || resetting===c.id || toggling.has(c.id) || employeeUnbound(c)" @change="toggle(c)"/>
              <small>{{c.enabled?'已启用':'已停用'}}</small>
            </td>
            <td>
              <div class="actions" v-if="c.auth_type==='chatgpt' && (!c.owner_employee_id || c.has_key && !needsLogin(c))">
                <button v-if="!needsLogin(c)" class="link" :disabled="busy || resetting===c.id" @click="emit('pick',c)"><Boxes/>添加模型</button>
                <button v-if="!c.owner_employee_id" class="link" :class="{danger:needsLogin(c)}" :disabled="channelBusy(c.id)"
                  :aria-label="'重新授权 '+c.name" @click="emit('reauthorize',c,needsLogin(c))"><ShieldCheck/>重新授权</button>
              </div>
              <div class="actions">
                <a class="link" :href="'#dashboard?channel_id='+c.id">统计</a>
                <button class="link" :disabled="channelBusy(c.id)" @click="emit('edit',c,needsLogin(c))">编辑</button>
                <button class="link danger" :disabled="channelBusy(c.id)" @click="emit('remove',c)">删除</button>
              </div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <div class="empty" v-else-if="!failed">
      <Network/>
      <strong>{{emptyMessage}}</strong>
      <button class="btn" v-if="query || type || status" @click="clear">清空筛选</button>
      <p v-else-if="loaded">点「新增渠道」登录 ChatGPT，授权完成后即可选择模型。</p>
    </div>
  </section>
</template>
<style scoped>
.channels{container-type:inline-size}
.filters .search{width:clamp(195px,23%,265px)}
.filters select{min-width:105px}
.quota-alerts{display:flex;align-items:center;flex-wrap:wrap;gap:8px 12px;font-size:12px;color:var(--muted);padding:0 20px 14px}
.quota-alerts button{background:#f1f4f7;color:var(--soft);border:1px solid transparent;padding:4px 9px;border-radius:6px}
.quota-alerts b{font-variant-numeric:tabular-nums;margin-left:5px}
.quota-alerts .exhausted{background:#fff0ed;color:#ac3628}
.quota-alerts .low{background:#fff5e2;color:#905809}
.quota-alerts button:is(:hover,[aria-pressed=true]){border-color:currentColor}
.tools,.tools label,.pills,.pills span,.query-line,.extras{display:flex;gap:10px;align-items:center;flex-wrap:wrap}
.tools{margin-left:auto;gap:16px;color:var(--soft);font-size:13px}
.tools label{cursor:pointer;gap:7px}
.notice{display:flex;justify-content:space-between;align-items:center;border-radius:0;gap:10px}
.badge,.pills span{padding:2px 6px;background:#eff3f6;font-size:12px;line-height:1.5;border-radius:5px;color:var(--soft)}
.badge{margin-left:4px}
.identity{min-width:155px;max-width:285px;white-space:normal;overflow-wrap:anywhere}
.identity strong{display:block}
.pills{gap:5px;font-size:12px;color:var(--muted);margin-top:7px}
.pills span{gap:4px}
.pills svg{width:13px;height:13px}
.address{display:flex;align-items:center;gap:4px;padding:2px 4px;line-height:1.5;border-radius:5px;color:var(--soft)}
.address:hover{background:#eff3f6;color:var(--primary)}
.pills .oauth{color:#087961;background:#e1f6ee}
.owner{color:#245d9a;background:#edf5fe;border-radius:5px;padding:2px 6px;line-height:1.5}
.owner:hover{text-decoration:underline}
.unbound{white-space:normal;color:var(--muted)}
.pills .plan{color:#6042a8;background:#f0edfd;text-transform:capitalize}
.usage{width:34%;min-width:288px}
.query-line{gap:12px;margin-top:6px}
.query-line small{margin-top:0}
.query-line .link{font-size:12px;min-height:22px}
.query-line svg{width:13px;height:13px}
.usage small{white-space:normal;overflow-wrap:anywhere}
.extras{font-size:12px;color:var(--soft);margin-top:4px}
.use-reset{padding:3px 8px;min-height:26px;font-size:12px;border:1px solid #b9e3da;background:#eef9f5;border-radius:6px}
.use-reset:hover:enabled{background:#dff4ed;text-decoration:none}
.model-count{color:var(--primary)}
.model-count:hover{text-decoration:underline}
.switch small{margin:0}
@container(max-width:870px) {
  .filters{padding:14px 16px;gap:10px}
  .tools{gap:10px}
  th,td{padding-inline:9px}
  th:first-child,td:first-child{padding-left:16px}
  th:last-child,td:last-child{padding-right:16px}
}
@container(max-width:775px) {
  .filters .search{flex:1 1 180px}
  table,tbody{display:block}
  thead{display:none}
  tr{display:grid;grid-template-columns:repeat(3,auto) 1fr;gap:12px;align-items:center;padding:16px;border-top:1px solid var(--border)}
  tr td,tr td:first-child,tr td:last-child{padding:0;border:0;min-width:0}
  .identity,.usage,.unbound{grid-column:1/-1;max-width:none;width:auto}
  td[data-field]:before{content:attr(data-field) ' ';color:var(--muted)}
  .usage:before{content:'用量窗口 · 剩余比例 / 距重置';font-size:12px;color:var(--muted);display:block;margin-bottom:8px}
  .switch{display:flex;align-items:center;gap:6px}
}
@container(max-width:520px) {
  .filters .search{flex:1 1 100%}
  .filters select{flex:auto;max-width:none}
  .tools{width:100%;justify-content:space-between}
  tr{grid-template-columns:1fr 1fr auto}
  tr td:last-child{grid-column:1/-1;display:flex;flex-wrap:wrap;align-items:center;justify-content:space-between;gap:4px 10px}
}
</style>
