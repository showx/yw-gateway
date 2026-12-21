<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { ElDialog, ElMessage, ElPagination } from 'element-plus'
import { Copy, Download, LoaderCircle, ScrollText } from 'lucide-vue-next'
import { api, clearSession, copy, int, reload, reportParams, reportPage, saveReportView, usd, when,
  reviewLabels, type LogEntry, type ReportFiltersValue, type UsageSummary } from './api'
import ReportFilters from './ReportFilters.vue'
import ReviewBill from './ReviewBill.vue'
import TranscriptSwitch from './TranscriptSwitch.vue'
import CallTranscript from './CallTranscript.vue'

interface LogPage { items:LogEntry[]; total:number; summary:UsageSummary }
const active = ref<ReportFiltersValue>(reportParams(location.hash))
const data = ref<LogPage>()
const summary = computed(() => data.value?.summary)
const completed = computed(() => (summary.value?.success ?? 0) + (summary.value?.failed ?? 0))
const rate = computed(() => {
  if (!summary.value || !completed.value) return '—'
  const pct = summary.value.success / completed.value * 100
  if (pct > 0 && pct < 0.1) return '<0.1%'
  if (pct > 99.9 && pct < 100) return '>99.9%'
  return Number(pct.toFixed(1)) + '%'
})
const original = new URLSearchParams(location.hash.split('?')[1])
const page = ref(reportPage(original))
const sizes = [20,30,50,100]
const size = ref(sizes.find(n => n === Number(original.get('size'))) ?? 30)
const results = ref<HTMLElement>()
const detail = ref<LogEntry>()
const pending = ref(false)
const dirty = ref(false)
const exporting = ref(false)
const failed = ref(false)
const exportLimit = 50000
let token = 0
let download: AbortController | undefined

async function load(p:number, scroll=false) {
  const id = ++token
  pending.value = true
  failed.value = false
  try {
    const params = new URLSearchParams({...active.value, page:String(p), size:String(size.value)})
    const result = await api<LogPage>('/logs?' + params)
    if (id !== token) return
    // Pending calls can finish and leave a filtered result while paging.
    const last = Math.max(1, Math.ceil(result.total / size.value))
    if (p > last) return void load(last, scroll)
    page.value = p
    data.value = result
    if (p === 1) params.delete('page')
    if (size.value === 30) params.delete('size')
    saveReportView('logs', params)
    if (detail.value) detail.value = result.items.find(r => r.id === detail.value?.id)
    if (scroll) results.value?.scrollIntoView({block:'start'})
  } catch {
    if (id === token) {
      failed.value = true
      data.value = undefined
      detail.value = undefined
    }
  } finally {
    if (id === token) pending.value = false
  }
}
function apply(value:ReportFiltersValue) {
  active.value = {...value}
  firstPage()
}
function firstPage() {
  detail.value = undefined
  page.value = 1
  data.value = undefined
  void load(1)
}
function drill(filter:ReportFiltersValue) {
  const {from, to} = active.value
  apply({...filter, ...(from && {from}), ...(to && {to})})
}
function byChannel(row:LogEntry):ReportFiltersValue {
  if (row.channel_id) return {channel_id:String(row.channel_id)}
  // Older records have a channel label but no stable channel ID.
  return row.channel ? {channel_id:'0',channel:row.channel} : {channel_id:'0',channel_empty:'1'}
}
function authLabel(value:string) {
  return value === 'chatgpt' ? 'ChatGPT 授权' : value === 'api_key' ? 'API Key' : '未记录'
}
function successful(status:number) { return status >= 200 && status < 300 }
watch(reload, () => void load(page.value), {immediate:true})
onBeforeUnmount(() => {
  token++
  download?.abort()
  download = undefined
})

async function exportCsv() {
  if (!data.value?.total || dirty.value || pending.value || exporting.value) return
  if (data.value.total > exportLimit) {
    ElMessage.warning('单次最多导出 5 万条，请缩小日期范围或增加筛选条件')
    return
  }
  exporting.value = true
  const controller = new AbortController()
  download = controller
  const timer = window.setTimeout(() => controller.abort(), 120000)
  try {
    // Export all matching rows, independent of the visible page and its size.
    const params = new URLSearchParams(active.value)
    const res = await fetch('/admin/api/logs/export?' + params, {
      credentials:'same-origin', cache:'no-store', redirect:'error', signal:controller.signal
    })
    if (res.status === 401) {
      clearSession()
      ElMessage.error('登录已失效，请重新登录后再导出')
      return
    }
    if (!res.ok || !res.headers.get('Content-Type')?.toLowerCase().startsWith('text/csv')) {
      const error = await res.json().catch(() => null)
      ElMessage.error(error?.error || '导出失败，请稍后重试')
      return
    }
    const file = await res.blob()
    if (controller.signal.aborted) return
    const url = URL.createObjectURL(file)
    const link = document.createElement('a')
    link.href = url
    const filename = res.headers.get('Content-Disposition')?.match(/filename="(yw-usage-\d{8}-\d{6}\.csv)"/i)
    link.download = filename?.[1] || 'yw-usage.csv'
    document.body.append(link)
    try { link.click() } finally {
      link.remove()
      window.setTimeout(() => URL.revokeObjectURL(url), 30000)
    }
  } catch {
    if (download === controller) ElMessage.error(controller.signal.aborted
      ? '导出超时，请缩小查询范围后重试' : '导出失败，请检查网关连接后重试')
  } finally {
    window.clearTimeout(timer)
    download = undefined
    exporting.value = false
  }
}
</script>

<template>
  <div class="page-head">
    <div>
      <h1>调用日志</h1>
      <p>按请求开始时间统计（上海时间）。汇总与导出覆盖全部查询结果，≈ 表示估算。</p>
    </div>
    <div class="actions">
      <TranscriptSwitch/>
      <button class="btn" :disabled="pending || dirty || exporting || !data?.total" @click="exportCsv"
        :title="dirty ? '请先查询，再导出新结果' : '导出已查询的所有记录，单次最多 5 万条，不含对话正文'">
        <LoaderCircle v-if="exporting" class="spin"/><Download v-else/>
        {{exporting ? '正在导出…' : '导出 CSV'}}
      </button>
    </div>
  </div>
  <div class="stack">
    <ReportFilters :value="active" :loading="pending || exporting" @apply="apply" @dirty="dirty=$event"/>
    <section ref="results" class="panel logs" :aria-busy="pending" aria-label="查询结果">
      <p class="notice" v-if="data && data.total > exportLimit">结果超过 5 万条，请缩小日期范围或增加筛选条件后导出。</p>
      <div class="totals" v-if="summary" aria-label="全部匹配记录汇总">
        <div>
          <span>请求数</span><strong>{{int(summary.requests)}}</strong>
          <small>处理中 {{int(summary.pending)}}<template v-if="summary.pending"> · 预留 {{usd(summary.held_cost)}}</template></small>
        </div>
        <div>
          <span title="成功数除以已完成请求数，不含处理中">成功率</span><strong>{{rate}}</strong>
          <small>成功 {{int(summary.success)}} · <span :class="{danger:summary.failed}">失败 {{int(summary.failed)}}</span></small>
        </div>
        <div>
          <span>平均耗时</span><strong>{{completed ? int(summary.avg_ms) + ' ms' : '—'}}</strong>
          <small>已完成 {{int(completed)}} 次</small>
        </div>
        <div>
          <span>Token 总量</span><strong>{{int(summary.tokens)}}</strong>
          <small>输入 {{int(summary.input_tokens)}} · 输出 {{int(summary.output_tokens)}}</small>
        </div>
        <div>
          <span>员工结算金额</span><strong>{{usd(summary.cost)}}</strong>
          <small v-if="summary.estimated">含 {{int(summary.estimated)}} 笔估算 · {{usd(summary.estimated_cost)}}</small>
          <small v-else>不含预留金额</small>
        </div>
      </div>
      <p class="notice" v-if="summary?.review">异常费用共 {{int(summary.review)}} 笔，待核对 {{int(summary.unreviewed)}} 笔，已核对 {{int(summary.review-summary.unreviewed)}} 笔。<template v-if="summary.overage_cost">按单价计算合计 {{usd(summary.priced_cost)}}，其中 {{usd(summary.overage_cost)}} 超过员工额度，未计入结算。</template><template v-if="summary.unreviewed">打开详情可记录核对结果。</template></p>
      <div v-if="data?.items.length" class="table-wrap">
        <table>
          <thead><tr>
            <th>开始时间</th><th>员工 / 密钥</th><th>模型 / 渠道</th><th class="right">输入 / 输出</th>
            <th class="right">费用</th><th class="right">耗时</th><th>状态</th><th class="right">操作</th>
          </tr></thead>
          <tbody>
            <tr v-for="r in data.items" :key="r.id">
              <td class="stamp">{{when(r.created_at).slice(0,10)}}<small>{{when(r.created_at).slice(11)}}</small></td>
              <td class="name">{{r.employee || '—'}}<small>{{r.key_name || '—'}}<template v-if="r.key_id"> #{{r.key_id}}</template></small></td>
              <td class="model">{{r.model || '—'}}<small>{{r.channel || '未记录渠道'}}</small></td>
              <td class="right tokens"><template v-if="r.status">{{int(r.input_tokens)}} / {{int(r.output_tokens)}}</template><template v-else>—</template></td>
              <td class="right amount">
                <span class="hold" v-if="!r.status">预留 {{usd(r.held_cost)}}</span>
                <template v-else>{{r.estimated?'≈ ':''}}{{usd(r.cost)}}</template>
                <small :class="{danger:!r.reviewed_at}" v-if="r.overage_cost">超额未扣 {{usd(r.overage_cost)}}</small>
                <small class="reviewed" v-if="r.reviewed_at">已核对 · {{reviewLabels[r.review_result]}}</small>
                <small class="danger" v-else-if="r.uncertain || r.overage_cost">待核对</small>
              </td>
              <td class="right duration">{{r.status ? int(r.duration_ms) + ' ms' : '—'}}</td>
              <td class="state"><span class="tag" :class="{good:successful(r.status),bad:r.status && !successful(r.status)}">{{r.status || '处理中'}}</span></td>
              <td class="inspect"><button class="link" :disabled="pending" @click="detail=r">{{(r.uncertain || r.overage_cost) && !r.reviewed_at ? '核对' : '详情'}}</button></td>
            </tr>
          </tbody>
        </table>
      </div>
      <div v-else class="empty" role="status">
        <ScrollText/><strong>{{pending?'查询中…':failed?'查询失败':'没有匹配的调用记录'}}</strong>
        <button v-if="failed" class="btn small" @click="load(page)">重试</button>
      </div>
      <div class="pagination" v-if="data?.total">
        <p aria-live="polite">{{int((page-1)*size+1)}}–{{int((page-1)*size+data.items.length)}} 条，共 {{int(data.total)}} 条</p>
        <select v-model.number="size" aria-label="每页条数" :disabled="pending" @change="firstPage">
          <option v-for="n in sizes" :key="n" :value="n">{{n}} 条/页</option>
        </select>
        <ElPagination v-if="data.total>size" :disabled="pending" :current-page="page" :page-size="size"
          :pager-count="5" layout="prev, pager, next" :total="data.total" @current-change="load($event,true)"/>
      </div>
    </section>
  </div>
  <ElDialog :model-value="!!detail" title="调用详情" width="620px" @close="detail=undefined">
    <template v-if="detail">
      <dl>
        <dt>请求 ID</dt>
        <dd class="request"><code>{{detail.request_id}}</code><button class="icon-btn" @click="copy(detail.request_id)" aria-label="复制请求 ID"><Copy/></button></dd>
        <dt>开始时间</dt><dd>{{when(detail.created_at)}} · 上海时间</dd>
        <dt>员工</dt><dd>{{detail.employee || '—'}}<template v-if="detail.employee_id"> #{{detail.employee_id}}</template> · {{detail.department || '未分部门'}}</dd>
        <dt>密钥</dt><dd>{{detail.key_name || '—'}}<template v-if="detail.key_id"> #{{detail.key_id}}</template></dd>
        <dt>网关模型</dt><dd>{{detail.model || '—'}}</dd>
        <dt>上游模型</dt><dd>{{detail.upstream_model || '未记录'}}</dd>
        <dt>渠道</dt><dd>{{detail.channel || '未记录渠道'}}<template v-if="detail.channel_id"> #{{detail.channel_id}}</template></dd>
        <dt>认证方式</dt><dd>{{authLabel(detail.auth_type)}}</dd>
        <dt>请求状态</dt>
        <dd>
          <span v-if="detail.status" :class="{danger:!successful(detail.status)}">{{detail.status}} · {{int(detail.duration_ms)}} ms</span>
          <span v-else>处理中</span>
        </dd>
        <template v-if="detail.status">
          <dt>输入 / 输出</dt><dd>{{int(detail.input_tokens)}} / {{int(detail.output_tokens)}} Token</dd>
          <dt>员工结算金额</dt><dd>{{usd(detail.cost)}} {{detail.estimated ? '（估算）' : ''}}</dd>
          <template v-if="detail.overage_cost">
            <dt>按单价计算</dt><dd>{{usd(detail.priced_cost)}}</dd>
            <dt>超额未扣</dt><dd class="danger">{{usd(detail.overage_cost)}}</dd>
          </template>
          <template v-if="detail.uncertain"><dt>异常原因</dt><dd>调用中断或上游异常，上游计费不确定。</dd></template>
        </template>
        <template v-else><dt>预留金额</dt><dd class="hold">{{usd(detail.held_cost)}}（尚未结算）</dd></template>
        <template v-if="detail.error"><dt>错误信息</dt><dd class="danger">{{detail.error}}</dd></template>
      </dl>
      <CallTranscript v-if="detail.status" :key="'transcript-'+detail.id" :id="detail.id"/>
      <ReviewBill v-if="detail.status && (detail.uncertain || detail.overage_cost)" :key="detail.id"
        :entry="detail" @saved="detail=undefined" @refresh="load(page)"/>
      <div class="drill">
        <p>保留查询日期，按以下条件重新查询</p>
        <div class="inline">
          <button v-if="detail.employee_id" class="btn small" @click="drill({employee_id:String(detail.employee_id)})">同一员工</button>
          <button v-if="detail.key_id" class="btn small" @click="drill({key_id:String(detail.key_id)})">同一密钥</button>
          <button v-if="detail.model" class="btn small" @click="drill({model:detail.model})">同一模型</button>
          <button class="btn small" @click="drill(byChannel(detail))">{{detail.channel_id || detail.channel ? '同一渠道' : '未记录渠道'}}</button>
        </div>
      </div>
    </template>
  </ElDialog>
</template>

<style scoped>
.page-head .actions{flex-wrap:wrap;justify-content:flex-start;flex-shrink:0;max-width:100%}
.logs{container-type:inline-size;font-variant-numeric:tabular-nums}
.totals{display:grid;grid-template-columns:1fr 1fr 1fr 1.35fr 1.25fr;padding:20px 0}
.totals>div{padding:0 21px;overflow-wrap:anywhere}
.totals>div+div{border-left:1px solid var(--border)}
.totals>div>span{color:var(--soft);font-size:13px}
.totals strong{display:block;margin-top:6px;font-size:21px}
.totals>div:last-child strong{color:var(--primary)}
.notice{border-radius:0}
.name,.model{max-width:190px;overflow-wrap:anywhere;white-space:normal;color:var(--ink)}
.hold{color:#955f1c}
.inspect .link{margin-left:auto}
.empty{min-height:170px}
.pagination select{width:auto;height:32px;font-size:13px;padding-inline:7px}
dl{display:grid;grid-template-columns:80px minmax(0,1fr);align-items:baseline;gap:13px;margin:0}
dt{color:var(--muted)}dd{margin:0;color:var(--ink);overflow-wrap:anywhere}
.request{display:flex;align-items:center;gap:8px}
.request code{user-select:all;min-width:0}
.request button{flex:none}
.reviewed{color:var(--primary)}
.drill{margin-top:20px;padding-top:16px;border-top:1px solid var(--border)}
.drill p{font-size:13px;margin-bottom:10px}
.drill .inline{flex-wrap:wrap}
@container(max-width:1040px){
  .totals>div{padding-inline:15px}
  td,th{padding-inline:10px}
  td:first-child,th:first-child{padding-left:16px}
  td:last-child,th:last-child{padding-right:16px}
}
@container(max-width:800px){
  .totals{grid-template-columns:repeat(3,minmax(0,1fr));gap:16px 0;padding-block:16px}
  .totals>div:nth-child(4){border-left:0}
  .totals strong{font-size:18px}
  table,tbody{display:block}
  thead{display:none}
  tr{display:grid;grid-template-columns:1fr 1fr auto;align-items:start;gap:12px 8px;padding:15px;border-top:1px solid var(--border)}
  tr td,tr td:first-child,tr td:last-child{padding:0;border:0;max-width:none;white-space:normal;overflow-wrap:anywhere}
  .stamp{grid-area:1/1;align-self:center}.stamp small{display:inline;margin-left:6px}
  .state{grid-area:1/2;text-align:right;align-self:center}
  .inspect{grid-area:1/3}
  .name{grid-area:2/1}.model{grid-area:2/2/3/4}
  .tokens,.amount{text-align:left}
  .tokens::before,.amount::before,.duration::before{display:block;font-size:12px;color:var(--muted);margin-bottom:4px}
  .tokens::before{content:'输入 / 输出'}
  .amount::before{content:'费用'}
  .duration::before{content:'耗时'}
}
@container(max-width:520px){
  .totals{grid-template-columns:repeat(2,minmax(0,1fr))}
  .totals>div:nth-child(odd){border-left:0}
  .totals>div:nth-child(even){border-left:1px solid var(--border)}
  .totals>div:last-child{grid-column:1/-1}
  .pagination{padding:14px;justify-content:center}
  .stamp small{display:block;margin-left:0}
  .duration{max-width:80px}
}
</style>
