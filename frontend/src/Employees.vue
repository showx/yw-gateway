<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ElDialog, ElMessage, ElPagination, ElSwitch } from 'element-plus'
import { ChevronRight, Copy, KeyRound, Plus, Search, UserRoundPlus, Users } from 'lucide-vue-next'
import { api, ask, copy, endpoint, reload, session, settings, usd, when, type Channel, type Employee, type EmployeeInfo, type Route, type GatewayKey } from './api'

const people = ref<Employee[]>([])
const models = ref<Route[]>([])
const channels = ref<Channel[]>([])
const pending = ref(true)
const failed = ref(false)
const busy = ref(false)
const search = ref('')
const department = ref('')
const status = ref('')
const page = ref(1)
const size = 15
const selectedId = ref(0)
const person = computed(() => people.value.find(p => p.id === selectedId.value))
const departments = computed(() => [...new Set(people.value.map(e=>e.department).filter(Boolean))])
function warning(e:Employee) {
  const limits = [
    {name:'今日',spent:e.daily_spent,limit:e.daily_quota},
    {name:'本周',spent:e.weekly_spent,limit:e.weekly_quota},
    {name:'本月',spent:e.spent,limit:e.quota},
    {name:'累计',spent:e.total_spent,limit:e.total_quota},
  ]
  return limits.filter(x=>x.limit>0 && x.spent/x.limit>=0.8)
    .map(x=>x.name+(x.spent>=x.limit?'已达上限':'已用 '+Math.floor(100*x.spent/x.limit)+'%')).join(' · ')
}
const alerts=computed(()=>new Map(people.value.filter(e=>e.enabled).map(e=>[e.id,warning(e)] as const).filter(([,v])=>v)))
const filtered = computed(() => {
  const keyword = search.value.trim().toLowerCase()
  return people.value.filter(e => (!keyword || [e.name,e.department,...e.keys.flatMap(k => [k.name,k.prefix])].join(' ').toLowerCase().includes(keyword)) &&
    (!department.value || e.department===department.value) &&
    (!status.value || (e.enabled ? 'on':'off')===status.value || status.value==='warning' && alerts.value.has(e.id)))
})
const items = computed(() => filtered.value.slice((page.value-1)*size,page.value*size))
watch([department, status, search], () => page.value = 1)
function reset() { department.value = ''; status.value = ''; search.value = '' }
let generation = 0
async function load() {
  const token = ++generation
  try {
    const [employees, routes, upstreams] = await Promise.all([api<Employee[]>('/employees'), api<Route[]>('/models'), api<Channel[]>('/channels')])
    if (token !== generation) return
    people.value = (employees ?? []).map(e => ({...e, keys:e.keys ?? [],models:e.models ?? []}))
    models.value = routes ?? []
    channels.value = upstreams ?? []
    failed.value = false
  } catch { if (token === generation) failed.value = true }
  finally { if (token === generation) pending.value = false }
}
watch(reload, load, {immediate:true})

const empty = (): EmployeeInfo => ({name:'',department:'',enabled:true,models:[],quota:0,daily_quota:0,weekly_quota:0,total_quota:0})
const form = ref(empty())
const editing = ref(false)
const keyPanel = ref(false)
const keyName = ref('')
const issued = ref('')
const issuedModels = ref<string[]>([])
const recipient = ref('')
const allModels = computed(() => [...new Set([...models.value.map(m=>m.name),...form.value.models])])
const scopes = computed(() => {
  const enabled = new Map(channels.value.filter(c => c.enabled).map(c => [c.id, c]))
  const local = new Set<string>(), team = new Set<string>()
  for (const model of models.value) {
    const ch = enabled.get(model.channel_id)
    if (!ch || !model.enabled) continue
    if (ch.auth_type === 'chatgpt') local.add(model.name)
    else team.add(model.name)
  }
  // A local and a team route can use the same alias.
  return { team, localOnly:new Set([...local].filter(name => !team.has(name))) }
})
const issuedScope = computed(() => {
  const allows = (name:string) => !issuedModels.value.length || issuedModels.value.includes(name)
  const local = [...scopes.value.localOnly].some(allows)
  const team = [...scopes.value.team].some(allows)
  const localURL = settings.value?.api_base || session.value?.api_base || ''
  const lan = !!settings.value?.lan_enabled && !!settings.value.lan_base && (!local || team)
  return {localOnly:local && !team, localURL, lan, mixed:local && team && lan, url:lan ? endpoint() : localURL}
})
const periods = [
  { title: '当月', limit:'quota', cost:'spent' },
  { title: '当天', limit:'daily_quota', cost:'daily_spent' },
  { title: '本周', limit:'weekly_quota', cost:'weekly_spent' },
  { title: '累计', limit:'total_quota', cost:'total_spent' },
] as const
function openEdit(p?: Employee) {
  selectedId.value = p?.id || 0
  form.value = p ? { name:p.name, department:p.department, enabled:p.enabled, models:[...p.models],
    quota:p.quota, daily_quota:p.daily_quota, weekly_quota:p.weekly_quota, total_quota:p.total_quota } : empty()
  editing.value = true
}
function showKeys(p: Employee) {
  selectedId.value = p.id
  keyName.value = ''
  keyPanel.value = true
}
async function run(task: () => Promise<void>) {
  if (busy.value) return
  busy.value = true
  try { await task(); await load() }
  catch { /* api reports errors */ } finally { busy.value = false }
}
async function save() {
  const f = form.value
  if (!f.name.trim()) return ElMessage.warning('请填写员工姓名')
  if (person.value?.models.length && !f.models.length &&
    !await ask('开放全部模型？','清空选择后，这名员工将能使用所有当前和未来可用的模型。','确认开放')) return
  if (person.value?.enabled && !f.enabled && !await ask('停用员工？','该员工的所有密钥都将无法调用网关，历史记录会保留。','确认停用')) return
  await run(async () => {
    const update = !!selectedId.value
    const result = await api<{key:string}>(update ? '/employees/'+selectedId.value : '/employees',update?'PUT':'POST',
      {...f,name:f.name.trim(),department:f.department.trim()})
    editing.value = false
    if (update) ElMessage.success('员工信息已更新')
    else { reset(); recipient.value = f.name; issuedModels.value = [...f.models]; issued.value = result.key }
  })
}
async function addKey() {
  if (!keyName.value.trim()) return ElMessage.warning('请填写密钥名称')
  await run(async () => {
    const name = person.value!.name
    const allowed = [...person.value!.models]
    const result = await api<{key:string}>('/employees/'+selectedId.value+'/keys','POST',{ name:keyName.value.trim() })
    keyName.value = ''
    recipient.value = name
    issuedModels.value = allowed
    issued.value = result.key
  })
}
async function keyAction(key: GatewayKey, remove = false) {
  if (remove && !await ask('吊销密钥？','「'+key.name+'」将永久失效，无法重新启用。历史用量仍会保留。','永久吊销')) return
  if (!remove && key.enabled && !await ask('停用密钥？','使用「'+key.name+'」的客户端将不能再发起请求。可随时重新启用。','确认停用')) return
  await run(async () => {
    await api('/keys/'+key.id, remove?'DELETE':'PUT',remove ? undefined : {enabled:!key.enabled})
    ElMessage.success(remove?'密钥已吊销':key.enabled?'密钥已停用':'密钥已启用')
  })
}
function usage(p: Employee) { return p.quota ? Math.min(100,p.spent/p.quota * 100) : 0 }
</script>
<template>
  <div class="page-head">
    <div><h1>员工管理</h1><p>按员工分配密钥，同一员工的所有密钥共用额度。</p></div>
    <button class="btn primary" @click="openEdit()"><UserRoundPlus/>新增员工</button>
  </div>
  <div class="panel">
    <div class="filters">
      <div class="with-icon search"><Search/><input placeholder="搜索员工、部门或密钥" aria-label="搜索员工、部门或密钥" type="search" v-model="search"/></div>
      <select aria-label="部门筛选" v-model="department"><option value="">全部部门</option><option v-for="d in departments" :key="d">{{ d }}</option></select>
      <select aria-label="状态筛选" v-model="status"><option value="">全部状态</option><option value="on">已启用</option><option value="off">已停用</option><option value="warning">额度预警（{{alerts.size}}）</option></select>
      <button v-if="alerts.size && status!=='warning'" class="link danger" @click="status='warning'" title="任一周期的结算金额达到额度的 80%">{{alerts.size}} 人额度预警</button>
      <button class="link" v-if="search || status || department" @click="reset">清空筛选</button>
      <p class="count">共 {{ filtered.length }} 人</p>
    </div>
    <div class="table-wrap">
      <table>
        <thead><tr><th>员工 / 部门</th><th>状态</th><th>密钥</th><th>当月消费 / 额度</th><th>可用模型</th><th class="right">操作</th></tr></thead>
        <tbody>
          <tr v-for="p in items" :key="p.id">
            <td><div class="person"><span class="avatar">{{ [...p.name][0] }}</span><div><strong>{{ p.name }}</strong><small>{{ p.department || '未分配部门' }}</small></div></div></td>
            <td><span class="tag" :class="{good:p.enabled}">{{ p.enabled ? '已启用' : '已停用' }}</span></td>
            <td><button class="link" @click="showKeys(p)"><KeyRound/>{{ p.keys.length }} 把</button></td>
            <td>
              <div class="usage"><strong>{{ usd(p.spent) }}</strong> / {{ p.quota ? usd(p.quota) : '不限' }}</div>
              <div class="meter" v-if="p.quota"><span :class="{high:usage(p)>=80,full:usage(p)>=100}" :style="{width:usage(p)+'%'}"></span></div>
              <small v-if="alerts.has(p.id)" class="danger">{{alerts.get(p.id)}}</small>
            </td>
            <td :title="p.models.join('、')">{{ p.models.length ? p.models.length+' 个模型' : '全部模型' }}</td>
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
    <div class="pagination" v-if="filtered.length > size"><ElPagination layout="prev, pager, next" v-model:current-page="page" :page-size="size" :total="filtered.length"/></div>
  </div>
  <ElDialog v-model="editing" :title="selectedId?'编辑员工':'新增员工'" width="580px" destroy-on-close :close-on-click-modal="false">
    <form class="stack" @submit.prevent="save">
      <div class="pair">
        <label class="field"><span>员工姓名 *</span><input autofocus required placeholder="输入姓名" v-model="form.name" maxlength="60"/></label>
        <label class="field"><span>部门</span><input placeholder="选择或输入部门" list="depts" v-model="form.department" maxlength="60"/>
          <datalist id="depts"><option v-for="d in departments" :key="d">{{ d }}</option></datalist>
        </label>
      </div>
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
      <div>
        <div class="block-title">模型权限</div>
        <p class="hint">不勾选时允许使用所有可用模型，包括后续新增模型。</p>
        <p v-if="scopes.localOnly.size" class="hint">标为「仅本机」的 ChatGPT 模型仅供授权者本人在网关电脑使用，局域网员工无法调用。</p>
        <div v-if="allModels.length" class="model-options">
          <label v-for="name in allModels" :key="name"><input type="checkbox" v-model="form.models" :value="name" />{{ name }}<span v-if="scopes.localOnly.has(name)" class="tag">仅本机</span></label>
        </div>
      </div>
      <div class="switch-row"><div><strong>启用员工</strong><small>关闭后，所有关联密钥暂停使用。</small></div><ElSwitch aria-label="启用员工" v-model="form.enabled"/></div>
      <div class="footer"><button type="button" class="btn" @click="editing=false" :disabled="busy">取消</button>
        <button class="btn primary" :disabled="busy">{{ selectedId?'保存更改':'创建并生成密钥' }}</button></div>
    </form>
  </ElDialog>
  <ElDialog v-model="keyPanel" :title="(person?.name||'员工')+' · 管理密钥'" width="640px" destroy-on-close>
    <div class="stack" v-if="person">
      <div class="notice" v-if="!person.enabled">员工已停用，名下密钥均不可调用。</div>
      <form class="inline" @submit.prevent="addKey">
        <input v-model="keyName" placeholder="用途或设备名，例如办公电脑" aria-label="新密钥名称" required maxlength="60"/>
        <button class="btn primary" :disabled="busy"><Plus/>新建密钥</button>
      </form>
      <div class="key-list">
        <div v-if="!person.keys.length" class="empty">暂时没有密钥</div>
        <div v-for="k in person.keys" :key="k.id" class="key-row">
          <div class="key-desc">
            <strong>{{ k.name }}</strong> <span class="tag" :class="{good:k.enabled}">{{ k.enabled?'已启用':'已停用' }}</span>
            <small><code>{{ k.prefix }}…</code> · 创建于 {{ when(k.created_at) }}</small>
            <small>上次使用 {{ when(k.last_used_at) }}</small>
          </div>
          <div class="actions"><a class="link" :href="'#dashboard?employee_id='+person.id+'&key_id='+k.id">统计</a><button class="link" :disabled="busy" @click="keyAction(k)">{{ k.enabled?'停用':'启用' }}</button>
            <button class="link danger" :disabled="busy" @click="keyAction(k,true)">吊销</button></div>
        </div>
      </div>
    </div>
  </ElDialog>
  <ElDialog :model-value="!!issued" title="已生成员工密钥" width="540px" :show-close="false" :close-on-press-escape="false" :close-on-click-modal="false" destroy-on-close>
    <div class="stack">
      <div class="notice">
        <template v-if="issuedScope.localOnly">当前可用模型仅限授权者本人在本机使用。请妥善保管 {{ recipient }} 的密钥。</template>
        <template v-else>请通过安全渠道将密钥交给 {{ recipient }}。</template>
        密钥只显示这一次，关闭后无法再次查看。
      </div>
      <div class="field" v-if="issuedScope.url"><span>Base URL · {{ issuedScope.lan ? '局域网' : '仅本机' }}</span>
        <div class="inline"><input aria-label="Base URL" readonly :value="issuedScope.url"/><button class="btn" @click="copy(issuedScope.url)"><Copy/>复制</button></div>
        <small v-if="issuedScope.mixed">局域网地址仅提供团队模型。ChatGPT 授权者本人可在本机使用 <code>{{issuedScope.localURL}}</code>。</small>
      </div>
      <div class="field"><span>API Key</span><code class="secret">{{ issued }}</code>
        <button class="btn" @click="copy(issued)"><Copy/>复制密钥</button>
      </div>
      <div class="footer"><button class="btn primary" @click="issued=''">已保存，关闭</button></div>
    </div>
  </ElDialog>
</template>
<style scoped>
.person{display:flex;align-items:center;gap:12px}.person>div{max-width:175px;white-space:normal;overflow-wrap:anywhere}
.usage{color:var(--muted);font-size:13px;font-variant-numeric:tabular-nums}
.usage strong{font-size:14px;color:var(--ink)}.meter{max-width:150px;margin-top:8px}
.meter .high{background:#e8a025}.meter .full{background:var(--red)}
.periods{margin-top:14px}.periods label>span{display:flex;align-items:baseline;gap:7px;flex-wrap:wrap}
.model-options{display:flex;flex-wrap:wrap;gap:8px 14px;padding-top:10px;max-height:140px;overflow:auto}
.model-options label{display:flex;align-items:center;gap:4px;overflow-wrap:anywhere}
.key-list{display:grid;max-height:52vh;overflow:auto}
.key-row{display:flex;gap:12px;align-items:center;justify-content:space-between;border-top:1px solid var(--border);padding:16px 0}
.key-desc{line-height:1.75;overflow-wrap:anywhere}
.key-desc .tag{margin-left:5px}
.secret{display:block;overflow-wrap:anywhere;user-select:all;line-height:1.7;background:#f3f7f8;border-radius:8px;padding:13px}
</style>
