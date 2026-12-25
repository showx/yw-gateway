<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { ElPagination } from 'element-plus'
import { ArrowDown, ArrowUpRight, Boxes, ChevronRight, KeyRound, Download, Activity, Layers, CircleDollarSign, CircleCheck, Network, ScrollText, Users } from 'lucide-vue-next'
import { api, int, usd, reload, reportRange, reportParams, reportPage, saveReportView, type Dashboard, type Daily, type ReportFiltersValue, type UsageSummary } from './api'
import { briefUSD, costPerCall, successRate, percent, logLink, trendCSV } from './analytics'
import { formatSeconds } from './duration'
import { dashboardViewParams } from './reportDates'
import UsagePerformance from './UsagePerformance.vue'
import UsageHeatmap from './UsageHeatmap.vue'
import UsageStatuses from './UsageStatuses.vue'
import { metrics } from './trendMath'
import ReportFilters from './ReportFilters.vue'
import RuntimeStatus from './RuntimeStatus.vue'
import NetworkMonitor from './NetworkMonitor.vue'
import UsageTrend, { type TrendMetric } from './UsageTrend.vue'

const dimensions = {employees:'员工',keys:'密钥',teams:'分组',models:'模型',channels:'渠道'}
const sorts = {tokens:'总 Token',cost:'结算金额',requests:'请求数',failed:'失败数',input_tokens:'输入 Token',output_tokens:'输出 Token',avg_ms:'平均耗时',avg_cost:'单次费用',failure_rate:'失败率'}
type Dimension=keyof typeof dimensions
type Sort=keyof typeof sorts
const initial=reportParams(location.hash)
let followToday=!initial.from && !initial.to
const original=new URLSearchParams(location.hash.split('?')[1])
const defaultDimension:Dimension=initial.employee_id && !initial.key_id ? 'keys' : initial.key_id || initial.channel_id ? 'models' : 'employees'
const dimension=ref<Dimension>(Object.hasOwn(dimensions,original.get('dimension')||'') ? original.get('dimension') as Dimension : defaultDimension)
const sort=ref<Sort>(Object.hasOwn(sorts,original.get('sort')||'') ? original.get('sort') as Sort : 'tokens')
const active=ref<ReportFiltersValue>({...reportRange(),...initial})
const page=ref(reportPage(original))
const size=10
const data=ref<Dashboard>()
const summary=computed(()=>data.value?.summary)
const busy=ref(false)
const failed=ref(false)
const metric=ref<TrendMetric>(Object.hasOwn(metrics,original.get('metric')||'') ? original.get('metric') as TrendMetric : 'requests')
const dirty=ref(false)
const compare=ref(original.get('compare')!=='off')
const resources=computed(()=>!data.value?[]:[
  {title:'员工',value:data.value.active_employees,icon:Users,link:'employees'},
  {title:'密钥',value:data.value.active_keys,icon:KeyRound,link:'employees'},
  {title:'渠道',value:data.value.active_channels,icon:Network,link:'channels'},
  {title:'模型',value:data.value.active_models,icon:Boxes,link:'models'}
])
const next=computed(()=>{
  const d=data.value
  if(!d) return
  if(!d.active_channels) return {link:'channels',title:'接入上游渠道',hint:'添加 ChatGPT 授权或团队 API Key。',step:1}
  if(!d.active_models) return {link:'models',title:'配置可用模型',hint:'选择可用模型并设置单价。',step:2}
  if(!d.active_employees || !d.active_keys) return {link:'employees',title:'为员工分配密钥',hint:'设置员工共享额度并发放密钥。',step:3}
})
const previous=computed(()=>data.value?.previous)
const originalRange=ref<ReportFiltersValue>()
const filteredReview=computed(()=>['uncertain','overage'].includes(active.value.review))

function change(now:number|undefined, before:number|undefined, points=false){
  if(now===undefined || before===undefined) return '无法比较'
  if(now===before) return '持平'
  if(!points && before===0) return '新增'
  const delta=points ? now-before : (now-before)*100/before
  const amount=Math.abs(delta)
  const digits=amount<0.1 ? '<0.1' : amount>99999 ? '>99,999' : int(Number(amount.toFixed(1)))
  return (delta>0?'↑ ':'↓ ')+digits+(points?' 个百分点':'%')
}
const cards=computed(()=>{
  const s=summary.value
  const p=previous.value
  if(!s)return []
  return [
    { id:'requests',icon:Activity,label:'总请求',value:int(s.requests), detail:['成功 '+int(s.success),'失败 '+int(s.failed),...(s.pending?['处理中 '+int(s.pending)]:[])],
      prior:p && int(p.requests), delta:change(s.requests,p?.requests) },
    { id:'tokens',icon:Layers,label:'总 Token',value:int(s.tokens), detail:['输入 '+int(s.input_tokens),'输出 '+int(s.output_tokens),
      ...(s.cache_read_tokens || s.cache_write_tokens ? ['输入含缓存读 '+int(s.cache_read_tokens)+'、写 '+int(s.cache_write_tokens)] : [])],
      prior:p && int(p.tokens), delta:change(s.tokens,p?.tokens) },
    { id:'cost',icon:CircleDollarSign,label:'员工结算金额',value:briefUSD(s.cost), detail:['单次费用 '+avgCost(s)],
      prior:p && briefUSD(p.cost), delta:change(s.cost,p?.cost) },
    { id:'rate',icon:CircleCheck,label:'请求成功率',value:percent(successRate(s)),detail:['平均耗时 '+latency(s),
      ...(data.value?.quality.incomplete ? ['含 '+int(data.value.quality.incomplete)+' 次回复未完成'] : [])],
      prior:p && percent(successRate(p)), delta:change(successRate(s),p && successRate(p),true) }
  ] as const
})
function avgCost(row:UsageSummary) {
  const value=costPerCall(row)
  return value===undefined ? '—' : briefUSD(value)
}
function latency(row:UsageSummary) {
  return row.success+row.failed ? formatSeconds(row.avg_ms) : '—'
}

const columns = [
  {id:'requests', label:'请求', display:(r:UsageSummary)=>int(r.requests)},
  {id:'failed', label:'失败', display:(r:UsageSummary)=>int(r.failed)},
  {id:'failure_rate', label:'失败率', display:(r:UsageSummary)=>percent(r.success+r.failed ? 100*r.failed/(r.success+r.failed) : undefined)},
  {id:'input_tokens', label:'输入', display:(r:UsageSummary)=>int(r.input_tokens)},
  {id:'output_tokens', label:'输出', display:(r:UsageSummary)=>int(r.output_tokens)},
  {id:'tokens', label:'总 Token', display:(r:UsageSummary)=>int(r.tokens)},
  {id:'avg_ms', label:'平均耗时', display:latency},
  {id:'avg_cost',label:'单次费用',display:avgCost},
  {id:'cost', label:'结算金额', display:(r:UsageSummary)=>(r.estimated_cost?'≈ ':'')+briefUSD(r.cost)}
] as const
function shareValue(row?:UsageSummary){
  const key=sort.value
  if(!row || key==='avg_ms' || key==='avg_cost' || key==='failure_rate')return 0
  return row[key]
}
const shareTotal=computed(()=>shareValue(summary.value))
const rows=computed(()=>data.value?.ranking.map((row,i)=>({
  row,
  position:(page.value-1)*size+i+1,
  share:shareTotal.value ? shareValue(row)/shareTotal.value*100 : undefined
})))
function changeSort(id:Sort) {
  if (id===sort.value || busy.value) return
  sort.value=id
  void load()
}
function logs(where:ReportFiltersValue={}){
  return logLink(active.value,where)
}
function exportTrend(){
  const d=data.value
  if(!d || busy.value || dirty.value)return
  const blob=new Blob([trendCSV(d.trend,d.previous_trend,d.as_of)],{type:'text/csv;charset=utf-8'})
  const link=document.createElement('a')
  link.href=URL.createObjectURL(blob)
  link.download='yw-trend-'+active.value.from+'-'+active.value.to+'.csv'
  link.click()
  window.setTimeout(()=>URL.revokeObjectURL(link.href),30000)
}
function selectDay(t:Daily){
  if(data.value?.hourly || busy.value)return
  followToday=false
  originalRange.value=active.value
  active.value={...active.value,from:t.date,to:t.date}
  data.value=undefined
  void load()
}
function backToRange(){
  if(originalRange.value && !busy.value) apply(originalRange.value)
}
let seq=0
async function load(p=1){
  const request=++seq
  busy.value=true
  failed.value=false
  try{
    const params=new URLSearchParams({...active.value,dimension:dimension.value,sort:sort.value})
    const d=await api<Dashboard>('/dashboard?'+params+'&size='+size+'&page='+p)
    if(request!==seq)return
    if(p>1 && !d.ranking.length) return void load(1)
    data.value=d
    page.value=p
    saveView()
  }catch{if(request===seq)failed.value=true}
  finally{if(request===seq)busy.value=false}
}
function apply(value:ReportFiltersValue,today=followToday){
  followToday=today
  originalRange.value=undefined
  active.value={...value}
  data.value=undefined
  void load()
}
function changeDim(id:Dimension) {
  if(dimension.value===id)return
  dimension.value=id
  void load()
}
function saveView(){
  if(!data.value || failed.value)return
  const params=dashboardViewParams({...active.value,dimension:dimension.value,sort:sort.value},followToday)
  if(page.value>1)params.set('page',String(page.value))
  if(metric.value!=='requests')params.set('metric',metric.value)
  if(!compare.value)params.set('compare','off')
  saveReportView('dashboard',params)
}
watch([metric,compare],saveView)
function refreshToday(){
  if(!followToday || dirty.value) return false
  const today=reportRange()
  if(active.value.from===today.from) return false
  apply({...active.value,...today},true)
  return true
}
function onVisible(){
  if(!document.hidden) refreshToday()
}
watch(reload,()=>{if(!refreshToday()) void load(page.value)},{immediate:true})
const rollover=window.setInterval(onVisible,60_000)
document.addEventListener('visibilitychange',onVisible)
onBeforeUnmount(()=>{
  seq++
  window.clearInterval(rollover)
  document.removeEventListener('visibilitychange',onVisible)
})
</script>
<template>
  <div class="page-head">
    <div><h1>数据看板</h1><p>按请求开始时间统计 · 上海时间<template v-if="data?.as_of"> · 更新于 {{data.as_of}}</template></p></div>
    <div class="inline">
      <button class="btn" :disabled="!data?.summary.requests && !data?.previous?.requests || busy || failed || dirty" @click="exportTrend" title="导出本期和上期的分时统计 CSV"><Download/>导出趋势</button>
      <a class="btn primary" :href="logs()"><ScrollText/>查看明细</a>
    </div>
  </div>
  <div class="stack">
    <RuntimeStatus compact/>
    <NetworkMonitor/>
    <a :href="'#'+next.link" v-if="next" class="guide">
      <span class="step">{{next.step}} / 3</span>
      <div><strong>{{next.title}}</strong><p>{{next.hint}}</p></div>
      <span class="link">前往配置 <ChevronRight/></span>
    </a>
    <ReportFilters dashboard :value="active" :loading="busy" @apply="apply" @dirty="dirty=$event"/>
    <div v-if="failed" class="panel empty"><strong>读取统计失败</strong><button class="btn" @click="load()">重试</button></div>
    <div v-else-if="!data || !summary" class="panel empty">正在统计用量…</div>
    <template v-else>
      <section class="overview">
        <header>
          <h2>用量概览</h2>
          <span>活跃员工 {{int(data.quality.employees)}} 人 · {{int(data.quality.models)}} 个模型 · {{int(data.quality.channels)}} 个渠道</span>
          <span v-if="previous" class="period">
            对比上期 {{data.previous_from}}{{data.previous_to!==data.previous_from?' 至 '+data.previous_to:''}}
            <template v-if="data.previous_aligned"> · 截至同一时刻</template>
          </span>
        </header>
        <div class="stats">
          <button v-for="card in cards" :key="card.id" class="panel stat" :class="card.id" :aria-pressed="metric===card.id"
              :title="card.id==='cost'?'本期 '+usd(summary.cost)+(previous?' · 上期 '+usd(previous.cost):''):'查看'+card.label+'趋势'" @click="metric=card.id">
            <div class="stat-label"><component :is="card.icon" :size="17"/>{{card.label}}</div>
            <strong :style="{'--digits':card.value.length}">{{card.value}}</strong>
            <div class="compare" v-if="previous">
              <span>上期 {{card.prior}}</span>
              <b :class="{changed:/^[↑↓]/.test(card.delta),danger:card.id==='rate' && card.delta.startsWith('↓')}">{{card.delta}}</b>
            </div>
            <div class="detail"><span v-for="item in card.detail" :key="item">{{item}}</span></div>
          </button>
        </div>
      </section>
      <a v-if="summary.unreviewed" class="notice audit" :href="logs({review:filteredReview?active.review:'pending'})">
        <strong>{{int(summary.unreviewed)}} 笔费用待核对</strong>
        <span v-if="summary.overage_cost">本期超额未扣 {{usd(summary.overage_cost)}}，未计入结算。</span>
        <span v-else>请与上游账单核对。</span>
        <b>{{filteredReview?'查看该类明细':'查看待核对明细'}} →</b>
      </a>
      <div class="dash-grid">
        <UsageTrend v-model="metric" v-model:compare="compare" :trend="data.trend" :hourly="data.hourly" :busy="busy" :summary="summary"
                    :previous-trend="data.previous_trend" :previous-aligned="data.previous_aligned" :as-of="data.as_of"
                    :can-return="!!originalRange" @select="selectDay" @back="backToRange"/>
        <UsagePerformance :data="data" :active="active"/>
        <UsageHeatmap :cells="data.quality.heatmap" :active="active"/>
        <UsageStatuses :data="data" :active="active"/>
      </div>
      <section class="panel rank">
        <div class="panel-head">
          <h2>用量排行</h2>
          <div class="segments">
            <button v-for="(name,id) in dimensions" :key="id" :disabled="busy" :aria-pressed="dimension===id" :class="{active:dimension===id}" @click="changeDim(id)">{{name}}</button>
          </div>
          <select v-model="sort" :disabled="busy" aria-label="排行排序" @change="load()">
            <option v-for="(label,id) in sorts" :key="id" :value="id">按{{label}}降序</option>
          </select>
        </div>
        <p v-if="dimension==='teams'" class="roster">分组按当前成员汇总，包含入组前的调用。</p>
        <div class="table-wrap" :class="{loading:busy}" :aria-busy="busy">
          <table>
            <thead>
              <tr>
                <th scope="col">{{dimensions[dimension]}}<span v-if="shareTotal"> · {{sorts[sort]}}占比</span></th>
                <th v-for="c in columns" :key="c.id" scope="col" :aria-sort="sort===c.id?'descending':undefined">
                  <button :class="{chosen:sort===c.id}" :disabled="busy" :title="'按'+sorts[c.id]+'降序'" @click="changeSort(c.id)">
                    {{c.label}}<ArrowDown v-if="sort===c.id" :size="13"/>
                  </button>
                </th>
                <th scope="col">操作</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="{row:r,position,share} in rows" :key="position">
                <td class="identity">
                  <span class="position" :class="{leader:position<=3}">{{position}}</span>
                  <div>
                    <div class="name">
                      <strong>{{r.name}}</strong>
                      <span v-if="share!==undefined" :title="sorts[sort]+'占比'">{{percent(share)}}</span>
                    </div>
                    <div v-if="share!==undefined" class="meter" aria-hidden="true"><span :style="{width:share+'%'}"/></div>
                  </div>
                </td>
                <td v-for="c in columns" :key="c.id" :data-label="c.label" :class="{chosen:sort===c.id,danger:c.id==='failed' && r.failed}"
                    :title="c.id==='cost'?usd(r.cost)+(r.estimated_cost?' · 含历史估算 '+usd(r.estimated_cost):''):c.id==='failure_rate'?'成功率 '+percent(successRate(r)):undefined">
                  <a v-if="c.id==='failed' && r.failed" class="failure-link" :href="logs({...r.filter,status:'error'})">{{c.display(r)}}</a>
                  <template v-else>{{c.display(r)}}</template>
                  <small v-if="c.id==='cost' && r.overage_cost" class="danger">超额未扣 {{usd(r.overage_cost)}}</small>
                </td>
                <td class="open"><a class="link" :href="logs(r.filter)">明细<ArrowUpRight/></a></td>
              </tr>
            </tbody>
          </table>
        </div>
        <p class="empty" v-if="!data.ranking.length">所选条件下没有调用记录</p>
        <div class="pagination" v-else>
          <p>共 {{int(data.group_total)}} 项 · 失败率、单次费用和平均耗时仅统计已完成请求。≈ 表示含历史估算。</p>
          <ElPagination v-if="data.group_total>size" :disabled="busy" :current-page="page" :page-size="size" :pager-count="5" layout="prev,pager,next" :total="data.group_total" @current-change="load"/>
        </div>
      </section>
      <div class="panel resources">
        <strong>当前已启用</strong>
        <a v-for="r in resources" :key="r.link+r.title" :href="'#'+r.link"><component :is="r.icon" :size="16"/>{{r.title}} <b>{{r.value}}</b></a>
      </div>
    </template>
  </div>
</template>
<style scoped>
.audit{display:flex;gap:8px 16px;align-items:center;flex-wrap:wrap}.audit b{margin-left:auto}
.guide{display:flex;align-items:center;gap:14px;background:#e6f4f0;border:1px solid #cfe9e1;color:#154e42;border-radius:12px;padding:17px 22px}
.guide:hover{background:#e0f2ec}.step{padding:7px 10px;border-radius:9px;color:white;background:var(--primary);font-weight:600;white-space:nowrap}.guide p{color:#49766d;font-size:13px;margin-top:3px}.guide .link{margin-left:auto}
.overview{font-variant-numeric:tabular-nums;container:overview / inline-size}
.overview header,.stat .compare,.detail{display:flex;align-items:center;flex-wrap:wrap;gap:3px 10px;color:var(--muted);font-size:12px}
.overview header{gap:5px 14px;margin-bottom:12px}
.overview h2{color:var(--ink)}
.period{margin-left:auto}
.stats{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:14px}
.stat{display:flex;flex-direction:column;padding:16px clamp(14px,1.65cqw,24px);overflow-wrap:anywhere;container-type:inline-size;text-align:left}
.stat:hover{border-color:#9ccfc1}
.stat[aria-pressed=true]{border-color:#5fb7a5;box-shadow:0 0 0 1px #1a9e8815}
.stat-label{display:flex;align-items:center;gap:8px;color:var(--soft);font-size:13px}
.stat-label svg{color:var(--primary)}.tokens svg{color:#557acc}.cost svg{color:#bd7e2e}.rate svg{color:#7759ca}
.stat strong{display:flex;align-items:center;min-height:34px;font-size:clamp(16px,min(14cqw,166cqw / var(--digits)),30px);letter-spacing:-.7px;line-height:1.2;margin:7px 0 6px}
.compare b{font-weight:500;color:var(--soft)}
.compare .changed{font-weight:600}
.compare .changed:not(.danger){color:var(--primary)}
.compare .danger{color:var(--red)}
.detail{margin-top:6px}
.dash-grid{display:grid;grid-template-columns:minmax(0,2fr) minmax(307px,1fr);gap:18px}
.roster{font-size:12px;margin:-4px 22px 14px}
.failure-link{text-decoration:underline;text-underline-offset:3px}
.panel-head,.segments,.rank th button,.name{display:flex;align-items:center}
.panel-head{padding:16px 22px;gap:12px;flex-wrap:wrap}
.segments{border-radius:8px;background:#f2f5f6;padding:3px;gap:2px;flex-wrap:wrap}
.segments button{color:var(--soft);font-size:13px;min-width:52px;padding:6px 10px;border-radius:6px;line-height:1.35}
.segments button.active{background:white;color:var(--primary);box-shadow:0 1px 3px #162c3917;font-weight:600}
.rank .panel-head select{width:auto;font-size:13px;height:34px;margin-left:auto}
.rank .empty{min-height:100px}
.loading{opacity:.5}
.rank th,.rank td{padding-inline:10px;text-align:right}
.rank th:first-child,.rank td:first-child{padding-left:22px;text-align:left}
.rank th:last-child,.rank td:last-child{padding-right:22px}
.rank th button{margin-left:auto;gap:3px}
.rank .chosen:not(.danger),.rank th button:hover{color:var(--primary)}
.rank .chosen{font-weight:600}
.rank td strong{font-size:13px}
.rank td a{justify-content:flex-end}
.identity{position:relative}
.identity>div{margin-left:30px;min-width:112px;max-width:270px}
.name{gap:8px;justify-content:space-between}
.name strong{white-space:normal;overflow-wrap:anywhere}
.name span{font-size:12px;color:var(--muted)}
.identity .meter{margin-top:7px;height:4px}
.identity .meter span{background:#35ad96}
.position{position:absolute;left:22px;top:50%;transform:translateY(-50%);font-weight:600;font-size:12px;min-width:22px;text-align:center;background:#eff3f6;padding:3px 5px;border-radius:6px}
.position.leader{background:#dff4ed;color:var(--primary)}
.resources{padding:18px 22px;justify-content:space-between;gap:13px;flex-wrap:wrap;font-size:13px;color:var(--soft)}
.resources b{color:var(--ink)}
@container overview (max-width:830px){
  .stats{grid-template-columns:1fr 1fr;gap:12px}
  .period{margin-left:0}
}
@container overview (max-width:470px){
  .stats{gap:8px}
  .stat{padding:13px 11px}
  .compare b{width:100%}
  .detail{gap:3px 7px}
  .period{flex-basis:100%}
}
@media(min-width:1061px) and (max-height:780px){
  .page-head{margin-bottom:16px}
  .stack{gap:14px}
  .stat{padding-block:12px}
  .stat strong{margin:3px 0}
  .detail{margin-top:3px}
}
@media(max-width:1060px){
  .dash-grid{grid-template-columns:minmax(0,1fr)}
}
@media(max-width:720px){
  .rank .panel-head{padding:16px}
  .rank .panel-head select{order:1}
  .segments{width:100%;order:2}
  .segments button{flex:1;min-width:44px;padding-inline:7px}
  .rank table,.rank tbody{display:block}
  .rank thead{display:none}
  .rank tr{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:12px 8px;padding:16px;border-top:1px solid var(--border)}
  .rank tr td,.rank tr td:first-child,.rank tr td:last-child{padding:0;border:0;text-align:left;overflow-wrap:anywhere;white-space:normal}
  .rank .identity{grid-column:1/-2}
  .position{left:0}
  .identity>div{max-width:none}
  .rank td[data-label]:before{display:block;content:attr(data-label);font-size:12px;font-weight:400;color:var(--muted);margin-bottom:3px}
  .rank .open{grid-row:1;grid-column:-2/-1}
}
@media(max-width:600px){
  .page-head>div{flex:1;min-width:145px}
  .guide{flex-wrap:wrap;padding:16px}
  .guide .link{margin-left:0}
  .page-head{flex-direction:column;align-items:flex-start;gap:10px}.page-head .btn{font-size:13px;height:34px}
  .resources{padding:16px}
}
@media(max-width:480px){
  .rank tr{grid-template-columns:repeat(6,minmax(0,1fr))}
  .rank td[data-label]{grid-column:span 3}
  .rank .identity{grid-column:1/-3}
  .rank .open{grid-column:-3/-1}
}
</style>
