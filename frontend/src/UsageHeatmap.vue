<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ArrowUpRight, Grid3X3 } from 'lucide-vue-next'
import { int, usd, type HourUsage, type ReportFiltersValue } from './api'
import { hourLabel, logLink, weekdays } from './analytics'

const props=defineProps<{cells:HourUsage[];active:ReportFiltersValue}>()
const metrics={requests:'请求',tokens:'Token',cost:'金额',failed:'失败'}
type Metric=keyof typeof metrics
const metric=ref<Metric>('requests')
const colors=['#eff3f5','#d2f0e8','#9cddcd','#57c1ab','#1a9c87','#057360']
const errors=['#eff3f5','#fee7df','#fdcabc','#f7a48f','#e77c65','#c84242']
const palette=computed(()=>metric.value==='failed' ? errors : colors)
const cellID=(cell:HourUsage)=>cell.weekday*24+cell.hour
const lookup=computed(()=>new Map(props.cells.map(c=>[cellID(c),c])))
const peak=computed(()=>props.cells.reduce<HourUsage|undefined>((best,c)=>
  !best || c[metric.value]>best[metric.value] ? c : best,undefined))
const max=computed(()=>peak.value?.[metric.value] || 0)
const hovered=ref<number>()
const pinned=ref<number>()
const selected=computed(()=>lookup.value.get(hovered.value ?? pinned.value ?? -1) ?? peak.value)
const current=computed(()=>selected.value && cellID(selected.value))
const grid=ref<HTMLElement>()
watch([metric,()=>props.cells],()=>{hovered.value=undefined;pinned.value=undefined})
function color(index:number) {
  const v=lookup.value.get(index)?.[metric.value] ?? 0
  if (!v || !max.value) return palette.value[0]
  return palette.value[Math.ceil(5*v/max.value)]
}
function info(index:number) {
  const c=lookup.value.get(index)
  return c ? weekdays[c.weekday]+' '+hourLabel(c.hour)+'，请求 '+int(c.requests)+'，Token '+int(c.tokens)+'，结算 '+usd(c.cost)+'，失败 '+int(c.failed) : undefined
}
function move(event:KeyboardEvent,index:number){
  const step=({ArrowLeft:-1,ArrowRight:1,ArrowUp:-24,ArrowDown:24} as Record<string,number>)[event.key]
  if(!step)return
  event.preventDefault()
  for(let i=index+step;i>=0 && i<168;i+=step){
    if(lookup.value.has(i)){
      grid.value?.querySelectorAll('button')[i].focus()
      break
    }
  }
}
function pin(index:number){
  pinned.value=index
  hovered.value=undefined
}
</script>

<template>
  <section class="panel heatmap">
    <header>
      <h2>时段热力图</h2>
      <div class="modes" role="group" aria-label="热力图指标">
        <button v-for="(name,id) in metrics" :key="id" :aria-pressed="metric===id" @click="metric=id">{{name}}</button>
      </div>
    </header>
    <div v-if="!cells.length" class="empty"><Grid3X3/>暂无调用记录</div>
    <template v-else>
      <div class="legend">
        <span>{{max ? '按星期和小时累计 · 点击选中时段' : '所选时段'+metrics[metric]+'为 0'}}</span>
        <span class="scale">0 <i v-for="v in palette" :key="v" :style="{background:v}"/> {{metric==='cost'?usd(max):int(max)}}</span>
      </div>
      <div class="scroll">
        <div ref="grid" class="matrix" @pointerleave="hovered=undefined">
          <template v-for="(day,d) in weekdays" :key="day">
            <span>{{day}}</span>
            <button v-for="h in 24" :key="h" :style="{background:color(d*24+h-1)}"
              :disabled="!lookup.has(d*24+h-1)" :aria-label="info(d*24+h-1)" :class="{current:current===d*24+h-1}"
              :tabindex="(pinned ?? (peak && cellID(peak)))===d*24+h-1?0:-1"
              @pointerenter="hovered=d*24+h-1" @focus="pin(d*24+h-1)"
              @keydown="move($event,d*24+h-1)" @click="pin(d*24+h-1)"></button>
          </template>
          <span/>
          <span v-for="h in 24" :key="h" class="tick">{{(h-1)%3===0 || h===24 ? String(h-1).padStart(2,'0') : ''}}</span>
        </div>
      </div>
      <div v-if="selected" class="readout">
        <strong>{{current===(peak && cellID(peak)) && max ? '高峰 · ' : ''}}{{weekdays[selected.weekday]}} {{hourLabel(selected.hour)}}</strong>
        <span>{{int(selected.requests)}} 次</span><span>{{int(selected.tokens)}} Token</span>
        <span>{{usd(selected.cost)}}</span><span :class="{danger:selected.failed}">失败 {{int(selected.failed)}}</span>
        <a class="link" :href="logLink(active,{weekday:String(selected.weekday),hour:String(selected.hour)})">时段明细<ArrowUpRight/></a>
      </div>
    </template>
  </section>
</template>

<style scoped>
.heatmap{padding:18px 22px 14px;container-type:inline-size;font-variant-numeric:tabular-nums;display:flex;flex-direction:column}
header,.legend,.modes,.scale,.readout{display:flex;align-items:center;gap:8px;flex-wrap:wrap}
header,.legend{justify-content:space-between}
.modes{padding:3px;gap:2px;background:#f2f5f6;border-radius:8px}
.modes button{font-size:13px;color:var(--soft);border-radius:6px;padding:6px 12px;line-height:1.35}
.modes button[aria-pressed=true]{color:var(--primary);background:#fff;box-shadow:0 1px 3px #162c3917;font-weight:600}
.legend,.matrix,.readout{font-size:12px;color:var(--muted)}
.legend{margin:12px 0}
.scale{gap:3px}
.scale i{width:13px;height:10px;border-radius:2px}
.scale i:first-child{margin-left:3px}.scale i:last-child{margin-right:3px}
.scroll{overflow-x:auto;scrollbar-width:thin;flex:1;display:flex}
.matrix{display:grid;gap:4px;grid-template-columns:30px repeat(24,minmax(0,1fr));grid-template-rows:repeat(7,minmax(19px,1fr)) auto;min-width:420px;flex:1;padding:4px 4px 2px 0}
.matrix span{align-self:center}
.matrix button{border-radius:3px;min-width:0}
.matrix button:disabled{opacity:1;cursor:default}
.matrix .current{outline:2px solid var(--ink);outline-offset:1px}
.tick{text-align:center;font-size:11px}
.readout{margin-top:13px;padding-top:10px;border-top:1px solid var(--border);gap:2px 12px;color:var(--soft)}
.readout strong{color:var(--ink)}
.readout .link{margin-left:auto;font-size:12px}
.empty{flex:1}
@container(max-width:480px){
  .modes button{padding-inline:8px}
  .matrix{min-width:260px;gap:3px 2px;grid-template-columns:26px repeat(24,minmax(0,1fr));font-size:11px}
  .matrix button{border-radius:2px}
  .matrix .current{outline-offset:0}
  .tick{font-size:10px;display:flex;justify-content:center}
  .readout strong{width:100%}
}
@media(max-width:600px){.heatmap{padding:16px 14px 10px}}
</style>
