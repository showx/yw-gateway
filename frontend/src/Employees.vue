<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { ElDialog, ElMessage, ElPagination, ElSwitch } from 'element-plus'
import { ChevronRight, KeyRound, Plus, Search, UserRoundPlus, Users, X } from 'lucide-vue-next'
import { api, ask, reload, reportParams, session, settings, usd, when, type Channel, type Employee, type EmployeeInfo, type Route, type GatewayKey } from './api'
import CodexConfig from './CodexConfig.vue'
import KeyExpiry from './KeyExpiry.vue'
import KeyReceipt from './KeyReceipt.vue'
import UsageAccess from './UsageAccess.vue'
import { periods, quotaWarnings } from './employeeQuota'
import { assignableChannel, employeeConnection, employeePayload, employeeUnbound, type EmployeeAccess } from './employeeChannels'

const people = ref<Employee[]>([])
const models = ref<Route[]>([])
const channels = ref<Channel[]>([])
function connectionFor(access:EmployeeAccess) {
  return employeeConnection(access, channels.value, models.value,
    settings.value?.api_base || session.value?.api_base || '',
    settings.value?.lan_enabled ? settings.value.lan_base : '')
}
const channelMap = computed(()=>new Map(channels.value.map(c=>[c.id,c])))
function channelNames(p:Employee) {
  return p.channel_ids?.map(id=>channelMap.value.get(id)?.name || '渠道 #'+id) ?? []
}
const pending = ref(true)
const failed = ref(false)
const busy = ref(false)
const search = ref('')
const department = ref('')
const team = ref<number|null>(null)
const teams = computed(() => new Map(people.value.filter(p=>p.team_id).map(p=>[p.team_id,p.team_name])))
const status = ref('')
const employeeFilter = ref(0)
function readFilters() {
  if (location.hash.split('?')[0]!=='#employees') return
  const params = reportParams(location.hash)
  status.value = ['on','off','warning','expiring','expired','disabled'].includes(params.status) ? params.status : ''
  employeeFilter.value = /^[1-9]\d*$/.test(params.employee_id) ? Number(params.employee_id) : 0
}
readFilters()
window.addEventListener('hashchange',readFilters)
const filteredEmployee = computed(()=>people.value.find(p=>p.id===employeeFilter.value))
const page = ref(1)
const size = 15
const selectedId = ref(0)
const person = computed(() => people.value.find(p => p.id === selectedId.value))
const departments = computed(() => [...new Set(people.value.map(e=>e.department).filter(Boolean))])
const now = ref(Date.now())
const clock = window.setInterval(()=>{ now.value = Date.now() }, 15000)
const keyState = {
  active:{label:'已启用',tone:'good'},
  disabled:{label:'已停用',tone:''},
  expiring:{label:'即将到期',tone:'soon'},
  expired:{label:'已到期',tone:'bad'},
  handover:{label:'交接中',tone:'soon'},
  replaced:{label:'已换发',tone:''},
}
function state(k:GatewayKey) {
  const left = k.expires_at ? Date.parse(k.expires_at)-now.value : Infinity
  if (k.replaced_by) return k.enabled && left>0 ? 'handover' : 'replaced'
  if (!k.enabled) return 'disabled'
  if (left<=0) return 'expired'
  return left<=7*86400000 ? 'expiring' : 'active'
}
const keySummary = computed(()=>new Map(people.value.map(p=>{
  const counts = {active:0,disabled:0,expiring:0,expired:0,handover:0,replaced:0}
  p.keys.forEach(k=>counts[state(k)]++)
  return [p.id,counts] as const
})))
function matches(p:Employee,filter:string) {
  if (filter==='on' || filter==='off') return p.enabled === (filter==='on')
  if (filter==='warning') return alerts.value.has(p.id)
  const counts = keySummary.value.get(p.id)!
  if (filter==='disabled') return counts.disabled>0
  if (filter==='expiring' || filter==='expired') return p.enabled && counts[filter]>0
  return true
}
const attention = computed(()=>[
  {id:'warning',label:'额度预警',count:alerts.value.size},
  {id:'expiring',label:'7 天内到期',count:people.value.filter(p=>matches(p,'expiring')).length},
  {id:'expired',label:'密钥已到期',count:people.value.filter(p=>matches(p,'expired')).length},
])
const alerts=computed(()=>new Map(people.value.filter(e=>e.enabled).map(e=>[e.id,quotaWarnings(e).join(' · ')] as const).filter(([,v])=>v)))
const filtered = computed(() => {
  const keyword = search.value.trim().toLowerCase()
  return people.value.filter(e => (!keyword || [e.name,e.team_name,e.department,...channelNames(e),...e.keys.flatMap(k => [k.name,k.prefix])].join(' ').toLowerCase().includes(keyword)) &&
    (team.value===null || e.team_id===team.value) &&
    (!department.value || e.department===department.value) &&
    (!employeeFilter.value || e.id===employeeFilter.value) && matches(e,status.value))
})
const items = computed(() => filtered.value.slice((page.value-1)*size,page.value*size).map(p=>({p,keys:keySummary.value.get(p.id)!,names:channelNames(p)})))
watch([department, team, status, search, employeeFilter], () => page.value = 1)
watch(filtered, list=>page.value=Math.min(page.value,Math.max(1,Math.ceil(list.length/size))))
watch([status,employeeFilter],()=>{
  if (location.hash.split('?')[0]!=='#employees') return
  const filters = new URLSearchParams()
  if (status.value) filters.set('status',status.value)
  if (employeeFilter.value) filters.set('employee_id',String(employeeFilter.value))
  history.replaceState(history.state,'','#employees'+(filters.size?'?'+filters:''))
})
function reset() { team.value=null; department.value = ''; status.value = ''; search.value = ''; employeeFilter.value = 0 }
let generation = 0
async function load() {
  const token = ++generation
  try {
    const [employees, routes, upstreams] = await Promise.all([api<Employee[]>('/employees'), api<Route[]>('/models'), api<Channel[]>('/channels')])
    if (token !== generation) return
    now.value = Date.now()
    people.value = (employees ?? []).map(e => ({...e, keys:e.keys ?? [],models:e.models ?? [],channel_ids:e.channel_ids ?? null}))
    models.value = routes ?? []
    channels.value = upstreams ?? []
    failed.value = false
  } catch { if (token === generation) failed.value = true }
  finally { if (token === generation) pending.value = false }
}
watch(reload, load, {immediate:true})

const empty = (): EmployeeInfo => ({name:'',department:'',enabled:true,models:[],channel_ids:[],quota:0,daily_quota:0,weekly_quota:0,total_quota:0})
const form = ref(empty())
const editing = ref(false)
const keyPanel = ref(false)
const keyName = ref('')
const expiry = ref<string|null|undefined>(null)
const operation = ref<'rotate'|'expiry'|'new'>('new')
const targetId = ref(0)
const target = computed(()=>person.value?.keys.find(k=>k.id===targetId.value))
const grace = ref(24)
const graceOptions = [{hours:0,label:'立即停用'},{hours:24,label:'保留 24 小时'},{hours:72,label:'保留 72 小时'}]
const issued = ref<{secret:string,recipient:string,enabled:boolean,access:EmployeeAccess,expiresAt:string|null,handover:string}>()
let disposed = false
onBeforeUnmount(()=>{
  disposed = true
  window.removeEventListener('hashchange',readFilters)
  window.clearInterval(clock)
  generation++
  issued.value=undefined
})
const visibleKeys = computed(()=>{
  const keys = person.value?.keys || []
  const priority = (k:GatewayKey) => state(k)===status.value ? 0 : state(k)==='replaced' ? 2 : 1
  return [...keys].sort((a,b)=>priority(a)-priority(b))
})
const legacy = ref(false)
const channelSearch = ref('')
const assigned = computed({
  get:()=>form.value.channel_ids ?? [],
  set:(ids:number[])=>{ form.value.channel_ids = legacy.value && !ids.length ? null : ids },
})
const assignable = computed(()=>channels.value.filter(c=>assignableChannel(c,selectedId.value)))
const assignableIDs = computed(()=>new Set(assignable.value.map(c=>c.id)))
const missingChannels = computed(()=>assigned.value.filter(id=>!assignableIDs.value.has(id)))
function removeMissingChannels() {
  assigned.value = assigned.value.filter(id=>assignableIDs.value.has(id))
}
const channelOptions = computed(()=>{
  const counts = new Map<number,number>()
  for (const m of models.value) if (m.enabled) counts.set(m.channel_id,(counts.get(m.channel_id) ?? 0)+1)
  return assignable.value.map(c=>({
    id:c.id,name:c.name,enabled:c.enabled,count:counts.get(c.id) ?? 0,
    type:c.owner_employee_id ? 'ChatGPT · 本人专属' : c.auth_type==='chatgpt' ? 'ChatGPT' : c.protocol==='anthropic' ? 'Anthropic · API Key' : 'OpenAI 兼容 · API Key',
    unbound:employeeUnbound(c),
    email:c.auth_type==='chatgpt' && c.email!==c.name ? c.email : undefined,
  }))
})
const shownChannels = computed(()=>{
  const term = channelSearch.value.trim().toLowerCase()
  return channelOptions.value.filter(c=>!term || [c.name,c.type,c.email].join(' ').toLowerCase().includes(term))
})
const activeSelection = computed(()=>channelOptions.value.some(c=>assigned.value.includes(c.id) && c.enabled && c.count))
// Background reloads may update person while the editor still holds old grants.
let initialChannelIDs:number[]|null=null
function openEdit(p?: Employee) {
  selectedId.value = p?.id || 0
  initialChannelIDs = p?.channel_ids ? [...p.channel_ids] : null
  expiry.value = null
  legacy.value = p?.channel_ids===null
  channelSearch.value = ''
  form.value = p ? { name:p.name, department:p.department, enabled:p.enabled, models:[...p.models],
    channel_ids:p.channel_ids===null ? null : [...p.channel_ids],
    quota:p.quota, daily_quota:p.daily_quota, weekly_quota:p.weekly_quota, total_quota:p.total_quota } : empty()
  editing.value = true
}
function showKeys(p: Employee) {
  selectedId.value = p.id
  startKey()
  keyPanel.value = true
}
const editorVersion = ref(0)
function startKey(action:'new'|'rotate'|'expiry'='new', k?:GatewayKey) {
  operation.value = action
  targetId.value = k?.id ?? 0
  keyName.value = ''
  expiry.value = k?.expires_at ?? null
  grace.value = 24
  editorVersion.value++
}
function validExpiry(value:string|null|undefined):value is string|null {
  if (value===null || (value && Date.parse(value)>Date.now())) return true
  ElMessage.warning('请设置晚于当前时间的有效期（上海时间）')
  return false
}
function receipt(secret:string, p:EmployeeInfo & {id?:number}, expiresAt:string|null, handover='') {
  if (disposed) return
  const access = {id:p.id,models:[...p.models],channel_ids:p.channel_ids===null ? null : [...p.channel_ids]}
  issued.value = {secret,recipient:p.name.trim(),enabled:p.enabled,access,expiresAt,handover}
}
async function run(task: () => Promise<void>) {
  if (busy.value) return
  busy.value = true
  try { await task(); if (!disposed) await load() }
  catch { /* api reports errors */ } finally { busy.value = false }
}
async function save() {
  const f = {...form.value}
  const update = !!selectedId.value
  const expiresAt = update ? null : expiry.value
  if (!f.name.trim()) return ElMessage.warning('请填写员工姓名')
  if (!validExpiry(expiresAt)) return
  if (missingChannels.value.length) return ElMessage.warning('请先移除失效渠道，再保存员工信息')
  if (legacy.value && f.channel_ids!==null &&
    !await ask('改为按渠道授权？','原模型权限将被替换。该员工的所有密钥都能使用所选渠道当前和今后启用的模型，包括通过局域网调用已分配的 ChatGPT 渠道。','确认切换')) return
  if (person.value?.channel_ids?.length && f.channel_ids?.length===0 &&
    !await ask('取消全部渠道？','该员工名下的所有密钥都将无法调用模型，重新分配渠道后可继续使用。','确认取消分配')) return
  if (person.value?.enabled && !f.enabled && !await ask('停用员工？','该员工的密钥都将无法调用网关，历史记录和渠道授权会保留。如需解除专属绑定，请让员工先在授权页选择「管理已有专属绑定」。普通渠道请在「上游渠道」单独管理。','确认停用')) return
  await run(async () => {
    const result = await api<{key:string}>(update ? '/employees/'+selectedId.value : '/employees',update?'PUT':'POST',
      {...employeePayload(f),...(update ? {expected_channel_ids:initialChannelIDs} : {key_expires_at:expiresAt})})
    editing.value = false
    if (update) ElMessage.success('员工信息已更新')
    else { reset(); receipt(result.key,f,expiresAt) }
  })
}
function handoverText(k:GatewayKey,hours:number) {
  if (!hours) return '旧密钥立即停用。'
  if (k.expires_at && Date.parse(k.expires_at)<=Date.now()+hours*3600000)
    return '旧密钥仍将于 '+when(k.expires_at)+'（上海时间）到期。'
  return '旧密钥将在换发后 '+hours+' 小时停用。'
}
async function saveKey() {
  const p = person.value, k = target.value, action = operation.value
  const expires_at = expiry.value, grace_hours = grace.value, name = keyName.value.trim()
  if (!p || !validExpiry(expires_at)) return
  if (action==='new' && !name) return ElMessage.warning('请填写密钥名称')
  if (action!=='new' && (!k || k.replaced_by)) return ElMessage.warning('密钥已变更，请刷新后重试')
  if (k && action==='rotate') {
    if (!p.enabled) return ElMessage.warning('员工已停用，无法换发密钥')
    if (!k.enabled || (k.expires_at && Date.parse(k.expires_at)<=Date.now())) return ElMessage.warning('密钥已停用或到期，请新建密钥')
    if (!await ask('确认换发「'+k.name+'」？',handoverText(k,grace_hours)+'换发后无法恢复旧密钥或延长交接时间。','确认换发')) return
  }
  if (k && action==='expiry') {
    const effect = expires_at ? '将于 '+when(expires_at)+'（上海时间）到期。' : '将长期有效。'
    const warning = k.enabled && state(k)==='expired' ? '持有原密钥的人将重新获得访问权限。' : '请确认持有人仍获授权。'
    if (!await ask('修改密钥有效期？','「'+k.name+'」'+effect+warning,'确认修改')) return
  }
  await run(async () => {
    if (k && action==='expiry') {
      await api('/keys/'+k.id,'PUT',{expires_at})
      ElMessage.success('密钥有效期已更新')
    } else if (k && action==='rotate') {
      const result = await api<{key:string}>('/keys/'+k.id+'/rotate','POST',{grace_hours,expires_at})
      receipt(result.key,p,expires_at,handoverText(k,grace_hours))
    } else {
      const result = await api<{key:string}>('/employees/'+p.id+'/keys','POST',{name,expires_at})
      receipt(result.key,p,expires_at)
    }
    startKey()
  })
}
async function keyAction(key: GatewayKey, remove = false) {
  const label = '「'+key.name+' · '+key.prefix+'…」'
  if (remove && !await ask('吊销密钥？',label+'将永久失效，无法重新启用。历史用量仍会保留。','永久吊销')) return
  if (!remove && key.enabled && !await ask('停用密钥？','使用'+label+'的客户端将不能再发起请求。'+(key.replaced_by?'交接将提前结束，无法撤销。':'可随时重新启用。'),'确认停用')) return
  await run(async () => {
    await api('/keys/'+key.id, remove?'DELETE':'PUT',remove ? undefined : {enabled:!key.enabled})
    ElMessage.success(remove?'密钥已吊销':key.enabled?'密钥已停用':'密钥已启用')
  })
}
function usage(p: Employee) { return p.quota ? Math.min(100,p.spent/p.quota * 100) : 0 }
</script>
<template>
  <div class="page-head">
    <div><h1>员工管理</h1><p>为员工分配上游渠道。创建员工即生成密钥，同一员工的所有密钥共用权限和额度。</p></div>
    <div class="inline entry-actions">
      <UsageAccess authorization/>
      <button class="btn primary" @click="openEdit()"><UserRoundPlus/>新增员工</button>
    </div>
  </div>
  <div class="panel">
    <div class="filters">
      <div class="with-icon search"><Search/><input placeholder="搜索员工、部门、渠道或密钥" aria-label="搜索员工、部门、渠道或密钥" type="search" v-model="search"/></div>
      <select aria-label="部门筛选" v-model="department"><option value="">全部部门</option><option v-for="d in departments" :key="d">{{ d }}</option></select>
      <select aria-label="分组筛选" v-model="team"><option :value="null">全部分组</option><option :value="0">未分组</option><option v-for="[id,name] in teams" :key="id" :value="id">{{name}}</option></select>
      <select aria-label="状态筛选" v-model="status">
        <option value="">全部状态</option>
        <option value="on">员工已启用</option>
        <option value="off">员工已停用</option>
        <option value="disabled">密钥已停用</option>
        <option v-for="a in attention" :key="a.id" :value="a.id">{{ a.label }}（{{ a.count }} 人）</option>
      </select>
      <button v-if="employeeFilter" class="filter-chip" @click="employeeFilter=0" aria-label="移除指定员工筛选"><span>{{ filteredEmployee?.name || '员工 #'+employeeFilter }}</span><X :size="14"/></button>
      <button class="link" v-if="search || status || department || team!==null || employeeFilter" @click="reset">清空筛选</button>
      <p class="count">共 {{ filtered.length }} 人</p>
    </div>
    <div class="attention" v-if="!status && !employeeFilter && !department && team===null && !search && attention.some(a=>a.count)">
      <button v-for="a in attention.filter(a=>a.count)" :key="a.id" class="link" :class="a.id==='expiring'?'soon':'danger'" @click="status=a.id">
        {{ a.label }} · {{ a.count }} 人<ChevronRight/>
      </button>
    </div>
    <p v-if="failed && people.length" class="notice" role="alert">刷新失败，当前显示上次的数据。<button class="link" @click="load">重试</button></p>
    <div class="table-wrap">
      <table>
        <thead><tr><th>员工 / 部门</th><th>状态</th><th>密钥</th><th>当月消费 / 额度</th><th>上游渠道</th><th class="right">操作</th></tr></thead>
        <tbody>
          <tr v-for="{p,keys,names} in items" :key="p.id">
            <td><div class="person"><span class="avatar">{{ [...p.name][0] }}</span><div><strong>{{ p.name }}</strong><small>{{ p.department || '未分配部门' }} · {{ p.team_name || '未分组' }}</small></div></div></td>
            <td><span class="tag" :class="{good:p.enabled}">{{ p.enabled ? '已启用' : '已停用' }}</span></td>
            <td>
              <button class="link" @click="showKeys(p)"><KeyRound/>{{ p.keys.length }} 把<span class="card-only">密钥</span></button>
              <small class="key-counts">
                <span v-if="keys.expiring" class="soon">{{ keys.expiring }} 即将到期</span>
                <span v-if="keys.expired" class="danger">{{ keys.expired }} 已到期</span>
                <span v-if="keys.disabled">{{ keys.disabled }} 已停用</span>
                <span v-if="keys.handover">{{ keys.handover }} 交接中</span>
              </small>
            </td>
            <td>
              <div class="usage"><span class="card-only">本月 </span><strong>{{ usd(p.spent) }}</strong> / {{ p.quota ? usd(p.quota) : '不限' }}</div>
              <div class="meter" v-if="p.quota"><span :class="{high:usage(p)>=80,full:usage(p)>=100}" :style="{width:usage(p)+'%'}"></span></div>
              <small v-if="alerts.has(p.id)" class="danger">{{alerts.get(p.id)}}</small>
            </td>
            <td>
              <div v-if="p.channel_ids===null" :title="p.models.join('、')">
                沿用原模型权限<small>{{ p.models.length ? p.models.length+' 个模型' : '全部普通渠道模型' }}</small>
              </div>
              <div v-else-if="names.length" class="assigned" :title="names.join('、')">
                <span>{{ names[0] }}</span>
                <small v-if="names.length>1">共 {{names.length}} 个渠道</small>
                <small v-else-if="!channelMap.has(p.channel_ids[0])" class="danger">渠道已删除</small>
                <small v-else-if="employeeUnbound(channelMap.get(p.channel_ids[0]))" class="soon">本人已解绑</small>
                <small v-else-if="!channelMap.get(p.channel_ids[0])?.enabled" class="soon">渠道未启用</small>
              </div>
              <span v-else class="soon">未分配渠道</span>
            </td>
            <td><div class="actions"><a class="link" :href="'#dashboard?employee_id='+p.id">统计</a><button class="link" @click="openEdit(p)">编辑</button><button class="link" @click="showKeys(p)">管理密钥<ChevronRight/></button></div></td>
          </tr>
        </tbody>
      </table>
    </div>
    <div class="empty" v-if="!items.length">
      <Users/>
      <strong>{{ pending ? '正在读取员工…' : failed ? '读取员工失败' : people.length ? '没有符合条件的员工' : '还没有员工' }}</strong>
      <button class="btn" v-if="failed" @click="load">重试</button>
      <button class="btn" v-else-if="people.length" @click="reset">清空筛选</button>
      <p v-else-if="!pending">新增员工后将自动生成第一把密钥，员工无需登录后台。</p>
    </div>
    <div class="pagination" v-if="filtered.length > size"><ElPagination layout="prev, pager, next" v-model:current-page="page" :page-size="size" :pager-count="5" :total="filtered.length"/></div>
  </div>
  <ElDialog v-model="editing" :title="selectedId?'编辑员工':'新增员工'" width="620px" destroy-on-close :close-on-click-modal="false" :show-close="!busy" :close-on-press-escape="!busy">
    <form class="stack" @submit.prevent="save">
      <div class="pair">
        <label class="field"><span>员工姓名 *</span><input autofocus required placeholder="输入姓名" v-model="form.name" maxlength="60"/></label>
        <label class="field"><span>部门</span><input placeholder="选择或输入部门" list="depts" v-model="form.department" maxlength="60"/>
          <datalist id="depts"><option v-for="d in departments" :key="d">{{ d }}</option></datalist>
        </label>
      </div>
      <p v-if="selectedId" class="hint">改名会保留原有密钥和 ChatGPT 绑定。更换人员请新建员工。</p>
      <section aria-label="分配上游渠道">
        <div class="switch-row">
          <div class="block-title">上游渠道<span class="multi">可多选</span></div>
          <span class="picked" aria-live="polite">{{form.channel_ids===null ? '沿用原模型权限' : '已选 '+assigned.length+' 个'}}</span>
        </div>
        <div v-if="legacy" class="legacy">
          <div class="original">原权限 · {{form.models.length ? form.models.join('、') : '全部模型'}}（不含员工专属渠道，ChatGPT 仅本机）</div>
          {{assigned.length ? '保存后将替换原模型权限。取消全部勾选可保留原权限。' : '不勾选可保留原权限。勾选并保存后改为按渠道授权。'}}
        </div>
        <p class="hint">所选渠道当前和今后启用的模型都将开放。同名模型按渠道优先级调用。仅分配员工有权使用的账号。ChatGPT 渠道的 Codex 工具由员工电脑执行。</p>
        <div v-if="missingChannels.length" class="missing switch-row">
          <span>渠道 #{{ missingChannels.join('、#') }} 已删除或无法分配，请移除后保存。</span>
          <button type="button" class="link danger" :disabled="busy" @click="removeMissingChannels">移除失效渠道</button>
        </div>
        <div v-if="channelOptions.length>5 || channelSearch" class="with-icon channel-search">
          <Search/><input type="search" placeholder="搜索渠道名称、账号或类型" aria-label="搜索渠道名称、账号或类型" v-model="channelSearch" @keydown.enter.prevent/>
        </div>
        <div v-if="channelOptions.length" class="channel-options">
          <label v-for="c in shownChannels" :key="c.id" :class="{chosen:assigned.includes(c.id)}">
            <input type="checkbox" v-model="assigned" :value="c.id" :disabled="busy"/>
            <span class="channel-desc">
              <strong>{{ c.name }}</strong>
              <small>{{ c.type }}<template v-if="c.email"> · {{ c.email }}</template></small>
            </span>
            <span class="model-count" :class="{soon:!c.count}">{{c.count}} 个启用模型</span>
            <span class="tag" :class="{good:c.enabled}">{{ c.unbound ? '已解绑' : c.enabled ? '已启用' : '已停用' }}</span>
          </label>
          <p v-if="!shownChannels.length">没有符合条件的渠道</p>
        </div>
        <p v-else class="hint">暂无可分配的渠道。可发送自助授权链接，员工确认授权后再为其分配渠道。</p>
        <p v-if="form.channel_ids?.length===0" class="hint soon">未分配渠道，员工密钥无法调用模型。</p>
        <p v-else-if="!missingChannels.length && assigned.length && !activeSelection" class="hint soon">所选渠道暂无可用模型。请启用渠道，并为其添加和启用模型。</p>
      </section>
      <div>
        <div class="block-title">消费额度（USD）</div>
        <p class="hint">0 表示不限。任何一项用尽，该员工将暂停调用。</p>
        <div class="pair periods">
          <label class="field" v-for="p in periods" :key="p.limit"><span>{{ p.title }}额度
            <small v-if="person">已用 {{ usd(person[p.cost]) }}</small></span>
            <input v-model.number="form[p.limit]" type="number" step="any" min="0" required/>
          </label>
        </div>
      </div>
      <KeyExpiry v-if="!selectedId" v-model="expiry" label="首把密钥有效期"/>
      <div class="switch-row"><div><strong>启用员工</strong><small>关闭后，所有关联密钥暂停使用。</small></div><ElSwitch aria-label="启用员工" v-model="form.enabled"/></div>
      <div class="footer"><button type="button" class="btn" @click="editing=false" :disabled="busy">取消</button>
        <button class="btn primary" :disabled="busy">{{ selectedId?'保存更改':'创建并生成密钥' }}</button></div>
    </form>
  </ElDialog>
  <ElDialog v-model="keyPanel" :title="(person?.name||'员工')+' · 管理密钥'" width="700px" destroy-on-close
    :show-close="!busy" :close-on-press-escape="!busy" :close-on-click-modal="false">
    <div class="stack" v-if="person">
      <div class="notice" v-if="!person.enabled">员工已停用，名下密钥均不可调用。</div>
      <p class="hint">密钥可管理该员工的专属绑定，请仅发给本人。更换人员请新建员工。</p>
      <CodexConfig v-if="person.enabled && operation==='new'" :key="person.id" :client="connectionFor(person).codex"/>
      <form v-if="operation==='new'" class="stack" @submit.prevent="saveKey">
        <div class="issue-row">
          <label class="field"><span>密钥名称</span><input v-model="keyName" placeholder="用途或设备名，例如办公电脑" required maxlength="60"/></label>
          <KeyExpiry :key="editorVersion" v-model="expiry" label="有效期"/>
          <button class="btn primary" :disabled="busy"><Plus/>新建密钥</button>
        </div>
        <div class="key-list">
          <div v-if="!visibleKeys.length" class="empty">暂无密钥，可按设备或用途新建。</div>
          <div v-for="k in visibleKeys" :key="k.id" class="key-row">
            <div class="key-desc">
              <strong>{{ k.name }}</strong> <span class="tag" :class="keyState[state(k)].tone">{{ keyState[state(k)].label }}</span>
              <small><code>{{ k.prefix }}…</code> · 创建于 {{ when(k.created_at) }}</small>
              <small>{{ k.last_used_at ? '上次使用 '+when(k.last_used_at) : '从未使用' }}</small>
              <small v-if="state(k)!=='replaced'" :class="{danger:state(k)==='expired',soon:state(k)==='expiring'}">
                {{ k.expires_at ? when(k.expires_at)+' 到期（上海时间）' : '长期有效' }}
              </small>
            </div>
            <div class="actions">
              <a class="link" :href="'#dashboard?employee_id='+person.id+'&key_id='+k.id">统计</a>
              <button v-if="!k.replaced_by" type="button" class="link" :disabled="busy" @click="startKey('expiry',k)">有效期</button>
              <button v-if="person.enabled && !k.replaced_by && k.enabled && state(k)!=='expired'" type="button" class="link" :disabled="busy" @click="startKey('rotate',k)">换发</button>
              <button v-if="!k.replaced_by || state(k)==='handover'" type="button" class="link" :disabled="busy" @click="keyAction(k)">
                {{ k.replaced_by?'结束交接':k.enabled?'停用':'启用' }}
              </button>
              <button type="button" class="link danger" :disabled="busy" @click="keyAction(k,true)">吊销</button>
            </div>
          </div>
        </div>
      </form>
      <form v-else-if="target" class="stack" @submit.prevent="saveKey">
        <div class="key-context">
          <strong>{{ operation==='rotate' ? '换发密钥' : '修改有效期' }} · {{ target.name }}</strong>
          <small><code>{{ target.prefix }}…</code> · {{ target.expires_at ? when(target.expires_at)+' 到期（上海时间）' : '长期有效' }}</small>
        </div>
        <template v-if="operation==='rotate'">
          <div class="field">
            <span>旧密钥交接方式</span>
            <div class="grace">
              <button type="button" v-for="option in graceOptions" :key="option.hours" :aria-pressed="grace===option.hours" @click="grace=option.hours">{{ option.label }}</button>
            </div>
            <small>{{ handoverText(target,grace) }}新密钥沿用原名称。<template v-if="grace">交接期间两把密钥共用员工额度。</template></small>
          </div>
          <div class="notice">怀疑密钥泄露时，请选择「立即停用」。换发后旧密钥无法恢复或延长有效期。</div>
        </template>
        <div v-else class="notice">修改有效期会保留原密钥。若密钥曾泄露，请吊销并新建。</div>
        <KeyExpiry :key="editorVersion" v-model="expiry" :label="operation==='rotate'?'新密钥有效期':'密钥有效期'"/>
        <div class="footer">
          <button type="button" class="btn" :disabled="busy" @click="startKey()">返回</button>
          <button class="btn primary" :disabled="busy || (operation==='expiry' ? expiry===(target.expires_at??null) : !person.enabled || !target.enabled || state(target)==='expired')">
            {{ operation==='rotate'?'换发密钥':'保存有效期' }}
          </button>
        </div>
      </form>
      <button v-else class="btn" @click="startKey()">密钥已变更，返回列表</button>
    </div>
    <p v-else>员工信息已变更，请重新打开列表。</p>
  </ElDialog>
  <KeyReceipt v-if="issued" v-bind="issued" :connection="connectionFor(issued.access)" @done="issued=undefined"/>
</template>
<style scoped>
.entry-actions{flex-wrap:wrap;flex-shrink:0;max-width:100%}
.person{display:flex;align-items:center;gap:12px}.person>div{max-width:175px;white-space:normal;overflow-wrap:anywhere}
.attention{display:flex;flex-wrap:wrap;gap:6px 12px;padding:0 22px 14px;margin-top:-4px}
.attention .link{padding:0 8px;background:#fff3f2}
.filter-chip{display:flex;align-items:center;gap:6px;background:#e5f4ef;color:var(--primary);border-radius:8px;padding:8px 10px}
.filter-chip span{max-width:145px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.key-counts{display:flex;gap:2px 8px;flex-wrap:wrap;max-width:170px}
.key-counts:empty{display:none}
.soon{color:#99610c}
.tag.soon,.attention .soon{background:#fff6e3;color:#99610c}
.usage{color:var(--muted);font-size:13px;font-variant-numeric:tabular-nums}
.usage strong{font-size:14px;color:var(--ink)}.meter{max-width:150px;margin-top:8px}
.meter .high{background:#e8a025}.meter .full{background:var(--red)}
.periods{margin-top:14px}.periods label>span{display:flex;align-items:baseline;gap:7px;flex-wrap:wrap}
.assigned{max-width:155px}.assigned span{display:block;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.multi,.model-count{font-size:12px;color:var(--muted)}.multi{margin-left:8px;font-weight:400}
.picked{font-size:13px;color:var(--primary)}.model-count.soon{color:#99610c}
.legacy{margin-top:9px;background:#f5f7f9;font-size:13px;line-height:1.65;border-radius:8px;padding:8px 12px}
.original{max-height:64px;overflow:auto;overflow-wrap:anywhere;color:var(--ink)}
.missing{margin-top:8px;overflow-wrap:anywhere;background:#fff3f2;padding:6px 12px;border-radius:8px;color:var(--red);font-size:13px}
.channel-search{margin-top:10px}
.channel-options{margin-top:10px;border:1px solid var(--border);border-radius:9px;max-height:205px;overflow:auto}
.channel-options label{display:grid;grid-template-columns:auto minmax(0,1fr) auto auto;align-items:center;gap:4px 12px;padding:10px 12px;cursor:pointer}
.channel-options label+label{border-top:1px solid var(--border)}
.channel-options label:hover{background:#f7faf9}.channel-options label.chosen{background:#ecf8f4}
.channel-options input{margin:0;cursor:pointer}.channel-desc{overflow-wrap:anywhere;color:var(--ink)}
.channel-options p{padding:15px;text-align:center}
.issue-row{display:grid;grid-template-columns:1.45fr 1fr auto;gap:10px}
.issue-row button{align-self:start;margin-top:28px}
.key-list{display:grid;max-height:52vh;overflow:auto;grid-template-columns:minmax(0,1fr)}
.key-row{display:flex;gap:12px;align-items:center;justify-content:space-between;border-top:1px solid var(--border);padding:16px 0}
.key-row .actions{flex-wrap:wrap;gap:4px 12px}
.key-desc{line-height:1.75;overflow-wrap:anywhere}
.key-desc .tag{margin-left:5px}
.key-context{overflow-wrap:anywhere;border-left:3px solid var(--primary);padding:4px 12px}
.grace{display:grid;grid-template-columns:repeat(3,1fr);gap:4px;background:#f3f6f8;padding:4px;border-radius:9px}
.grace button{font-size:13px;border-radius:6px;padding:9px 4px}
.grace [aria-pressed=true]{color:var(--primary);background:#fff;box-shadow:0 1px 4px #172b361c;font-weight:600}
.card-only{display:none}
@media(max-width:760px){
  table,tbody{display:block}
  thead{position:absolute;clip-path:inset(50%);width:1px;height:1px;overflow:hidden}
  tbody tr{display:grid;grid-template-columns:minmax(0,1fr) auto;align-items:center;gap:10px;padding:16px;border-top:1px solid var(--border)}
  tbody tr td{border:0;padding:0;white-space:normal;overflow-wrap:anywhere}
  tbody tr td:first-child,tbody tr td:last-child{padding:0}
  td:nth-child(2),td:nth-child(5){justify-self:end}
  td:nth-child(5){grid-area:2/2}
  td:nth-child(4),td:last-child{grid-column:1/-1}
  .meter,.key-counts,.person>div{max-width:none}
  .card-only{display:inline}
  .actions{justify-content:space-between}
  .pagination{justify-content:center;padding:12px 4px;overflow:auto}
}
@media(max-width:640px){
  .key-row{display:grid;grid-template-columns:minmax(0,1fr);gap:6px;padding:13px 0 9px}
  .key-row .actions{justify-content:flex-start;gap:5px 16px}
  .issue-row{grid-template-columns:1fr 1fr}
  .issue-row button{grid-column:1/-1;margin:0}
  .attention{padding:0 15px 12px}
  .filters select{flex:1;min-width:115px}
  .key-list{max-height:none}
}
@media(max-width:460px){
  .channel-options label{grid-template-columns:auto minmax(0,1fr) auto;gap:2px 8px;padding:9px}
  .channel-options input{grid-row:1/3}.channel-options .tag{grid-area:1/3/3/4}
  .model-count{grid-column:2}
  .assigned{max-width:130px}
  .issue-row{grid-template-columns:minmax(0,1fr)}
  .grace button{font-size:12px}
}
</style>
