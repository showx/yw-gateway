<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { ChartColumn } from 'lucide-vue-next'
import { int, usd, type Daily, type UsageSummary } from './api'

const metrics = { requests:'请求', tokens:'Token', cost:'金额', failed:'失败' }
export type TrendMetric = keyof typeof metrics
const metric = defineModel<TrendMetric>({ required:true })
const props = defineProps<{
  trend:Daily[]
  hourly:boolean
  summary:UsageSummary
  canReturn:boolean
  busy:boolean
}>()
const emit = defineEmits<{ select:[day:Daily]; back:[] }>()

type Series = { key:'success'|'failed'|'pending'|'input_tokens'|'output_tokens'|'cost'; name:string; color:string }
const series = computed<Series[]>(() => {
  switch (metric.value) {
    case 'requests': {
      const parts:Series[] = [
        {key:'success', name:'成功', color:'#1ca28c'},
        {key:'failed', name:'失败', color:'#e36a59'}
      ]
      if (props.summary.pending) parts.push({key:'pending', name:'处理中', color:'#ecb349'})
      return parts
    }
    case 'tokens': return [
      {key:'input_tokens', name:'输入', color:'#1ca28c'},
      {key:'output_tokens', name:'输出', color:'#6186d9'}
    ]
    case 'cost': return [{key:'cost', name:'结算金额', color:'#1ca28c'}]
    case 'failed': return [{key:'failed', name:'失败请求', color:'#e36a59'}]
  }
})
const max = computed(() => Math.max(0, ...props.trend.map(t=>t[metric.value])))
// Pick readable steps while keeping discrete request and token counts integral.
const scale = computed(() => {
  if (!max.value) return { top:1, labels:[] }
  const raw = max.value / 4
  const magnitude = 10 ** Math.floor(Math.log10(raw))
  const step = [1, 1.5, 2, 2.5, 3, 4, 5, 6, 8, 10].map(n=>n*magnitude)
    .find(n=>n >= raw && (metric.value==='cost' || Number.isInteger(n))) ?? 1
  const count = Math.ceil(Number((max.value/step).toPrecision(12)))
  const labels = Array.from({length:count+1}, (_,i) => {
    const value = Number((step*i).toPrecision(10))
    const [unit, suffix] = value>=1e9 ? [1e9,'B'] : value>=1e6 ? [1e6,'M'] : value>=1e3 ? [1e3,'K'] : [1,'']
    const digits = (value / unit).toLocaleString('en-US',{maximumSignificantDigits:4})
    return { bottom:100*i/count+'%', label:(metric.value==='cost'?'$':'')+digits+suffix }
  })
  return { top:step*count, labels }
})
const noData = computed(() => {
  if (props.summary.requests && metric.value==='cost') return '当前结算金额为 $0'
  if (props.summary.requests && metric.value==='failed') return '该时段没有失败请求'
  return '暂无'+metrics[metric.value]+'数据'
})

const viewport = ref<HTMLDivElement>()
const width = ref(0)
const scroll = ref(0)
const current = ref<number>()
const focusIndex = ref(0)
const touch = ref(false)
const plotWidth = computed(() => Math.max(width.value,props.trend.length*5))
const cursorX = computed(() => ((current.value??0)+.5)*plotWidth.value/props.trend.length-scroll.value)
const selected = computed(() => {
  if (current.value===undefined || cursorX.value<0 || cursorX.value>width.value) return
  return props.trend[current.value]
})
const tipStyle = computed(() => {
  const x = cursorX.value
  const tipWidth = Math.min(width.value,196)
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
const details = computed(() => props.trend.map(t => {
  const value = metric.value==='cost' ? usd(t.cost) : int(t[metric.value])
  const parts = series.value.length>1 ? series.value.map(s=>s.name+' '+int(t[s.key])) : []
  return [t.date, metrics[metric.value]+' '+value,...parts].join('，')
}))
function select(i:number) {
  current.value=i
  focusIndex.value=i
  if (!touch.value && !props.hourly) emit('select',props.trend[i])
}
function move(event:KeyboardEvent,i:number) {
  if (event.key==='Escape') {current.value=undefined;return}
  const last = props.trend.length-1
  const target = { ArrowRight:Math.min(i+1,last), ArrowLeft:Math.max(i-1,0), Home:0, End:last }[event.key]
  if (target===undefined) return
  event.preventDefault()
  focusIndex.value=target
  viewport.value?.querySelectorAll('button')[target]?.focus()
}
let observer:ResizeObserver
onMounted(() => {
  observer = new ResizeObserver(([entry]) => {width.value=entry.contentRect.width})
  if (viewport.value) observer.observe(viewport.value)
})
onBeforeUnmount(() => observer.disconnect())
watch(metric,() => { current.value=undefined })
</script>
<template>
  <section class="panel trend-card">
    <header>
      <h2>{{hourly?'每小时':'每日'}}用量</h2>
      <div class="modes" role="group" aria-label="趋势指标">
        <button v-for="(name,id) in metrics" :key="id" :aria-pressed="metric===id" @click="metric=id">{{name}}</button>
      </div>
    </header>
    <div class="legend">
      <span v-for="s in series" :key="s.key"><i :style="{background:s.color}"/>{{s.name}}</span>
      <button v-if="canReturn" class="link" :disabled="busy" @click="emit('back')">返回原日期范围</button>
      <span v-else-if="hourly && trend.length" class="hint">{{trend[0].date.slice(0,10)}}</span>
      <span v-else-if="max" class="hint">选择日期查看小时分布</span>
    </div>
    <div v-show="max" class="chart">
      <div class="axis" aria-hidden="true">
        <span v-for="tick in scale.labels" :key="tick.label" :style="{bottom:tick.bottom}">{{tick.label}}</span>
      </div>
      <div class="plot">
        <div v-for="tick in scale.labels" :key="tick.label" class="grid-line" :style="{bottom:tick.bottom}"></div>
        <div ref="viewport" class="viewport" @scroll="scroll=viewport?.scrollLeft||0">
          <div class="bars" :class="{dense:trend.length>48}" :style="{minWidth:plotWidth+'px'}"
               @pointerleave="!touch && (current=undefined)">
            <button v-for="(t,i) in trend" :key="t.date" class="day"
                    :class="{selected:current===i,hourly}" :aria-label="details[i]" :tabindex="i===focusIndex?0:-1"
                    @pointerenter="e=>{touch=e.pointerType==='touch';if(!touch)current=i}"
                    @focus="current=i;focusIndex=i" @blur="!touch && (current=undefined)"
                    @keydown="touch=false;move($event,i)" @click="select(i)">
              <span class="bar" :style="{height:100*t[metric]/scale.top+'%',minHeight:t[metric]?'2px':'0'}">
                <template v-for="s in series" :key="s.key">
                  <i v-if="t[s.key]" :style="{flex:t[s.key],background:s.color}"/>
                </template>
              </span>
              <span v-if="ticks[i]" class="tick">{{ticks[i]}}</span>
            </button>
          </div>
        </div>
        <div v-if="selected" class="tip" :class="{touch}" :style="tipStyle">
          <b>{{selected.date}}</b>
          <div v-if="series.length>1">总{{metric==='tokens'?' Token':'请求'}}<strong>{{int(selected[metric])}}</strong></div>
          <div v-for="s in series" :key="s.key">
            <i :style="{background:s.color}"/>{{s.name}}<strong>{{s.key==='cost'?usd(selected.cost):int(selected[s.key])}}</strong>
          </div>
          <div v-if="metric==='cost' && selected.estimated">其中估算<strong>{{usd(selected.estimated_cost)}}</strong></div>
          <div v-if="touch" class="tip-actions">
            <button v-if="!hourly" class="link" :disabled="busy" @click="emit('select',selected)">查看小时分布</button>
            <button class="link" @click="current=undefined">关闭</button>
          </div>
        </div>
      </div>
    </div>
    <div v-if="!max" class="empty">
      <ChartColumn/><strong>{{noData}}</strong>
      <p v-if="metric==='cost' && summary.tokens">可切换到 Token 查看用量，零单价模型不产生网关费用。</p>
    </div>
  </section>
</template>
<style scoped>
.trend-card{display:flex;flex-direction:column;padding:18px 22px 14px;container-type:inline-size}
header,.modes,.legend,.legend span,.tip div{display:flex;align-items:center}
header,.legend{justify-content:space-between;flex-wrap:wrap;gap:8px}
.modes{padding:3px;gap:2px;background:#f2f5f6;border-radius:8px}
.modes button{font-size:13px;color:var(--soft);border-radius:6px;padding:6px 12px;line-height:1.35}
.modes button[aria-pressed=true]{color:var(--primary);background:#fff;box-shadow:0 1px 3px #162c3917;font-weight:600}
.legend{font-size:12px;color:var(--soft);margin:10px 0 18px;gap:8px 16px;justify-content:flex-start;min-height:18px}
.legend span,.tip div{gap:6px}
.legend i,.tip i{width:9px;height:9px;flex:none;border-radius:3px}
.legend .hint,.legend button{color:var(--muted);margin-left:auto}
.legend button{color:var(--primary);min-height:18px;font-size:12px}
.chart{display:flex;flex:1;font-size:11px;color:var(--muted);font-variant-numeric:tabular-nums}
.axis,.plot{position:relative;margin-bottom:34px}
.axis{display:grid;justify-items:end;padding-right:10px}
.axis span{position:relative;grid-area:1/1;align-self:end;transform:translateY(50%)}
.plot{flex:1;min-width:0;min-height:155px}
.grid-line{position:absolute;width:100%;border-top:1px dashed #e3eaed}
.grid-line:first-child{border-top-style:solid}
.viewport{position:absolute;inset:0 0 -34px;overflow-x:auto;overflow-y:hidden;scrollbar-width:thin}
.bars{display:flex;height:calc(100% - 34px)}
.day{display:flex;position:relative;align-items:flex-end;justify-content:center;min-width:0;flex:1}
.day.hourly{cursor:default}
.day:focus-visible{outline-offset:-2px}
.day.selected{background:#10837010}
.bar{display:flex;flex-direction:column-reverse;overflow:hidden;width:63%;max-width:40px;border-radius:4px 4px 0 0}
.dense .bar{width:85%;border-radius:1px 1px 0 0}
.bar i{min-height:1px}
.tick{position:absolute;top:calc(100% + 9px);white-space:nowrap;pointer-events:none}
.day:first-child .tick{left:max(0px,50% - 15px)}
.day:last-child .tick{right:max(0px,50% - 15px)}
.tip{position:absolute;top:4px;pointer-events:none;background:#fff;border:1px solid var(--border);border-radius:9px;box-shadow:0 4px 20px #18343a24;padding:12px 14px;font-size:12px;color:var(--soft)}
.tip.touch{pointer-events:auto}
.tip b,.tip strong{color:var(--ink)}
.tip div{margin-top:6px}
.tip strong,.tip-actions button:last-child{margin-left:auto;overflow-wrap:anywhere}
.empty{flex:1;min-height:185px;padding:12px}
@media(min-width:1061px) and (max-height:760px){
  .trend-card{padding-block:14px 8px}
  .legend{margin:6px 0 14px}
  .plot{min-height:120px}
  .empty{min-height:145px}
}
@container(max-width:370px){
  .modes button{padding-inline:8px}
  .legend{gap:6px 12px}
  .legend .hint{display:none}
  .bar{border-radius:2px 2px 0 0}
  .plot{min-height:175px}
}
@media(max-width:600px){.trend-card{padding:16px 14px 10px}}
</style>
