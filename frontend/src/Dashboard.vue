<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { ElPagination } from 'element-plus'
import { Activity, ArrowUpRight, Boxes, ChartColumn, ChevronRight, CheckCheck, KeyRound, Network, ScrollText, Users, Wallet } from 'lucide-vue-next'
import { api, int, usd, reload, reportRange, reportParams, reportPage, saveReportView, type Dashboard, type Daily, type ReportFiltersValue, type UsageSummary } from './api'
import ReportFilters from './ReportFilters.vue'
import RuntimeStatus from './RuntimeStatus.vue'

const dimensions = {employees:'员工',keys:'密钥',departments:'部门',models:'模型',channels:'渠道'}
const sorts = {tokens:'总 Token',cost:'结算金额',requests:'请求数',failed:'失败数',input_tokens:'输入 Token',output_tokens:'输出 Token',avg_ms:'平均耗时'}
const metrics = {requests:'请求',tokens:'Token',cost:'金额',failed:'失败'}
type Dimension=keyof typeof dimensions
type Sort=keyof typeof sorts
type Metric=keyof typeof metrics
const initial=reportParams(location.hash)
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
const metric=ref<Metric>('requests')
const current=ref<number>()
const selected=computed(()=>current.value!=null?data.value?.trend[current.value]:undefined)
const max=computed(()=>Math.max(0,...(data.value?.trend.map(t=>t[metric.value]) || [])))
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
function rate(row:UsageSummary){
  const n=row.success+row.failed
  if(!n)return '—'
  const percent=row.success/n*100
  if(percent>99.9 && percent<100)return '>99.9%'
  if(percent>0 && percent<0.1)return '<0.1%'
  return Number(percent.toFixed(1))+'%'
}
function logs(where:ReportFiltersValue={}){
  const query={...active.value,...where}
  // A click on the failure count must preserve a narrower error filter.
  if(where.status==='error' && ['limited','server_error'].includes(active.value.status)) query.status=active.value.status
  return '#logs?'+new URLSearchParams(query)
}
function label(t:Daily){
  if(metric.value==='requests') return '成功 '+int(t.success)+' · 失败 '+int(t.failed)+' · 处理中 '+int(t.pending)
  if(metric.value==='tokens') return '输入 '+int(t.input_tokens)+' · 输出 '+int(t.output_tokens)
  return metric.value==='cost'?usd(t.cost):int(t.failed)+' 次失败'
}
function slice(n:number) {return {height:(max.value?n/max.value*96:0)+'%',minHeight:n?'2px':'0'}}
function tick(i:number){
  const n=data.value?.trend.length||0
  return i===0 || i===n-1 || i%Math.ceil(n/8)===0 && n-i>Math.ceil(n/16)
}
function selectDay(t:Daily){
  if(!data.value?.hourly && !busy.value) apply({...active.value,from:t.date,to:t.date})
}
let seq=0
async function load(p=1){
  const request=++seq
  busy.value=true
  failed.value=false
  current.value=undefined
  try{
    const params=new URLSearchParams({...active.value,dimension:dimension.value,sort:sort.value})
    const d=await api<Dashboard>('/dashboard?'+params+'&size='+size+'&page='+p)
    if(request!==seq)return
    if(p>1 && !d.ranking.length) return void load(1)
    data.value=d
    page.value=p
    if(p>1)params.set('page',String(p))
    saveReportView('dashboard',params)
  }catch{if(request===seq)failed.value=true}
  finally{if(request===seq)busy.value=false}
}
function apply(value:ReportFiltersValue){
  active.value={...value}
  data.value=undefined
  void load()
}
function changeDim(id:Dimension) {
  if(dimension.value===id)return
  dimension.value=id
  void load()
}
watch(reload,()=>void load(page.value),{immediate:true})
onBeforeUnmount(()=>{seq++})
</script>
<template>
  <div class="page-head">
    <div><h1>数据看板</h1><p>按请求开始时间统计 · 上海时区 · 费用以美元计</p></div>
    <a class="btn primary" :href="logs()"><ScrollText/>查看明细</a>
  </div>
  <div class="stack">
    <RuntimeStatus compact/>
    <a :href="'#'+next.link" v-if="next" class="guide">
      <span class="step">{{next.step}} / 3</span>
      <div><strong>{{next.title}}</strong><p>{{next.hint}}</p></div>
      <span class="link">前往配置 <ChevronRight/></span>
    </a>
    <ReportFilters dashboard :value="active" :loading="busy" @apply="apply"/>
    <div v-if="failed" class="panel empty"><strong>读取统计失败</strong><button class="btn" @click="load()">重试</button></div>
    <div v-else-if="!data || !summary" class="panel empty">正在统计用量…</div>
    <template v-else>
      <div class="stats">
        <div class="panel stat">
          <div><span class="tile teal"><Wallet :size="18"/></span>员工结算金额</div>
          <strong>{{usd(summary.cost)}}</strong>
          <small>其中估算 {{usd(summary.estimated_cost)}}</small>
        </div>
        <div class="panel stat">
          <div><span class="tile blue"><Activity :size="18"/></span>总请求</div>
          <strong>{{int(summary.requests)}}</strong>
          <small>成功 {{ int(summary.success) }}　失败 {{int(summary.failed)}}</small>
        </div>
        <div class="panel stat">
          <div><span class="tile purple"><Boxes :size="18"/></span>总 Token</div>
          <strong>{{int(summary.tokens)}}</strong>
          <small>输入 {{int(summary.input_tokens)}}　输出 {{int(summary.output_tokens)}}</small>
        </div>
        <div class="panel stat" title="成功率与平均耗时均不含处理中的请求">
          <div><span class="tile orange"><CheckCheck :size="18"/></span>请求成功率</div>
          <strong>{{rate(summary)}}</strong>
          <small>平均耗时 {{summary.success+summary.failed?summary.avg_ms.toLocaleString('zh-CN')+' ms':'—'}}</small>
        </div>
      </div>
      <a v-if="summary.review" class="notice audit" :href="logs({review:active.review || 'all'})">
        <strong>{{int(summary.review)}} 笔费用需核对</strong>
        <span v-if="summary.overage_cost">超出员工额度的 {{usd(summary.overage_cost)}} 已单独记录，未计入结算。</span>
        <span v-else>部分调用中断或上游报错，请核对服务商账单。</span>
        <b>查看明细 →</b>
      </a>
      <div class="dash-grid">
        <section class="panel pad">
          <div class="panel-head">
            <h2>{{data.hourly?'每小时':'每日'}}用量</h2>
            <div class="segments"><button v-for="(name,id) in metrics" :key="id" :class="{active:id===metric}" :aria-pressed="metric===id" @click="metric=id">{{name}}</button></div>
          </div>
          <div class="trend-note">
            <template v-if="selected"><b>{{selected.date}}</b>{{label(selected)}}</template>
            <template v-else>
              <span>{{active.from}}{{!data.hourly?' 至 '+active.to:''}}</span>
              <template v-if="metric==='requests'"><i/>成功<i class="red"/>失败<i v-if="summary.pending" class="gold"/>{{summary.pending?'处理中':''}}</template>
              <template v-if="metric==='tokens'"><i/>输入<i class="blue"/>输出</template>
              <span v-if="!data.hourly && max" class="help">点击日期查看小时分布</span>
            </template>
          </div>
          <div v-if="max" class="trend" :class="{wide:data.trend.length>50}">
            <button type="button" v-for="(t,i) in data.trend" :key="t.date" class="day" :class="{selected:current===i, hourly:data.hourly}"
              :aria-label="t.date+' '+label(t)" :title="t.date+' '+label(t)" @click="selectDay(t)"
              @focus="current=i" @blur="current=undefined" @mouseenter="current=i" @mouseleave="current=undefined">
              <div v-if="metric==='requests'" class="bar" :style="slice(t.requests)">
                <i class="gold" v-if="t.pending" :style="{flex:t.pending}"/><i class="red" v-if="t.failed" :style="{flex:t.failed}"/><i v-if="t.success" :style="{flex:t.success}"/>
              </div>
              <div v-else-if="metric==='tokens'" class="bar" :style="slice(t.tokens)">
                <i class="blue" v-if="t.output_tokens" :style="{flex:t.output_tokens}"/><i v-if="t.input_tokens" :style="{flex:t.input_tokens}"/>
              </div>
              <div v-else class="bar" :style="slice(t[metric])"><i :class="{red:metric==='failed'}"/></div>
              <span v-if="tick(i)">{{data.hourly?t.date.slice(11,13)+'时':t.date.slice(5).replace('-','/')}}</span>
            </button>
          </div>
          <div v-else class="empty chart-empty">
            <ChartColumn/><strong>{{summary.requests && metric==='cost'?'当前结算金额为 $0':summary.requests && metric==='failed'?'该时段没有失败请求':'暂无'+metrics[metric]+'数据'}}</strong>
            <p v-if="metric==='cost' && summary.tokens">可切换到 Token 查看用量，零单价模型不产生网关费用。</p>
          </div>
        </section>
        <section class="panel review">
          <h2>请求明细</h2>
          <a :href="summary.failed?logs({status:'error'}):undefined">失败请求<b :class="{danger:summary.failed}">{{int(summary.failed)}}</b><ChevronRight/></a>
          <a :href="summary.limited?logs({status:'limited'}):undefined">限流或额度不足 · 429<b>{{int(summary.limited)}}</b><ChevronRight/></a>
          <a :href="summary.server_error?logs({status:'server_error'}):undefined">服务错误 · 5xx<b>{{int(summary.server_error)}}</b><ChevronRight/></a>
          <a :href="summary.estimated?logs({estimated:'true'}):undefined">含估算的请求<b>{{int(summary.estimated)}}</b><ChevronRight/></a>
          <a :href="summary.pending?logs({status:'pending'}):undefined">处理中<b>{{int(summary.pending)}}</b><ChevronRight/></a>
          <small>已预留 {{usd(summary.held_cost)}}，未计入结算。</small>
        </section>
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
        <div class="table-wrap" :class="{loading:busy}">
          <table>
            <thead><tr><th>{{dimensions[dimension]}}</th><th>请求</th><th>失败</th><th>成功率</th><th>输入 / 输出</th><th>总 Token</th><th>平均耗时</th><th>结算金额</th><th>操作</th></tr></thead>
            <tbody>
              <tr v-for="(r,i) in data.ranking" :key="r.name+i">
                <td><div><span class="position">{{(page-1)*size+i+1}}</span><strong>{{r.name}}</strong></div></td>
                <td>{{int(r.requests)}}</td><td :class="{danger:r.failed}">{{int(r.failed)}}</td><td>{{rate(r)}}</td>
                <td>{{int(r.input_tokens)}} / {{int(r.output_tokens)}}</td>
                <td>{{int(r.tokens)}}</td><td>{{r.success+r.failed?r.avg_ms.toLocaleString('zh-CN')+' ms':'—'}}</td>
                <td :title="'含估算 '+usd(r.estimated_cost)">{{r.estimated?'≈ ':''}}{{usd(r.cost)}}<small v-if="r.overage_cost" class="danger">超额未扣 {{usd(r.overage_cost)}}</small></td>
                <td><a class="link" :href="logs(r.filter)">明细<ArrowUpRight/></a></td>
              </tr>
            </tbody>
          </table>
        </div>
        <p class="empty" v-if="!data.ranking.length">所选条件下没有调用记录</p>
        <div class="pagination" v-else>
          <p>共 {{int(data.group_total)}} 项 · 成功率不含处理中请求，≈ 表示含估算。</p>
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
.stats{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:16px}
.stat{padding:18px 22px}.stat>div{color:var(--soft);display:flex;gap:10px;align-items:center}
.stat strong{display:block;font-size:clamp(22px,1.8vw,30px);margin-top:12px;letter-spacing:-.7px;font-variant-numeric:tabular-nums;overflow-wrap:anywhere}
.tile{border-radius:9px;display:grid;place-items:center;width:34px;height:34px}
.teal{background:#e1f6ef;color:#008771}.blue{background:#e6effc;color:#4174cb}.orange{background:#fff0dd;color:#bd710d}.purple{background:#f0ebff;color:#7a58c3}
.dash-grid{display:grid;grid-template-columns:2.1fr 1fr;gap:18px}
.panel-head{display:flex;align-items:center;justify-content:space-between;gap:12px;flex-wrap:wrap;min-height:36px}
.segments{display:flex;border-radius:8px;background:#f2f4f6;padding:3px;gap:2px}.segments button{color:var(--muted);font-size:13px;min-width:52px;padding:6px 10px;border-radius:6px;line-height:1.35}.segments button.active{background:white;color:var(--primary);box-shadow:0 1px 3px #162c3917;font-weight:600}
.stat small{margin-top:6px;overflow-wrap:anywhere}
.dash-grid{grid-template-columns:minmax(0,2.2fr) minmax(260px,1fr)}
.segments{flex-wrap:wrap}
.review{padding:20px 22px}
.review h2{margin-bottom:11px}
.review a,.resources,.resources a{display:flex;align-items:center;gap:8px}
.review a{font-size:13px;padding:10px 0;color:var(--soft);border-bottom:1px solid #edf1f4}
.review a:not([href]){color:var(--muted)}
.review a[href]:hover,.resources a:hover{color:var(--primary)}
.review a b{margin-left:auto;font-variant-numeric:tabular-nums}
.review svg{width:14px;height:14px;color:var(--muted)}
.review small{margin-top:10px}
.trend-note{display:flex;align-items:center;flex-wrap:wrap;gap:6px;font-size:12px;font-variant-numeric:tabular-nums;color:var(--muted);margin:14px 0 12px;min-height:22px}
.trend-note i{display:block;height:8px;width:8px;flex:none;border-radius:3px;margin-left:6px}
.trend-note .help{margin-left:auto}
i{background:#31a992;flex:1}
i.red{background:#e37964}
i.gold{background:#eabe54}
i.blue{background:#617fc7}
.trend{height:157px;margin:0 14px 23px;background:repeating-linear-gradient(#e9eef0 0 1px,transparent 1px 25%);display:flex;border-bottom:1px solid var(--border)}
.day{position:relative;height:100%;flex:1;min-width:0;display:grid;place-items:end center}
.day.hourly{cursor:default}
.day.selected{background:#ddf1ec99}
.bar{display:flex;flex-direction:column;width:62%;max-width:32px;border-radius:4px 4px 0 0;overflow:hidden}
.bar i{min-height:1px}
.wide .bar{width:89%;border-radius:0}
.day span{position:absolute;bottom:-23px;font-size:11px;color:var(--muted);white-space:nowrap}
.chart-empty{min-height:170px;padding:10px}
.rank .panel-head{padding:16px 22px}
.rank .panel-head select{width:auto;font-size:13px;height:34px;margin-left:auto}
.rank .empty{min-height:100px}
.loading{opacity:.5}
.rank th,.rank td{padding-inline:11px;text-align:right}
.rank th:first-child,.rank td:first-child{padding-left:22px;text-align:left}
.rank th:last-child,.rank td:last-child{padding-right:22px}
.rank td:first-child div{display:flex;align-items:center;gap:9px;white-space:normal;min-width:118px;max-width:250px;overflow-wrap:anywhere}
.rank td strong{font-size:13px}
.rank td a{justify-content:flex-end}
.position{font-weight:600;font-size:12px;min-width:22px;text-align:center;background:#eff3f6;padding:3px 5px;border-radius:6px}
tr:nth-child(-n+3) .position{background:#dff4ed;color:var(--primary)}
.resources{padding:18px 22px;justify-content:space-between;gap:13px;flex-wrap:wrap;font-size:13px;color:var(--soft)}
.resources b{color:var(--ink)}
@media(max-width:1230px){.stat{padding:16px}}
@media(max-width:1060px){.dash-grid{grid-template-columns:1fr}.stats{grid-template-columns:1fr 1fr}.review{display:grid;grid-template-columns:1fr 1fr;gap:0 20px}.review h2{grid-column:1/-1}}
@media(max-width:600px){.guide{flex-wrap:wrap;padding:16px}.guide .link{margin-left:0}.stat{padding:12px}.stats{gap:10px}.rank .panel-head{padding:16px}.tile{width:27px;height:27px}.day span{font-size:9px}.segments button{min-width:44px;padding:6px 8px}.review{display:block}.rank .panel-head select{margin-left:0}.help{display:none}}
</style>
