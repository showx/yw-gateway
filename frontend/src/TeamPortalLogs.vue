<script setup lang="ts">
import { onBeforeUnmount, ref, watch } from 'vue'
import { ElDialog, ElPagination } from 'element-plus'
import { AccessError, int, periods, teamApi, usd, when, type Member, type Period, type TeamLogs } from './teamPortal'
import { formatSeconds } from './duration'

const props = defineProps<{member:Member;period:Period;showCost:boolean;revision:number}>()
const emit = defineEmits<{close:[];denied:[]}>()
const data = ref<TeamLogs>()
const page = ref(1)
const error = ref('')
let sequence = 0
async function load() {
  const ticket = ++sequence
  data.value = undefined
  error.value = ''
  try {
    const query = new URLSearchParams({employee_id:String(props.member.id),period:props.period,page:String(page.value)})
    const result = await teamApi<TeamLogs>('logs?'+query)
    if (ticket!==sequence) return
    const last = Math.max(1,Math.ceil(result.total/20))
    if (page.value>last) page.value=last
    else data.value=result
  } catch (e) {
    if (ticket!==sequence) return
    if (e instanceof AccessError) emit('denied')
    else error.value=(e as Error).message
  }
}
watch([page,()=>props.revision],load,{immediate:true})
onBeforeUnmount(()=>sequence++)
</script>
<template>
  <ElDialog :model-value="true" title="调用明细" width="930px" @close="emit('close')">
    <div class="stack">
      <div class="context">
        <strong>{{member.name}} · {{member.team_name}}</strong>
        <small>{{periods[period]}} · 上海时间 · 本次入组时间 {{when(member.joined_at)}}</small>
      </div>
      <div class="empty" v-if="error" role="alert"><strong>{{error}}</strong><button class="btn" @click="load">重试</button></div>
      <div class="empty" v-else-if="!data" role="status">正在读取明细…</div>
      <div class="empty" v-else-if="!data.items.length">所选周期内暂无调用</div>
      <div v-else>
        <div class="table-wrap">
          <table>
            <thead><tr><th>调用时间</th><th>模型</th><th>状态</th><th>输入 / 输出 Token</th><th>耗时</th><th v-if="showCost">结算金额</th></tr></thead>
            <tbody>
              <tr v-for="l in data.items" :key="l.id">
                <td>{{when(l.created_at)}}</td>
                <td class="model">{{l.model}}</td>
                <td class="status"><span class="tag" :class="l.status ? l.status>=200 && l.status<300?'good':'bad' : ''">{{l.status || '处理中'}}</span></td>
                <td data-label="输入 / 输出 Token">{{int(l.input_tokens)}} / {{int(l.output_tokens)}}</td>
                <td data-label="耗时">{{l.status ? formatSeconds(l.duration_ms) : '—'}}</td>
                <td data-label="结算金额" v-if="showCost">{{l.status?usd(l.cost):'—'}}</td>
              </tr>
            </tbody>
          </table>
        </div>
        <div class="pagination">
          <p>共 {{int(data.total)}} 条</p>
          <ElPagination v-if="data.total>20" v-model:current-page="page" :total="data.total" :page-size="20" layout="prev, pager, next" :pager-count="5"/>
        </div>
      </div>
    </div>
  </ElDialog>
</template>

<style scoped>
.stack{gap:12px}
.context,.model{overflow-wrap:anywhere;white-space:normal}
.model{max-width:180px}
.table-wrap{max-height:58dvh}
th{position:sticky;top:0}
th,td{padding:12px}
.pagination{padding:12px 0 0;gap:4px}
@media(max-width:780px){
  table,tbody{display:block}
  thead{position:absolute;clip-path:inset(50%);width:1px;height:1px;overflow:hidden}
  tr{display:grid;grid-template-columns:minmax(0,1fr) auto;gap:7px 10px;border-top:1px solid var(--border);padding:12px 0}
  tbody tr td,tbody tr td:first-child,tbody tr td:last-child{padding:0;border:0;white-space:normal;overflow-wrap:anywhere}
  td[data-label]{grid-column:1/-1;display:flex;justify-content:space-between;gap:6px}
  td[data-label]::before{content:attr(data-label);font-size:12px;color:var(--muted)}
  .model{max-width:none;font-weight:600;grid-area:1/1}
  .status{grid-area:1/2}
  td:first-child{grid-column:1/-1;color:var(--muted);font-size:12px}
  .pagination{justify-content:center}
}
</style>
