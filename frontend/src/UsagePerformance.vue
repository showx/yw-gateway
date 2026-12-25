<script setup lang="ts">
import { computed } from 'vue'
import { ArrowUpRight } from 'lucide-vue-next'
import { int, type Dashboard, type ReportFiltersValue } from './api'
import { logLink } from './analytics'
import { formatSeconds } from './duration'

const props=defineProps<{data:Dashboard;active:ReportFiltersValue}>()
const quality=computed(()=>props.data.quality)
const completed=computed(()=>props.data.summary.success+props.data.summary.failed)
const latency=computed(()=>{
  const q=quality.value
  return [
    {label:'P50',ms:q.p50_ms,hint:'50% 的已完成请求耗时不超过此值'},
    {label:'P95',ms:q.p95_ms,hint:'95% 的已完成请求耗时不超过此值'},
    {label:'P99',ms:q.p99_ms,hint:'99% 的已完成请求耗时不超过此值'},
    {label:'最长',ms:q.max_ms,hint:'耗时最长的已完成请求'}
  ]
})
const peaks=computed(()=>{
  const q=quality.value
  return [
    {label:'峰值 RPM',hint:'单分钟请求数最高值',value:q.peak_rpm,time:q.peak_rpm_at},
    {label:'峰值 TPM',hint:'单分钟 Token 总量最高值',value:q.peak_tpm,time:q.peak_tpm_at}
  ]
})
</script>

<template>
  <section class="panel performance">
    <header>
      <h2>响应耗时</h2>
      <a v-if="completed" class="link" :href="logLink(active,{min_ms:String(quality.p95_ms)})" title="查看耗时达到或超过 P95 的请求">慢请求明细<ArrowUpRight/></a>
    </header>
    <small>已完成 {{int(completed)}} 次 · 平均 {{completed ? formatSeconds(data.summary.avg_ms) : '—'}}</small>
    <div class="latency">
      <a v-for="item in latency" :key="item.label" :title="item.hint+'，点击查看达到或超过该耗时的请求'"
        :href="completed ? logLink(active,{min_ms:String(item.ms)}) : undefined">
        <span>{{item.label}}</span>
        <div class="meter"><span :style="{width:quality.max_ms ? 100*item.ms/quality.max_ms+'%' : '0'}"/></div>
        <b>{{completed ? formatSeconds(item.ms) : '—'}}</b>
      </a>
    </div>
    <div class="peaks">
      <div v-for="p in peaks" :key="p.label" :title="p.hint+'，按请求开始时间统计'">
        <span>{{p.label}}</span>
        <strong>{{data.summary.requests ? int(p.value) : '—'}}</strong>
        <small>{{p.time && p.value ? p.time.slice(5) : '暂无峰值'}}</small>
      </div>
    </div>
  </section>
</template>

<style scoped>
.performance{padding:18px 22px;display:flex;flex-direction:column;font-variant-numeric:tabular-nums;container-type:inline-size}
header,.latency a{display:flex;align-items:center;gap:12px;justify-content:space-between}
header{min-height:30px}
.latency{display:grid;flex:1;align-content:space-evenly;padding:10px 0 14px}
.latency a{font-size:13px;color:var(--soft);min-height:32px}
.latency a>span{min-width:30px}
.latency b{min-width:72px;text-align:right;font-weight:600;color:var(--ink)}
.latency a[href]:hover b{color:var(--primary);text-decoration:underline}
.meter{height:7px;flex:1;background:#eff3f7}
.meter span{background:#5585d7;border-radius:4px}
.peaks{display:grid;grid-template-columns:1fr 1fr;border-top:1px solid var(--border);padding-top:14px;font-size:12px;color:var(--soft)}
.peaks div{min-width:0}
.peaks div+div{border-left:1px solid var(--border);padding-left:16px}
.peaks strong{display:block;margin-top:3px;color:var(--ink);font-size:clamp(15px,7cqw,21px);overflow-wrap:anywhere}
.peaks small{margin:0}
@media(max-width:600px){.performance{padding:16px}}
</style>
