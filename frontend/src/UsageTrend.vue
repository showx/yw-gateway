<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { ArrowLeft, ChartColumn } from 'lucide-vue-next'
import { int, usd, when, type Daily, type UsageSummary } from './api'
import { metrics, trendPath, trendPoints, trendScale, type TrendMetric } from './trendMath'
import { formatSeconds } from './duration'

export type { TrendMetric } from './trendMath'
const metric = defineModel<TrendMetric>({ required:true })
const props = defineProps<{
  trend:Daily[]
  previousTrend?:Daily[]
  previousAligned?:boolean
  asOf?:string
  hourly:boolean
  summary:UsageSummary
  canReturn:boolean
  busy:boolean
}>()
const emit = defineEmits<{ select:[day:Daily]; back:[] }>()

const compare = defineModel<boolean>('compare',{default:true})
const hasPrevious = computed(() => props.previousTrend?.length === props.trend.length &&
  props.previousTrend.some(t => t.requests))
const comparing = computed(() => compare.value && hasPrevious.value)
const line = computed(() => metric.value==='rate' || metric.value==='avg_ms')
const label = computed(() => ({
  requests:'总请求', tokens:'总 Token', cost:'结算金额', failed:'失败请求', rate:'成功率', avg_ms:'平均耗时'
})[metric.value])

type Series = { key:'success'|'failed'|'pending'|'input_tokens'|'output_tokens'|'cost'; name:string; color:string }
const series = computed<Series[]>(() => {
  switch (metric.value) {
    case 'requests': {
      const parts:Series[] = [
        {key:'success', name:'成功', color:'#179f89'},
        {key:'failed', name:'失败', color:'#e76f5a'}
      ]
      if (props.summary.pending) parts.push({key:'pending', name:'处理中', color:'#e7ac40'})
      return parts
    }
    case 'tokens': return [
      {key:'input_tokens', name:'输入', color:'#179f89'},
      {key:'output_tokens', name:'输出', color:'#6787d9'}
    ]
    case 'cost': return [{key:'cost', name:'结算金额', color:'#179f89'}]
    case 'failed': return [{key:'failed', name:'失败请求', color:'#e76f5a'}]
    default: return []
  }
})

function format(value:number|null) {
  if (value===null) return '—'
  switch (metric.value) {
    case 'cost': return usd(value)
    case 'avg_ms': return formatSeconds(value)
    case 'rate':
      if (value>99.9 && value<100) return '>99.9%'
      if (value>0 && value<.1) return '<0.1%'
      return Number(value.toFixed(1))+'%'
    default: return int(value)
  }
}
function axisLabel(n:number) {
  if (metric.value==='rate') return n+'%'
  if (metric.value==='avg_ms') return formatSeconds(n)
  const [unit, suffix] = n>=1e9 ? [1e9,'B'] : n>=1e6 ? [1e6,'M'] : n>=1e3 ? [1e3,'K'] : [1,'']
  const digits = (n/unit).toLocaleString('en-US',{maximumSignificantDigits:4})
  return (metric.value==='cost'?'$':'')+digits+suffix
}

const samples = computed(() => trendPoints(props.trend,comparing.value ? props.previousTrend : undefined,
  metric.value,props.asOf || when(new Date().toISOString()).slice(0,16)))
const values = computed(() => samples.value.flatMap(t=>[t.current,t.previous]))
const hasData = computed(() => values.value.some(v => v!==null && (line.value || v>0)))
const noData = computed(() => {
  if (props.summary.requests && metric.value==='cost') return '本期结算金额为 $0'
  if (props.summary.requests && metric.value==='failed') return '本期没有失败请求'
  if (line.value) return '暂无已完成请求'
  return '暂无'+metrics[metric.value]+'数据'
})
const scale = computed(() => trendScale(metric.value,values.value))
const axis = computed(() => {
  const {base,top,count} = scale.value
  return Array.from({length:count+1}, (_,i) => ({
    bottom:100*i/count+'%', label:axisLabel(Number((base+(top-base)*i/count).toPrecision(10)))
  }))
})
function height(value:number|null) {
  if (value===null) return null
  const {base,top} = scale.value
  return (value-base)*100/(top-base)
}
const points = computed(() => samples.value.map(p => {
  const detail = [p.row.date, label.value+' '+format(p.current)]
  if (series.value.length>1) for (const s of series.value) detail.push(s.name+' '+int(p.row[s.key]))
  if (p.old) detail.push('上期 '+p.old.date+' '+format(p.previous))
  return {...p, y:height(p.current), priorY:height(p.previous), detail:detail.join('，')}
}))
const currentPath = computed(() => trendPath(points.value.map(p=>p.y)))
const previousPath = computed(() => trendPath(points.value.map(p=>p.priorY)))
const highlight = computed(() => {
  const lowest = metric.value==='rate'
  let best: {date:string; value:number} | undefined
  for (const {row,current} of samples.value) {
    if (current===null || !line.value && current===0) continue
    if (!best || (lowest ? current<best.value : current>best.value)) best = {date:row.date,value:current}
  }
  if (!best) return
  return {title:lowest?'本期最低':'本期峰值', date:props.hourly ? best.date.slice(11) : best.date.slice(5).replace('-','/'),
    value:format(best.value)}
})

const plot = ref<HTMLDivElement>()
const viewport = ref<HTMLDivElement>()
const width = ref(0)
const plotHeight = ref(0)
const scroll = ref(0)
const current = ref<number>()
const focusIndex = ref(0)
const touch = ref(false)
const plotWidth = computed(() => Math.max(width.value,props.trend.length*7))
const cursorX = computed(() => ((current.value??0)+.5)*plotWidth.value/props.trend.length-scroll.value)
const selected = computed(() => {
  if (current.value===undefined || cursorX.value<0 || cursorX.value>width.value) return
  return points.value[current.value]
})
const tipStyle = computed(() => {
  const x = cursorX.value
  const tipWidth = Math.min(width.value,218)
  const left = x+tipWidth+14<=width.value ? x+12 : Math.max(0,x-tipWidth-12)
  return { width:tipWidth+'px',left:left+'px' }
})
const ticks = computed(() => {
  const n = props.trend.length
  const space = props.hourly ? 40 : 54
  const slots = Math.max(2,Math.floor(plotWidth.value/space))
  const step = Math.ceil(n/slots)
  const last = n - 1
  return props.trend.map((t,i) => {
    if (i!==last && (i%step || i>0 && (last-i)*plotWidth.value/n<space)) return ''
    return props.hourly ? t.date.slice(11,13)+'时' : t.date.slice(5).replace('-','/')
  })
})
function select(i:number) {
  current.value=i
  focusIndex.value=i
  if (!touch.value && !props.hourly && !props.busy) emit('select',props.trend[i])
}
function move(event:KeyboardEvent,i:number) {
  if (event.key==='Escape') {current.value=undefined;return}
  const last = points.value.filter(p=>!p.future).length - 1
  const target = { ArrowRight:Math.min(i+1,last), ArrowLeft:Math.max(i-1,0), Home:0, End:last }[event.key]
  if (target===undefined) return
  event.preventDefault()
  focusIndex.value=target
  viewport.value?.querySelectorAll('button')[target]?.focus()
}
let observer:ResizeObserver
onMounted(() => {
  // The viewport loses height to the scrollbar on long date ranges.
  // Size the bars against the fixed grid so the zero line stays aligned.
  observer = new ResizeObserver(([entry]) => {
    width.value=entry.contentRect.width
    plotHeight.value=entry.contentRect.height
  })
  if (plot.value) observer.observe(plot.value)
})
onBeforeUnmount(() => observer.disconnect())
watch([metric,comparing,()=>props.trend],() => { current.value=undefined })
</script>
<template>
  <section class="panel trend-card">
    <header>
      <h2>{{hourly?'每小时':'每日'}}趋势</h2>
      <div class="modes" role="group" aria-label="趋势指标">
        <button v-for="(name,id) in metrics" :key="id" :aria-pressed="metric===id" @click="metric=id">{{name}}</button>
      </div>
      <div class="legend">
        <span v-for="s in series" :key="s.key"><i :style="{background:s.color}"/>{{s.name}}</span>
        <template v-if="line">
          <span><i class="solid"/>{{label}}</span>
          <span class="hint-text">仅含已完成请求</span>
        </template>
      </div>
      <label v-if="hasPrevious" class="compare">
        <input type="checkbox" v-model="compare"/>
        <i class="dashed"/>对比上期
      </label>
      <span v-else-if="previousTrend" class="hint-text">上期无调用</span>
    </header>
    <div v-show="hasData" class="chart">
      <div class="axis" aria-hidden="true">
        <span v-for="tick in axis" :key="tick.label" :style="{bottom:tick.bottom}">{{tick.label}}</span>
      </div>
      <div ref="plot" class="plot">
        <div v-for="tick in axis" :key="tick.label" class="grid-line" :style="{bottom:tick.bottom}"></div>
        <div ref="viewport" class="viewport" @scroll="scroll=viewport?.scrollLeft||0">
          <div class="bars" :class="{dense:trend.length>48}" :style="{minWidth:plotWidth+'px',height:plotHeight+'px'}"
               @pointerleave="!touch && (current=undefined)">
            <svg v-if="line || comparing" viewBox="0 0 100 100" preserveAspectRatio="none" aria-hidden="true">
              <path v-if="comparing && !line" class="prior halo" :d="previousPath"/>
              <path v-if="comparing" class="prior" :d="previousPath"/>
              <path v-if="line" :d="currentPath"/>
            </svg>
            <button v-for="(p,i) in points" :key="p.row.date" class="day"
                    :class="{selected:current===i,hourly}" :disabled="p.future"
                    :aria-label="p.future?p.row.date+' 尚未开始':p.detail" :tabindex="i===focusIndex?0:-1"
                    @pointerenter="e=>{touch=e.pointerType==='touch';if(!touch)current=p.future?undefined:i}"
                    @focus="current=i;focusIndex=i" @blur="!touch && (current=undefined)"
                    @keydown="touch=false;move($event,i)" @click="select(i)">
              <span v-if="!line && p.y" class="bar" :style="{height:p.y+'%'}">
                <template v-for="s in series" :key="s.key">
                  <i v-if="p.row[s.key]" :style="{flex:p.row[s.key],background:s.color}"/>
                </template>
              </span>
              <i v-if="p.priorY!==null" class="dot prior" :style="{bottom:p.priorY+'%'}"/>
              <i v-if="line && p.y!==null" class="dot" :style="{bottom:p.y+'%'}"/>
              <span v-if="ticks[i]" class="tick">{{ticks[i]}}</span>
            </button>
          </div>
        </div>
        <div v-if="selected" class="tip" :class="{touch}" :style="tipStyle">
          <b>{{selected.row.date}}</b><span v-if="selected.partial"> · 截至 {{asOf?.slice(11,16)||'当前'}}</span>
          <div>{{label}}<strong>{{format(selected.current)}}</strong></div>
          <template v-if="series.length>1">
            <div v-for="s in series" :key="s.key">
              <i :style="{background:s.color}"/>{{s.name}}<strong>{{int(selected.row[s.key])}}</strong>
            </div>
          </template>
          <div v-if="line">已完成<strong>{{int(selected.row.success+selected.row.failed)}} 次</strong></div>
          <div v-if="metric==='cost' && selected.row.estimated_cost">历史估算<strong>{{usd(selected.row.estimated_cost)}}</strong></div>
          <div v-if="selected.old" class="prior-tip">
            <span>上期 {{selected.old.date.slice(5).replace('-','/')}}{{selected.partial && previousAligned?' 同时段':''}}</span>
            <strong>{{format(selected.previous)}}</strong>
          </div>
          <div v-if="touch" class="tip-actions">
            <button v-if="!hourly" class="link" :disabled="busy" @click="emit('select',selected.row)">查看小时分布</button>
            <button class="link" @click="current=undefined">关闭</button>
          </div>
        </div>
      </div>
    </div>
    <div v-if="!hasData" class="empty">
      <ChartColumn/><strong>{{noData}}</strong>
      <p v-if="metric==='cost' && summary.tokens">可切换到 Token 查看用量，零单价模型不产生网关费用。</p>
    </div>
    <footer v-if="hasData || canReturn">
      <span v-if="highlight">{{highlight.title}} <b>{{highlight.value}}</b> · {{highlight.date}}</span>
      <span v-else-if="hasData">{{noData}}</span>
      <button v-if="canReturn" class="link" :disabled="busy" @click="emit('back')"><ArrowLeft/>返回原日期范围</button>
      <span v-else-if="hourly && trend.length">{{trend[0].date.slice(0,10)}}</span>
      <span v-else>选择日期查看小时分布</span>
    </footer>
  </section>
</template>
<style scoped>
.trend-card{
  --current:#087f70;--prior:#697ba0;
  display:flex;flex-direction:column;container-type:inline-size;
  padding:18px 22px 14px;font-variant-numeric:tabular-nums
}
header{
  display:grid;grid-template-columns:auto 1fr auto;align-items:center;gap:12px;
  font-size:12px;color:var(--soft);margin-bottom:22px
}
h2{color:var(--ink)}
.modes,.legend,.legend span,.compare,.tip div,footer{display:flex;align-items:center}
.modes{grid-column:2/-1;justify-self:end;padding:3px;gap:2px;background:#f2f5f6;border-radius:8px}
.modes button{font-size:13px;border-radius:6px;padding:6px 10px;line-height:1.35;white-space:nowrap}
.modes button:hover{color:var(--primary)}
.modes button[aria-pressed=true]{color:var(--primary);background:#fff;box-shadow:0 1px 3px #162c3917;font-weight:600}
.legend{grid-column:1/3;gap:6px 15px;flex-wrap:wrap;min-height:20px}
.legend span,.compare,.tip div{gap:6px}
.legend i,.tip i{width:9px;height:9px;flex:none;border-radius:3px}
.legend .solid,.dashed{width:17px;height:0;border-top:2px solid var(--current);border-radius:0}
.dashed{border-top:2px dashed var(--prior)}
.compare{cursor:pointer;min-height:20px}
.compare input{margin:0}
.hint-text{color:var(--muted)}
.chart{display:flex;flex:1;font-size:11px;color:var(--muted)}
.axis,.plot{position:relative;margin-bottom:36px}
.axis{display:grid;justify-items:end;padding-right:10px}
.axis span{position:relative;grid-area:1/1;align-self:end;transform:translateY(50%);white-space:nowrap}
.plot{flex:1;min-width:0;min-height:176px}
.grid-line{position:absolute;width:100%;border-top:1px dashed #e3eaed}
.grid-line:first-child{border-top-style:solid}
.viewport{position:absolute;inset:-5px 0 -36px;overflow-x:auto;overflow-y:hidden;scrollbar-width:thin}
.bars{position:relative;display:flex;top:5px}
.bars svg{position:absolute;inset:0;width:100%;height:100%;overflow:visible;pointer-events:none;z-index:1}
path{fill:none;stroke:var(--current);stroke-width:2.2px;stroke-linejoin:round;vector-effect:non-scaling-stroke}
path.prior{stroke:var(--prior);stroke-width:1.8px;stroke-dasharray:5 4}
path.halo{stroke:#ffffffc9;stroke-width:3.8px}
.day{display:flex;position:relative;align-items:flex-end;justify-content:center;min-width:0;flex:1}
.day.hourly,.day:disabled{cursor:default}
.day:disabled{background:repeating-linear-gradient(-45deg,#f0f3f7 0 2px,transparent 2px 6px)}
.day:focus-visible{outline-offset:-2px}
.day.selected{background:#10837010}
.bar{display:flex;flex-direction:column-reverse;overflow:hidden;width:63%;max-width:44px;min-height:2px;border-radius:4px 4px 0 0}
.dense .bar{width:83%;border-radius:1px 1px 0 0}
.bar i{min-height:1px}
.dot{
  position:absolute;z-index:2;pointer-events:none;transform:translateY(50%);
  width:7px;height:7px;border-radius:50%;border:1.8px solid var(--current);background:white
}
.dot.prior{border-color:var(--prior);width:6px;height:6px}
.dense .day:not(.selected) .dot{height:4px;width:4px}
.day.selected .dot{box-shadow:0 0 0 3px #26665620}
.tick{position:absolute;top:calc(100% + 9px);white-space:nowrap;pointer-events:none}
.day:first-of-type .tick{left:max(0px,50% - 15px)}
.day:last-of-type .tick{right:max(0px,50% - 15px)}
.tip{
  position:absolute;top:0;pointer-events:none;z-index:3;background:#fff;border:1px solid var(--border);
  border-radius:9px;box-shadow:0 4px 20px #18343a24;padding:11px 13px;font-size:12px;color:var(--soft)
}
.tip.touch{pointer-events:auto}
.tip b,.tip strong{color:var(--ink)}
.tip div{margin-top:6px;flex-wrap:wrap}
.tip strong,.tip-actions button:last-child{margin-left:auto;overflow-wrap:anywhere}
.prior-tip{border-top:1px solid var(--border);padding-top:6px;color:var(--prior)}
footer{min-height:24px;justify-content:space-between;gap:5px 10px;flex-wrap:wrap;color:var(--muted);font-size:12px}
footer b{font-weight:600;color:var(--ink)}
footer .link{margin-left:auto;min-height:24px;font-size:12px}
.empty{flex:1;min-height:236px;padding:12px}
@media(min-width:1061px) and (max-height:760px){
  .trend-card{padding-block:14px 8px}
  header{gap:7px;margin-bottom:18px}
  .plot{min-height:145px}
  .empty{min-height:205px}
}
@container(max-width:460px){
  header{grid-template-columns:1fr auto;gap:9px}
  header>.hint-text,.compare{grid-column:2;grid-row:1}
  .modes,.legend{grid-column:1/-1;width:100%}
  .modes button{flex:1;padding-inline:3px}
  .legend{gap:6px 12px}
  .bar{border-radius:2px 2px 0 0}
  .plot{min-height:201px}
  .tip{padding:9px 10px}
}
@media(max-width:600px){.trend-card{padding:16px 14px 10px}}
</style>
