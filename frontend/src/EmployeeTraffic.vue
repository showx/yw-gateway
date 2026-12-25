<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { ElDialog, ElMessage, ElPagination } from 'element-plus'
import { ChevronRight, Info, Search, Users } from 'lucide-vue-next'
import { api, ask, int, reload, usd, type Employee, type UsageSummary } from './api'
import { periods, quotaWarnings, type Period, type Quotas } from './employeeQuota'
import UsageAccess from './UsageAccess.vue'
import EmployeeBatch from './EmployeeBatch.vue'
import { batchLimit } from './employeeBatch'

type Row = Omit<Employee,'models'|'channel_ids'|'keys'> & { usage:UsageSummary }
type Traffic = { period:Period['id']; from:string; to:string; items:Row[] }
const params = new URLSearchParams(location.hash.split('?')[1])
const period = ref<Period>(periods.find(p=>p.id===params.get('period')) ?? periods[2])
const report = ref<Traffic>()
const loading = ref(false)
const failed = ref(false)
const search = ref('')
const team = ref<number|null>(null)
const status = ref(params.get('status')==='warning'?'warning':'')
const sort = ref<'tokens'|'requests'|'cost'|'failed'>('tokens')
const page = ref(1)
const size = 15
const selected = ref(new Set<number>())
let generation = 0
let disposed = false
async function load() {
  const seq = ++generation
  loading.value = true
  failed.value = false
  try {
    const data = await api<Traffic>('/employee-traffic?period='+period.value.id)
    if (seq===generation) report.value = data
  } catch {
    if (seq===generation) { report.value = undefined; failed.value = true }
  } finally {
    if (seq===generation) loading.value = false
  }
}
watch([reload,period],load,{immediate:true})
watch([period,status],()=>{
  const q = new URLSearchParams({period:period.value.id})
  if (status.value==='warning') q.set('status','warning')
  history.replaceState(history.state,'','#traffic?'+q)
})
onBeforeUnmount(()=>{ generation++; disposed = true })
const people = computed(()=>report.value?.period===period.value.id ? report.value.items : [])
const teams = computed(()=>new Map(people.value.filter(p=>p.team_id).map(p=>[p.team_id,p.team_name])))
const filtered = computed(()=>{
  const term = search.value.trim().toLowerCase()
  const byID = /^#\d+$/.test(term)
  const {limit,cost} = period.value
  return people.value.filter(p=>(team.value===null || p.team_id===team.value) &&
    (byID ? '#'+p.id===term : !term || (p.name+' '+(p.team_name || '未分组')+' #'+p.id).toLowerCase().includes(term)))
    .map(p=>({ p, u:p.usage, warnings:p.enabled ? quotaWarnings(p) : [],
      cap:p[limit], percent:p[limit] ? Math.min(100,p[cost]/p[limit]*100) : 0 }))
    .filter(({p,u,warnings})=>{
      switch (status.value) {
        case 'warning':return warnings.length>0
        case 'active':return u.requests>0
        case 'unused':return !u.requests
        case 'off':return !p.enabled
        default:return true
      }
    }).sort((a,b)=>b.u[sort.value]-a.u[sort.value] || a.p.id-b.p.id)
})
const items = computed(()=>filtered.value.slice((page.value-1)*size,page.value*size))
const batchPeople = computed(()=>filtered.value.map(({p})=>p))
watch([period,search,team,status,report],()=>selected.value.clear())
watch([period,search,team,status,sort],()=>page.value=1)
watch(filtered,rows=>page.value=Math.min(page.value,Math.max(1,Math.ceil(rows.length/size))))
const summary = computed(()=>filtered.value.reduce((s,{u,warnings})=>{
  s.active+=Number(u.requests>0)
  s.warnings+=Number(warnings.length>0)
  s.requests+=u.requests
  s.failed+=u.failed
  s.input+=u.input_tokens
  s.output+=u.output_tokens
  s.cost+=u.cost
  s.held+=u.held_cost
  return s
},{active:0,warnings:0,requests:0,failed:0,input:0,output:0,cost:0,held:0}))
function reset() { team.value=null; search.value=''; status.value='' }
function logs(id:number) {
  const q = new URLSearchParams({employee_id:String(id)})
  if (report.value?.from) q.set('from',report.value.from)
  if (report.value?.to) q.set('to',report.value.to)
  return '#logs?'+q
}

const editing = ref(false)
const saving = ref(false)
const target = ref<Row>()
const quotas = ref<Quotas>({daily_quota:0,weekly_quota:0,quota:0,total_quota:0})
function edit(p:Row) {
  target.value=p
  const {daily_quota,weekly_quota,quota,total_quota}=p
  quotas.value={daily_quota,weekly_quota,quota,total_quota}
  editing.value=true
}
async function save() {
  const p=target.value
  if (!p || saving.value) return
  const values={...quotas.value}
  if (periods.some(({limit})=>!Number.isFinite(values[limit]) || values[limit]<0 || values[limit]>1e8)) {
    return ElMessage.warning('请输入 0 到 1 亿之间的额度')
  }
  const reached=periods.filter(({limit,cost})=>values[limit]!==p[limit] && values[limit]>0 && p[cost]>=values[limit])
  saving.value=true
  try {
    if (reached.length && !await ask('确认调整额度？',reached.map(v=>v.title).join('、')+'的已用金额已达到新额度。保存后，该员工的新请求将被拒绝。','确认调整')) return
    if (disposed) return
    await api('/employees/'+p.id+'/quotas','PUT',{...values,revision:p.revision})
    if (disposed) return
    editing.value=false
    ElMessage.success('员工额度已更新')
    await load()
  } catch { /* api reports errors */ } finally { saving.value=false }
}
</script>

<template>
  <div class="page-head">
    <div>
      <div class="title-row"><h1>员工流量管理</h1><UsageAccess/></div>
      <p>同一员工的所有密钥合并统计 · 上海时区 · 费用以美元计</p>
    </div>
    <div class="periods" role="group" aria-label="统计周期">
      <button v-for="v in periods" :key="v.id" :aria-pressed="v.id===period.id" @click="period=v">{{v.title}}</button>
    </div>
  </div>
  <div v-if="failed" class="panel empty" role="alert"><strong>读取员工流量失败</strong><button class="btn" @click="load">重试</button></div>
  <div v-else-if="!report || report.period!==period.id" class="panel empty">正在统计员工用量…</div>
  <div v-else-if="!people.length" class="panel empty">
    <Users/><strong>还没有员工</strong><p>创建员工后，即使暂时没有调用，也能在这里设置额度。</p>
    <a class="btn" href="#employees">前往员工管理</a>
  </div>
  <div v-else class="stack" :aria-busy="loading">
    <section class="panel overview" aria-label="筛选结果汇总">
      <div><p>有调用的员工</p><strong>{{int(summary.active)}} <span>/ {{int(filtered.length)}} 人</span></strong>
        <small :class="{danger:summary.warnings}">额度预警 {{summary.warnings}} 人</small></div>
      <div><p>请求数</p><strong>{{int(summary.requests)}}</strong><small>失败 {{int(summary.failed)}} 次</small></div>
      <div><p>总 Token</p><strong>{{int(summary.input+summary.output)}}</strong><small>输入 {{int(summary.input)}} · 输出 {{int(summary.output)}}</small></div>
      <div><p>结算金额</p><strong>{{usd(summary.cost)}}</strong><small>另有预留 {{usd(summary.held)}}</small></div>
    </section>
    <section class="panel">
      <div class="filters">
        <div class="with-icon search"><Search/><input v-model="search" type="search" placeholder="搜索员工、分组或 #编号" aria-label="搜索员工、分组或编号"/></div>
        <select v-model="team" aria-label="分组"><option :value="null">全部分组</option><option :value="0">未分组</option><option v-for="[id,name] in teams" :key="id" :value="id">{{name}}</option></select>
        <select v-model="status" aria-label="员工筛选">
          <option value="">全部员工</option><option value="warning">额度预警</option>
          <option value="active">有调用</option><option value="unused">无调用</option><option value="off">已停用</option>
        </select>
        <select v-model="sort" aria-label="排序方式">
          <option value="tokens">按 Token 降序</option><option value="requests">按请求数降序</option>
          <option value="cost">按金额降序</option><option value="failed">按失败数降序</option>
        </select>
        <button v-if="search||team!==null||status" class="link" @click="reset">清空筛选</button>
        <p class="count">共 {{filtered.length}} 人</p>
      </div>
      <EmployeeBatch v-model="selected" :people="batchPeople" :page="page" :size="size"
        :disabled="loading || saving" @refresh="load"/>
      <div v-if="items.length" class="table-wrap">
        <table>
          <thead><tr><th>员工 / 分组</th><th>请求数</th><th>总 Token</th><th>{{period.title}}结算 / 额度</th><th class="right">操作</th></tr></thead>
          <tbody>
            <tr v-for="{p,u,cap,percent,warnings} in items" :key="p.id" :class="{chosen:selected.has(p.id)}">
              <td><label class="person">
                <input v-model="selected" type="checkbox" :value="p.id" :aria-label="'选择'+p.name+' #'+p.id"
                  :disabled="loading || saving || (selected.size>=batchLimit && !selected.has(p.id))"/>
                <span class="avatar">{{[...p.name][0]}}</span>
                <span class="identity"><strong>{{p.name}}</strong> <span v-if="!p.enabled" class="tag">已停用</span>
                  <small>{{p.team_name||'未分组'}} · #{{p.id}}</small></span></label></td>
              <td><strong>{{int(u.requests)}}</strong><span class="mobile-label"> 次请求</span>
                <small :class="{danger:u.failed}">失败 {{int(u.failed)}}<template v-if="u.pending"> · 处理中 {{int(u.pending)}}</template></small></td>
              <td><strong>{{int(u.tokens)}}</strong><span class="mobile-label"> Token</span>
                <small>输入 {{int(u.input_tokens)}} · 输出 {{int(u.output_tokens)}}</small></td>
              <td class="budget">
                <span class="mobile-label">{{period.title}}结算 / 额度　</span>
                <strong>{{usd(u.cost)}}</strong> / {{cap?usd(cap):'不限'}}
                <div class="meter" v-if="cap"><span :style="{width:percent+'%'}" :class="{high:percent>=80,full:percent>=100}"></span></div>
                <small v-if="warnings.length" class="danger warnings"><span v-for="text in warnings" :key="text">{{text}}</span></small>
                <small v-if="u.held_cost">另有预留 {{usd(u.held_cost)}}</small>
              </td>
              <td><div class="actions">
                <button class="link" :disabled="loading" @click="edit(p)">调整额度</button>
                <a class="link" :href="logs(p.id)">调用明细<ChevronRight/></a>
              </div></td>
            </tr>
          </tbody>
        </table>
      </div>
      <div v-else class="empty"><Search/><strong>没有符合条件的员工</strong><button class="btn" @click="reset">清空筛选</button></div>
      <div v-if="filtered.length>size" class="pagination"><ElPagination layout="prev, pager, next" v-model:current-page="page" :page-size="size" :pager-count="5" :total="filtered.length"/></div>
      <div class="footnote"><Info :size="15"/><span>任一周期的已用金额达到额度的 80% 时会预警。月额度为 0 表示不限。<a href="#models">模型的输入、缓存读写和输出单价</a>均为 0 时仍统计 Token，不扣美元额度。</span></div>
    </section>
  </div>
  <ElDialog v-model="editing" title="调整员工额度" width="500px" destroy-on-close :close-on-click-modal="false" :show-close="!saving" :close-on-press-escape="!saving">
    <form v-if="target" class="stack" @submit.prevent="save">
      <div class="person"><span class="avatar">{{[...target.name][0]}}</span><div><strong>{{target.name}}</strong><small>{{target.team_name||'未分组'}} · #{{target.id}}</small></div></div>
      <div class="pair">
        <label class="field" v-for="v in periods" :key="v.id"><span>{{v.title}}额度（USD）</span>
          <input type="number" step="any" min="0" max="100000000" v-model.number="quotas[v.limit]" required :disabled="saving"/>
          <small>已用 {{usd(target[v.cost])}}</small>
        </label>
      </div>
      <p class="hint">0 表示不限。任一周期额度用尽后，该员工的所有密钥都会暂停新请求。修改额度不会清空已用金额。</p>
      <div class="footer"><button class="btn" type="button" :disabled="saving" @click="editing=false">取消</button>
        <button class="btn primary" :disabled="saving">{{saving?'保存中…':'保存额度'}}</button></div>
    </form>
  </ElDialog>
</template>

<style scoped>
.panel{overflow:clip}
.table-wrap{scroll-margin-top:100px}
.title-row{display:flex;align-items:center;flex-wrap:wrap;gap:6px 15px;margin-bottom:5px}
.title-row h1{margin:0}
.periods{display:flex;background:#eaf0f2;border-radius:9px;padding:4px;gap:3px}
.periods button{border-radius:6px;padding:7px 16px;color:var(--soft);white-space:nowrap;font-size:13px}
.periods [aria-pressed=true]{background:#fff;box-shadow:0 1px 3px #162c3917;color:var(--primary);font-weight:600}
.overview{display:grid;grid-template-columns:1fr 1fr 1.25fr 1fr;padding:20px 0;font-variant-numeric:tabular-nums}
.overview>div{padding:0 22px;min-width:0;overflow-wrap:anywhere}
.overview>div+div{border-left:1px solid var(--border)}
.overview p{font-size:13px;color:var(--soft)}
.overview strong{display:block;font-size:clamp(21px,2vw,28px);margin:6px 0}
.overview strong span{font-size:14px;font-weight:400;color:var(--muted)}
.person{display:flex;align-items:center;gap:11px;overflow-wrap:anywhere;white-space:normal}
td .identity{max-width:165px}
td .person,.person input{cursor:pointer}
.person input{flex:none;margin:0}
tbody tr.chosen{background:#f0faf6}
.meter{max-width:180px;margin:7px 0 3px}
.meter .high{background:#dc921d}.meter .full{background:var(--red)}
.budget small{white-space:normal;max-width:225px}
.warnings{display:flex;flex-wrap:wrap;column-gap:10px}
.warnings span{white-space:nowrap}
.mobile-label{display:none}
.footnote{display:flex;gap:8px;align-items:flex-start;padding:15px 22px;border-top:1px solid var(--border);font-size:12px;color:var(--muted);line-height:1.6}
.footnote svg{margin-top:2px}.footnote a{color:var(--primary)}
@media(max-width:1020px){
  .overview>div{padding:0 14px}
  .periods button{padding:7px 11px}
}
@media(max-width:780px){
  .page-head{flex-wrap:wrap}.periods{width:100%}.periods button{flex:1}
  .overview{grid-template-columns:repeat(2,minmax(0,1fr));row-gap:20px;padding:16px 0}
  .overview>div:nth-child(3){border-left:0}
  table,tbody{display:block}
  thead{position:absolute;clip-path:inset(50%);width:1px;height:1px;overflow:hidden}
  tbody tr{display:grid;grid-template-columns:1fr 1.5fr;align-items:center;gap:14px;padding:17px;border-top:1px solid var(--border)}
  tbody tr td,tbody tr td:first-child,tbody tr td:last-child{padding:0;border:0;white-space:normal;overflow-wrap:anywhere}
  td:first-child,td:nth-child(4),td:last-child{grid-column:1/-1}
  .mobile-label{display:inline}
  .meter,td .identity,.budget small{max-width:none}
  .actions{justify-content:space-between}
  .filters select{min-width:110px;flex:1}
  .footnote{padding:14px}
}
</style>
