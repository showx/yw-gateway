<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { ElPagination } from 'element-plus'
import { ArrowLeft, ChevronRight, RefreshCw, Search, Users } from 'lucide-vue-next'
import { AccessError, canViewLogs, int, periods, summarizeTeams, teamApi, usd, when, type Member, type Period, type TeamSession, type TeamTraffic } from './teamPortal'
import TeamPortalLogs from './TeamPortalLogs.vue'
import { formatSeconds } from './duration'

const props = defineProps<{session:TeamSession;revision:number;checking:boolean}>()
const emit = defineEmits<{refresh:[];denied:[]}>()
const teams = computed(()=>props.session.teams ?? [])
const admin = computed(()=>props.session.role==='admin')
const showLogs = computed(()=>canViewLogs(props.session))
const team = ref(0)
const selection = computed(()=>teams.value.find(t=>t.id===team.value))
const period = ref<Period>('month')
const report = ref<TeamTraffic>()
const loading = ref(false)
const error = ref('')
const search = ref('')
const sort = ref<'tokens'|'requests'|'failed'|'cost'>('tokens')
const page = ref(1)
const size = 15
const groupPage = ref(1)
const groupSize = 5
const detail = ref<Member>()
let generation = 0

async function load() {
  const ticket = ++generation
  loading.value = true
  error.value = ''
  try {
    const query = new URLSearchParams({period:period.value})
    if (team.value) query.set('team_id',String(team.value))
    const result = await teamApi<TeamTraffic>('traffic?'+query)
    if (ticket!==generation) return
    report.value = result
    const old = detail.value
    if (old) detail.value = result.items.find(m=>m.id===old.id && m.team_id===old.team_id && m.joined_at===old.joined_at)
  } catch (e) {
    if (ticket!==generation) return
    report.value = detail.value = undefined
    if (e instanceof AccessError) emit('denied')
    else error.value = (e as Error).message
  } finally { if (ticket===generation) loading.value = false }
}
watch([team,period],()=>{
  report.value = detail.value = undefined
  page.value = 1
  void load()
})
watch(team,()=>{ search.value='' })
watch(period,()=>{ groupPage.value=1 })
watch(()=>props.revision,load,{immediate:true})
onBeforeUnmount(()=>generation++)

const range = computed(()=>{
  const r = report.value
  if (!r) return ''
  return !r.from ? '截至 '+r.to : r.from===r.to ? r.to : r.from+' 至 '+r.to
})
const tokens = (p:Member)=>p.input_tokens+p.output_tokens
const score = (p:Member)=>sort.value==='tokens'?tokens(p):p[sort.value] ?? 0
const summary = computed(()=>summarizeTeams(team.value ? teams.value.filter(t=>t.id===team.value) : teams.value,report.value?.items ?? []))
const totals = computed(()=>summary.value.total)
const groups = computed(()=>summary.value.rows.slice((groupPage.value-1)*groupSize,groupPage.value*groupSize))
const members = computed(()=>{
  const term = search.value.trim().toLowerCase()
  return summary.value.visible.filter(p=>!term || [p.name,'#'+p.id,team.value?'':p.team_name].join(' ').toLowerCase().includes(term))
    .sort((a,b)=>score(b)-score(a) || a.id-b.id)
})
const rows = computed(()=>members.value.slice((page.value-1)*size,page.value*size))
watch([search,sort],()=>page.value=1)
watch(members,list=>page.value=Math.min(page.value,Math.max(1,Math.ceil(list.length/size))))
function rate(p:{success:number;failed:number}) {
  if (!p.success && !p.failed) return '—'
  const value = p.success*100/(p.success+p.failed)
  return (value>99.9 && value<100 ? '>99.9' : value>0 && value<0.1 ? '<0.1' : Number(value.toFixed(1)))+'%'
}
</script>

<template>
  <main class="stack">
    <div class="page-head">
      <div class="heading">
        <button v-if="admin && team" class="link" @click="team=0"><ArrowLeft/>返回全部分组</button>
        <h1>{{ selection?.name ?? (admin ? '全部分组用量' : '组内用量') }} <span class="tag good">{{admin?'管理员 · 只读':'组长'}}</span></h1>
        <p v-if="admin">可查看所有分组的成员用量和费用，不含未分组员工、逐条调用明细和对话正文。</p>
        <p v-else>限已授权的分组{{showLogs?'，调用明细不含对话正文':'，不含逐条调用明细和对话正文'}}。</p>
        <p>仅统计成员本次入组后的调用 · 上海时间</p>
      </div>
      <div class="controls">
        <select aria-label="选择分组" v-model="team">
          <option :value="0">{{admin?'全部分组':'全部授权分组'}}</option>
          <option v-for="t in teams" :key="t.id" :value="t.id">{{t.name}}</option>
        </select>
        <div class="periods" role="group" aria-label="统计周期">
          <button v-for="(label,id) in periods" :key="id" :aria-pressed="period===id" @click="period=id">{{label}}</button>
        </div>
        <button class="btn refresh" aria-label="刷新用量" title="刷新用量" :disabled="checking || loading" @click="emit('refresh')">
          <RefreshCw :class="{spin:checking || loading}"/>
        </button>
      </div>
    </div>
    <div v-if="error" class="panel empty" role="alert">
      <strong>{{error}}</strong><button class="btn" @click="emit('refresh')">重试</button>
    </div>
    <div v-else-if="!report" class="panel empty" role="status">正在读取组内用量…</div>
    <template v-else>
      <section class="panel stats" aria-label="分组汇总">
        <div><span>有调用的成员</span><strong>{{int(totals.active)}} <em>/ {{int(totals.members)}} 人</em></strong><small>{{range}}</small></div>
        <div><span>总请求</span><strong>{{int(totals.requests)}}</strong><small>成功 {{int(totals.success)}} · 失败 {{int(totals.failed)}} · 处理中 {{int(totals.pending)}}</small></div>
        <div><span>总 Token</span><strong>{{int(totals.input+totals.output)}}</strong><small>输入 {{int(totals.input)}} · 输出 {{int(totals.output)}}</small></div>
        <div v-if="session.can_view_cost"><span>结算金额</span><strong>{{usd(totals.cost)}}</strong><small>美元 · USD</small></div>
        <div v-else><span>请求成功率</span><strong>{{rate(totals)}}</strong><small>仅统计已完成请求</small></div>
      </section>
      <section v-if="admin && !team && teams.length" class="panel comparison" aria-label="各组用量对比">
        <div class="filters">
          <h2>各组用量</h2>
          <span class="result">共 {{int(teams.length)}} 组 · 按 Token 降序</span>
        </div>
        <div class="table-wrap">
          <table>
            <thead><tr>
              <th>分组</th><th>活跃 / 总人数</th><th>请求数</th><th>成功率</th><th>总 Token</th>
              <th v-if="session.can_view_cost">结算金额</th><th class="right">操作</th>
            </tr></thead>
            <tbody>
              <tr v-for="g in groups" :key="g.id">
                <td class="person"><strong>{{g.name}}</strong></td>
                <td data-label="活跃 / 总人数">{{int(g.active)}} / {{int(g.members)}}</td>
                <td data-label="请求数">{{int(g.requests)}}</td>
                <td data-label="成功率">{{rate(g)}}</td>
                <td data-label="总 Token"><strong>{{int(g.input+g.output)}}</strong></td>
                <td data-label="结算金额" v-if="session.can_view_cost">{{usd(g.cost)}}</td>
                <td class="details"><button class="link" :aria-label="'查看'+g.name+'的组员'" @click="team=g.id">查看组员<ChevronRight/></button></td>
              </tr>
            </tbody>
          </table>
        </div>
        <div class="pagination" v-if="teams.length>groupSize">
          <ElPagination v-model:current-page="groupPage" layout="prev, pager, next" :page-size="groupSize" :pager-count="5" :total="teams.length"/>
        </div>
      </section>
      <section class="panel">
        <div class="filters">
          <h2>成员用量</h2>
          <span class="result">共 {{int(members.length)}} 人</span>
          <div class="with-icon search"><Search/><input type="search" v-model="search" aria-label="搜索成员" :placeholder="team?'搜索姓名或 #编号':'搜索姓名、分组或 #编号'"/></div>
          <select aria-label="成员排序" v-model="sort">
            <option value="tokens">按 Token 降序</option>
            <option value="requests">按请求数降序</option>
            <option value="failed">按失败数降序</option>
            <option value="cost" v-if="session.can_view_cost">按金额降序</option>
          </select>
        </div>
        <div v-if="!rows.length" class="empty">
          <Users/>
          <strong>{{search.trim() ? '没有匹配的成员' : teams.length ? '分组暂无成员' : admin ? '暂未创建分组' : '暂无授权分组'}}</strong>
          <button class="link" v-if="search.trim()" @click="search=''">清空搜索</button>
        </div>
        <div v-else class="table-wrap">
          <table>
            <thead><tr>
              <th>{{team?'成员':'成员 / 分组'}}</th><th>请求数</th><th>成功率</th><th>总 Token</th>
              <th v-if="session.can_view_cost">结算金额</th><th>平均耗时</th><th>最近调用</th>
              <th v-if="showLogs" class="right">操作</th>
            </tr></thead>
            <tbody>
              <tr v-for="p in rows" :key="p.id">
                <td class="person">
                  <strong>{{p.name}}</strong> <span v-if="!p.enabled" class="tag">已停用</span>
                  <small><template v-if="!team">{{p.team_name}} · </template>#{{p.id}}</small>
                </td>
                <td data-label="请求数">
                  <strong>{{int(p.requests)}}</strong>
                  <small :class="{danger:p.failed}">失败 {{int(p.failed)}}<template v-if="p.pending"> · 处理中 {{int(p.pending)}}</template></small>
                </td>
                <td data-label="成功率">{{rate(p)}}</td>
                <td data-label="总 Token" class="tokens">
                  <strong>{{int(tokens(p))}}</strong><small>输入 {{int(p.input_tokens)}} · 输出 {{int(p.output_tokens)}}</small>
                </td>
                <td data-label="结算金额" v-if="session.can_view_cost">{{usd(p.cost)}}</td>
                <td data-label="平均耗时">{{p.success+p.failed ? formatSeconds(p.avg_ms) : '—'}}</td>
                <td data-label="最近调用" class="last">{{when(p.last_used_at)}}</td>
                <td class="details" v-if="showLogs">
                  <button class="link" :aria-label="'查看'+p.name+'的调用明细'" @click="detail=p">明细<ChevronRight/></button>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
        <div class="pagination" v-if="members.length>size">
          <ElPagination v-model:current-page="page" layout="prev, pager, next" :page-size="size" :pager-count="5" :total="members.length"/>
        </div>
      </section>
      <TeamPortalLogs v-if="showLogs && detail" :member="detail" :period="period" :revision="revision"
        :show-cost="!!session.can_view_cost" @close="detail=undefined" @denied="emit('denied')"/>
    </template>
  </main>
</template>

<style scoped>
main{max-width:1420px;font-variant-numeric:tabular-nums}
.page-head{margin-bottom:3px;flex-wrap:wrap}
.heading{min-width:0;overflow-wrap:anywhere}
.heading .tag{vertical-align:middle;letter-spacing:0;white-space:nowrap}
.controls,.periods{display:flex;align-items:center;gap:10px}
.controls select{width:auto;max-width:245px}
.periods{gap:2px;background:white;border:1px solid var(--border);padding:3px;border-radius:9px}
.periods button{height:30px;padding:0 13px;border-radius:6px;color:var(--soft);white-space:nowrap;font-size:13px}
.periods button[aria-pressed=true]{background:var(--primary);color:white;font-weight:600}
.refresh{width:38px;padding:0}
.stats{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));padding:22px 0}
.stats>div{container-type:inline-size;padding:0 22px;overflow-wrap:anywhere}
.stats>div+div{border-left:1px solid var(--border)}
.stats span,.result{font-size:13px;color:var(--muted)}
.stats strong{display:block;margin:8px 0 6px;letter-spacing:-.5px;font-size:clamp(18px,11cqw,28px)}
.stats em{font-weight:400;font-style:normal;font-size:14px;color:var(--muted)}
.result{margin-right:auto}
.person{max-width:220px;white-space:normal;overflow-wrap:anywhere}
.details .link{margin-left:auto}
@media(min-width:901px){
  .comparison td{padding-block:9px}
}
@media(max-width:1020px){
  .stats{grid-template-columns:repeat(2,minmax(0,1fr));gap:20px 0}
  .stats>div:nth-child(3){border:0}
  .filters .search{width:205px}
}
@media(max-width:900px){
  table,tbody{display:block}
  thead{position:absolute;clip-path:inset(50%);width:1px;height:1px;overflow:hidden}
  tr{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:14px;padding:18px;border-top:1px solid var(--border)}
  tbody tr td,tbody tr td:first-child,tbody tr td:last-child{padding:0;border:0;white-space:normal;overflow-wrap:anywhere}
  td[data-label]::before{content:attr(data-label);display:block;margin-bottom:5px;font-size:12px;color:var(--muted)}
  .person{grid-column:1/-1;max-width:none}
  .person:has(~ .details){grid-column:1/-2}
  .details{grid-area:1/-2}
}
@media(max-width:680px){
  .controls{width:100%;display:grid;grid-template-columns:minmax(0,1fr) auto;gap:10px}
  .controls select{max-width:none}
  .refresh{grid-area:1/2}
  .periods{grid-column:1/-1}
  .periods button{flex:1}
  .stats>div{padding:0 15px}
  .filters .search{order:1;width:100%}
  tr{grid-template-columns:repeat(2,minmax(0,1fr));padding:15px}
  tbody tr td.person:has(~ .details){grid-area:1/1/2/-1;padding-right:64px}
  .comparison tbody tr td.person{padding-right:84px}
  .tokens,.last{grid-column:1/-1}
  .pagination{justify-content:center;padding:12px 4px}
}
</style>
