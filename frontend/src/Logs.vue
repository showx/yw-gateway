<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { ElDialog, ElMessage, ElPagination } from 'element-plus'
import { ArrowDown, ArrowUp, ArrowUpDown, Copy, Download, LoaderCircle, ScrollText } from 'lucide-vue-next'
import { api, clearSession, copy, int, reload, reportParams, reportPage, saveReportView, usd, when,
  reviewLabels, type LogEntry, type ReportFiltersValue, type UsageSummary } from './api'
import ReportFilters from './ReportFilters.vue'
import ReviewBill from './ReviewBill.vue'
import TranscriptSwitch from './TranscriptSwitch.vue'
import CallTranscript from './CallTranscript.vue'
import TimingDetail from './TimingDetail.vue'
import ActiveRequests from './ActiveRequests.vue'
import { timeoutLabel } from './activeRequests'
import { endLabel, formatOutputSpeed } from './requestTiming'
import { formatSeconds, measuredSeconds } from './duration'
import { billingItems, formatCacheHitRate } from './billing'
import { logSortHeaders, parseLogSort } from './logSort'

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
const sort = ref(parseLogSort(original.get('sort')))
const metricHeaders = computed(() => logSortHeaders(sort.value))
const page = ref(reportPage(original))
const sizes = [20,30,50,100]
const size = ref(sizes.find(n => n === Number(original.get('size'))) ?? 30)
const results = ref<HTMLElement>()
const detail = ref<LogEntry>()
const reply = ref<LogEntry>()
const historical499 = computed(() => detail.value?.status === 499 && !detail.value.timing?.end_reason)
const items = computed(() => detail.value ? billingItems(detail.value) : [])
const pending = ref(false)
const dirty = ref(false)
const exporting = ref(false)
const failed = ref(false)
const exportLimit = 50000
let token = 0
let download: AbortController | undefined

function logParams() {
  const params = new URLSearchParams(active.value)
  if (sort.value) params.set('sort', sort.value)
  return params
}
function sortByMetric(next:string) {
  if (pending.value || exporting.value || dirty.value) return
  sort.value = next
  page.value = 1
  void load(1)
}
async function load(p:number, scroll=false) {
  const id = ++token
  pending.value = true
  failed.value = false
  try {
    const params = logParams()
    params.set('page', String(p))
    params.set('size', String(size.value))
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
    if (reply.value) reply.value = result.items.find(r => r.id === reply.value?.id && r.status)
    if (scroll) results.value?.scrollIntoView({block:'start'})
  } catch {
    if (id === token) {
      failed.value = true
      data.value = undefined
      detail.value = undefined
      reply.value = undefined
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
  reply.value = undefined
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
function legacyEstimate(row:LogEntry) {
  return row.estimated && !row.input_estimated && !row.output_estimated
}
function tokenCount(row:LogEntry, side:'input'|'output') {
  if (!row.status) return '—'
  if (row[`${side}_estimated`]) return '未确认'
  return (legacyEstimate(row) ? '≈ ' : '') + int(row[`${side}_tokens`])
}
function cacheWriteCount(row:LogEntry) {
  // The raw write counter also defaults to zero on rows without cache accounting.
  return row.cached_input_tokens == null ? '—' : int(row.cache_write_tokens)
}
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
    const params = logParams()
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
      <p>按请求开始时间统计（上海时间）。输入包含缓存读写。未能确认的用量不扣费，≈ 表示历史估算。</p>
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
    <ActiveRequests/>
    <ReportFilters :value="active" :loading="pending || exporting" @apply="apply" @dirty="dirty=$event"/>
    <section ref="results" class="panel logs" :aria-busy="pending" aria-label="查询结果">
      <div class="pending-hint inline" v-if="active.status==='pending'">
        <p>下方仅显示查询时仍在处理的日志。上方活动请求会自动更新。</p>
        <button class="link" :disabled="pending || exporting || dirty" @click="load(page)">刷新日志</button>
      </div>
      <p class="notice" v-if="data && data.total > exportLimit">结果超过 5 万条，请缩小日期范围或增加筛选条件后导出。</p>
      <div class="totals" v-if="summary" aria-label="全部匹配记录汇总">
        <div>
          <span>请求数</span><strong>{{int(summary.requests)}}</strong>
          <small>处理中 {{int(summary.pending)}}<template v-if="summary.pending"> · 预留 {{usd(summary.held_cost)}}</template></small>
        </div>
        <div v-if="active.status==='incomplete'">
          <span>最终状态</span><strong>2xx</strong>
          <small>请求已返回，回复未完整生成</small>
        </div>
        <div v-else>
          <span title="最终状态为 2xx 的请求占已结束请求的比例，包含回复未完成的请求">请求成功率</span><strong>{{rate}}</strong>
          <small>成功 {{int(summary.success)}} · <span :class="{danger:summary.failed}">失败 {{int(summary.failed)}}</span></small>
        </div>
        <div>
          <span>平均耗时</span><strong>{{completed ? formatSeconds(summary.avg_ms) : '—'}}</strong>
          <small>已结束 {{int(completed)}} 次</small>
        </div>
        <div>
          <span>Token 总量</span><strong>{{int(summary.tokens)}}</strong>
          <small>输入 {{int(summary.input_tokens)}} · 输出 {{int(summary.output_tokens)}}</small>
          <small v-if="summary.cache_read_tokens || summary.cache_write_tokens">其中缓存读 {{int(summary.cache_read_tokens)}} · 写 {{int(summary.cache_write_tokens)}}</small>
        </div>
        <div>
          <span>员工结算金额</span><strong>{{usd(summary.cost)}}</strong>
          <small v-if="summary.estimated">计量不全或历史估算 {{int(summary.estimated)}} 笔</small>
          <small v-else>不含预留金额</small>
          <small v-if="summary.estimated_cost">含历史估算 {{usd(summary.estimated_cost)}}</small>
        </div>
      </div>
      <p class="notice" v-if="summary?.review">异常费用共 {{int(summary.review)}} 笔，待核对 {{int(summary.unreviewed)}} 笔，已核对 {{int(summary.review-summary.unreviewed)}} 笔。<template v-if="summary.overage_cost">按单价计算合计 {{usd(summary.priced_cost)}}，其中 {{usd(summary.overage_cost)}} 超过员工额度，未计入结算。</template><template v-if="summary.unreviewed">打开详情可记录核对结果。</template></p>
      <div v-if="data?.items.length" class="table-wrap">
        <p v-if="sort.startsWith('cache_hit_rate_')" class="metric-note">缓存命中率 = 缓存读取 Token 数 ÷ 总输入 Token 数。缓存写入不算命中。上游未单独上报读取量时，网关也会记录为 0。</p>
        <p v-else-if="sort.startsWith('cached_input_tokens_')" class="metric-note">命中输入 Token 是从缓存读取的输入量，不含本次写入。上游未单独上报读取量时，网关也会记录为 0。</p>
        <p v-else-if="sort.startsWith('uncached_input_tokens_')" class="metric-note">未命中输入 Token = 总输入 − 缓存读取，包含本次写入缓存的 Token。上游未单独上报读取量时，网关按读取 0 记录。</p>
        <p v-else-if="sort.startsWith('cache_write_tokens_')" class="metric-note">缓存写入 Token 已包含在未命中输入中。上游未单独上报写入量时，网关也会记录为 0。</p>
        <p v-else class="metric-note">总耗时从额度预留算起。首次输出从接收请求算起，后续耗时从首次输出算到转发结束。输出速度 = 输出 Token 数 ÷ 后续耗时（秒）。</p>
        <table>
          <thead><tr>
            <th scope="col" :aria-sort="sort ? undefined : 'descending'">开始时间</th><th class="identity">员工 / 当前分组</th><th class="identity">模型 / 渠道</th>
            <th v-for="col in metricHeaders" :key="col.key" scope="col" class="right sort-head" :aria-sort="col.aria">
              <button type="button" class="metric-sort" :data-sort="col.key" :class="{chosen:col.aria}" :disabled="dirty || exporting"
                :aria-disabled="pending || dirty || exporting" :aria-label="col.label+'，'+col.action"
                :title="dirty ? '请先查询，再排序' : col.hint+'。点击切换为'+col.action" @click="sortByMetric(col.next)">
                <span>{{col.label}}</span><component :is="!col.aria ? ArrowUpDown : col.aria==='ascending' ? ArrowUp : ArrowDown" :size="14" aria-hidden="true"/>
              </button>
            </th>
            <th>状态</th><th class="right">操作</th>
          </tr></thead>
          <tbody>
            <tr v-for="r in data.items" :key="r.id">
              <td class="stamp">{{when(r.created_at).slice(0,10)}}<small>{{when(r.created_at).slice(11)}}</small></td>
              <td class="name">{{r.employee || '—'}} <span class="team">· {{r.team_name || '未分组'}}</span><small>{{r.key_name || '—'}}<template v-if="r.key_id"> #{{r.key_id}}</template></small></td>
              <td class="model">{{r.model || '—'}}<small>{{r.channel || '未记录渠道'}}</small></td>
              <td class="right input-tokens">{{tokenCount(r,'input')}}</td>
              <td class="right output-tokens">{{tokenCount(r,'output')}}</td>
              <td class="right cache-hit">{{formatCacheHitRate(r.cache_hit_rate)}}</td>
              <td class="right cached-input">{{r.cached_input_tokens == null ? '—' : int(r.cached_input_tokens)}}</td>
              <td class="right uncached-input">{{r.uncached_input_tokens == null ? '—' : int(r.uncached_input_tokens)}}</td>
              <td class="right cache-write">{{cacheWriteCount(r)}}</td>
              <td class="right duration">
                {{r.status ? formatSeconds(r.duration_ms) : '—'}}
                <small v-if="timeoutLabel(r.timing)" title="本次请求的超时策略">{{timeoutLabel(r.timing)}}</small>
              </td>
              <td class="right first-output">{{r.status && r.timing?.first_output_ms != null ? measuredSeconds(r.timing.first_output_ms) : '—'}}</td>
              <td class="right output">{{r.status && r.timing?.output_ms != null ? measuredSeconds(r.timing.output_ms) : '—'}}</td>
              <td class="right speed">{{formatOutputSpeed(r.output_tps)}}</td>
              <td class="right amount">
                <span class="hold" v-if="!r.status">预留 {{usd(r.held_cost)}}</span>
                <template v-else>{{legacyEstimate(r)?'≈ ':''}}{{usd(r.cost)}}</template>
                <small :class="{danger:!r.reviewed_at}" v-if="r.overage_cost">超额未扣 {{usd(r.overage_cost)}}</small>
                <small class="reviewed" v-if="r.reviewed_at">已核对 · {{reviewLabels[r.review_result]}}</small>
                <small class="danger" v-else-if="r.uncertain || r.overage_cost">待核对</small>
              </td>
              <td class="state">
                <span class="tag" :class="r.timing?.end_reason==='incomplete' ? 'incomplete' : {good:successful(r.status),bad:r.status && !successful(r.status)}">{{r.status || '处理中'}}</span>
                <small v-if="r.status===499 || (r.timing?.end_reason && r.timing.end_reason!=='completed')"
                  title="输出时间以网关观察到模型内容或工具调用为准">{{endLabel(r.status,r.timing)}}</small>
              </td>
              <td class="reply">
                <div class="row-actions">
                  <button v-if="r.status" class="link" :disabled="pending" aria-haspopup="dialog"
                    title="查看本次回复，操作会记入审计" @click="reply=r">查看回复</button>
                  <button class="link" :disabled="pending" @click="detail=r">{{(r.uncertain || r.overage_cost) && !r.reviewed_at ? '核对' : '详情'}}</button>
                </div>
              </td>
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
  <ElDialog :model-value="!!reply" title="本次回复" width="800px" @close="reply=undefined">
    <template v-if="reply">
      <p class="reply-context">{{reply.employee || '—'}} · {{reply.model || '—'}} · {{when(reply.created_at)}}（上海时间）</p>
      <CallTranscript :key="reply.id" :id="reply.id" open-reply @close="reply=undefined"/>
    </template>
  </ElDialog>
  <ElDialog :model-value="!!detail" title="调用详情" width="620px" @close="detail=undefined">
    <template v-if="detail">
      <dl>
        <dt>请求 ID</dt>
        <dd class="request"><code>{{detail.request_id}}</code><button class="icon-btn" @click="copy(detail.request_id)" aria-label="复制请求 ID"><Copy/></button></dd>
        <dt>开始时间</dt><dd>{{when(detail.created_at)}} · 上海时间</dd>
        <dt>员工</dt><dd>{{detail.employee || '—'}}<template v-if="detail.employee_id"> #{{detail.employee_id}}</template></dd>
        <dt>当前分组</dt><dd>{{detail.team_name || '未分组'}}</dd>
        <dt>密钥</dt><dd>{{detail.key_name || '—'}}<template v-if="detail.key_id"> #{{detail.key_id}}</template></dd>
        <dt>网关模型</dt><dd>{{detail.model || '—'}}</dd>
        <dt>上游模型</dt><dd>{{detail.upstream_model || '未记录'}}</dd>
        <dt>渠道</dt><dd>{{detail.channel || '未记录渠道'}}<template v-if="detail.channel_id"> #{{detail.channel_id}}</template></dd>
        <dt>认证方式</dt><dd>{{authLabel(detail.auth_type)}}</dd>
        <dt>请求结果</dt>
        <dd>
          <span v-if="detail.status" :class="{danger:!successful(detail.status)}">{{detail.status}} · {{formatSeconds(detail.duration_ms)}}</span>
          <span v-else>处理中</span>
          <small v-if="historical499">这条历史记录未区分中断阶段，无法确认中断原因。</small>
          <small v-else-if="!detail.error && detail.timing?.end_reason">{{endLabel(detail.status,detail.timing)}}</small>
        </dd>
        <template v-if="detail.error">
          <dt>{{historical499 ? '原始记录' : '错误信息'}}</dt><dd class="danger">{{detail.error}}</dd>
        </template>
        <template v-if="detail.status">
          <dt>输入 Token</dt><dd>{{tokenCount(detail,'input')}}</dd>
          <dt>输出 Token</dt><dd>{{tokenCount(detail,'output')}}</dd>
          <dt>命中输入 Token</dt>
          <dd>{{detail.cached_input_tokens == null ? '—' : int(detail.cached_input_tokens)}}
            <small v-if="detail.cached_input_tokens == null">需要已确认的输入和有效的缓存明细。</small>
            <small v-else-if="detail.cached_input_tokens === 0">上游未单独上报缓存读取量时，网关也会记录为 0。</small>
            <small v-else>从缓存读取的输入量，不含本次写入。</small>
          </dd>
          <dt>缓存命中率</dt>
          <dd>{{formatCacheHitRate(detail.cache_hit_rate)}}
            <small v-if="detail.cache_hit_rate != null">缓存读取 {{int(detail.cache_read_tokens)}} ÷ 总输入 {{int(detail.input_tokens)}} Token。缓存写入不算命中。</small>
            <small v-else>需要已确认的非零输入和有效的缓存明细。</small>
          </dd>
          <dt>未命中输入 Token</dt>
          <dd>{{detail.uncached_input_tokens == null ? '—' : int(detail.uncached_input_tokens)}}
            <small v-if="detail.uncached_input_tokens != null">总输入 {{int(detail.input_tokens)}} − 缓存读取 {{int(detail.cache_read_tokens)}} Token。</small>
            <small v-else>需要已确认的输入和有效的缓存明细。</small>
          </dd>
          <dt>缓存写入 Token</dt>
          <dd>{{cacheWriteCount(detail)}}
            <small v-if="detail.cached_input_tokens == null">需要已确认的输入和有效的缓存明细。</small>
            <small v-else-if="detail.cache_write_tokens === 0">上游未单独上报写入量时，网关也会记录为 0。</small>
            <small v-else>本次写入缓存的 Token 已包含在未命中输入中。</small>
          </dd>
          <dt>输出速度</dt>
          <dd>{{formatOutputSpeed(detail.output_tps)}}
            <small v-if="detail.output_tps != null && detail.timing?.output_ms">输出 {{int(detail.output_tokens)}} Token ÷ 后续耗时 {{formatSeconds(detail.timing.output_ms)}}，包含中途停顿和收尾等待。</small>
            <small v-else>需有已确认的输出 Token 和大于零的后续耗时才能计算。</small>
          </dd>
          <template v-if="items.length">
            <dt>计费明细</dt>
            <dd>
              <table class="charges" aria-label="计费明细">
                <thead><tr><th>项目</th><th>Token</th><th>美元 / 百万 Token</th></tr></thead>
                <tbody>
                  <tr v-for="item in items" :key="item.name">
                    <td>{{item.name}}</td><td>{{int(item.tokens)}}</td><td>{{item.price == null ? '—' : usd(item.price)}}</td>
                  </tr>
                </tbody>
              </table>
            </dd>
          </template>
          <dt>员工结算金额</dt><dd>{{usd(detail.cost)}}
            <small class="hold" v-if="detail.input_estimated || detail.output_estimated">仅按确认的用量结算。未确认的部分未扣费。</small>
            <small v-else-if="detail.estimated">历史估算，保留原结算金额。</small>
          </dd>
          <template v-if="detail.overage_cost">
            <dt>按单价计算</dt><dd>{{usd(detail.priced_cost)}}</dd>
            <dt>超额未扣</dt><dd class="danger">{{usd(detail.overage_cost)}}</dd>
          </template>
          <template v-if="detail.uncertain"><dt>上游费用</dt><dd>上游计费不确定，请根据请求 ID 核对账单。</dd></template>
        </template>
        <template v-else><dt>预留金额</dt><dd class="hold">{{usd(detail.held_cost)}}（尚未结算）</dd></template>
      </dl>
      <TimingDetail v-if="detail.timing" :timing="detail.timing" :status="detail.status" :chatgpt="detail.auth_type==='chatgpt'"/>
      <CallTranscript v-if="detail.status" :key="'transcript-'+detail.id" :id="detail.id"/>
      <ReviewBill v-if="detail.status && (detail.uncertain || detail.overage_cost)" :key="detail.id"
        :entry="detail" @saved="detail=undefined" @refresh="load(page)"/>
      <div class="drill">
        <p>保留查询日期，按以下条件重新查询</p>
        <div class="inline">
          <button v-if="detail.employee_id" class="btn small" @click="drill({employee_id:String(detail.employee_id)})">同一员工</button>
          <button class="btn small" @click="drill({team_id:String(detail.team_id)})">{{detail.team_id ? '同一分组' : '未分组员工'}}</button>
          <button v-if="detail.key_id" class="btn small" @click="drill({key_id:String(detail.key_id)})">同一密钥</button>
          <button v-if="detail.model" class="btn small" @click="drill({model:detail.model})">同一模型</button>
          <button class="btn small" @click="drill(byChannel(detail))">{{detail.channel_id || detail.channel ? '同一渠道' : '未记录渠道'}}</button>
        </div>
      </div>
    </template>
  </ElDialog>
</template>

<style scoped>
.tag.incomplete{background:#fff1db;color:#905516}
.page-head .actions{flex-wrap:wrap;justify-content:flex-start;flex-shrink:0;max-width:100%}
.logs{container-type:inline-size;font-variant-numeric:tabular-nums}
.pending-hint{padding:10px 20px;flex-wrap:wrap;justify-content:space-between;border-bottom:1px solid var(--border);font-size:13px}
.totals{display:grid;grid-template-columns:1fr 1fr 1fr 1.35fr 1.25fr;padding:20px 0}
.totals>div{padding:0 15px;overflow-wrap:anywhere}
.totals>div+div{border-left:1px solid var(--border)}
.totals>div>span{color:var(--soft);font-size:13px}
.totals strong{display:block;margin-top:6px;font-size:21px}
.totals>div:last-child strong{color:var(--primary)}
.notice{border-radius:0}
.metric-note{padding:0 15px 12px;font-size:12px}
.metric-sort{display:inline-flex;align-items:center;gap:4px;vertical-align:middle;padding:6px 4px;margin:-6px -4px}
.metric-sort.chosen,.metric-sort:hover{color:var(--primary)}
.metric-sort.chosen{font-weight:600}
.metric-sort[aria-disabled=true]{cursor:not-allowed}
.metric-sort[data-sort$="_tokens"] span{white-space:normal;word-break:keep-all}
.logs td{vertical-align:top}
.speed,.amount,.duration,.first-output,.output{white-space:normal;word-break:keep-all;text-wrap:balance}
.logs td:is(.duration,.amount,.state) small{white-space:normal;text-wrap:balance}
.name,.model{max-width:190px;overflow-wrap:anywhere;white-space:normal;color:var(--ink)}
.team{color:var(--soft);font-size:13px}
.hold{color:#955f1c}
.reply-context{color:var(--ink);overflow-wrap:anywhere}
.row-actions{display:flex;justify-content:flex-end;gap:0 12px}
.empty{min-height:170px}
.pagination select{width:auto;height:32px;font-size:13px;padding-inline:7px}
dl{display:grid;grid-template-columns:80px minmax(0,1fr);align-items:baseline;gap:13px;margin:0}
dt{color:var(--muted)}dd{margin:0;color:var(--ink);overflow-wrap:anywhere}
.request{display:flex;align-items:center;gap:8px}
.request code{user-select:all;min-width:0}
.request button{flex:none}
.charges{white-space:normal}
.charges th,.charges td{padding:6px 8px;text-align:right}
.charges th{border:0;font-size:12px}
.charges :is(th,td):first-child{text-align:left;white-space:nowrap}
.reviewed{color:var(--primary)}
.drill{margin-top:20px;padding-top:16px;border-top:1px solid var(--border)}
.drill p{font-size:13px;margin-bottom:10px}
.drill .inline{flex-wrap:wrap}
td,th{padding-inline:8px}
td:first-child,th:first-child{padding-left:16px}
td:last-child,th:last-child{padding-right:16px}
@container(min-width:971px) and (max-width:1490px){
  td,th{padding-inline:5px}
  .metric-sort{gap:2px}
  .row-actions{flex-direction:column;align-items:flex-end}
}
@container(min-width:971px) and (max-width:1350px){
  th{font-size:12px}
  .state .tag{padding-inline:6px;gap:3px}
  td:first-child,th:first-child{padding-left:10px}
  td:last-child,th:last-child{padding-right:10px}
}
@container(min-width:971px) and (max-width:1260px){
  .identity{white-space:normal;word-break:keep-all;text-wrap:balance}
  .sort-head{vertical-align:bottom}
  .metric-sort{flex-direction:column;gap:0}
  td,.team{font-size:12px}
  .name,.model{min-width:66px}
}
@container(min-width:971px) and (max-width:1160px){
  td,th{padding-inline:4px}
  .metric-sort{margin-inline:-2px;padding-inline:2px}
  .metric-sort:is([data-sort="cached_input_tokens"],[data-sort="cache_write_tokens"]) span{width:49px}
  .metric-sort[data-sort="uncached_input_tokens"] span{width:61px}
}
@container(min-width:971px) and (max-width:1090px){
  td,th{padding-inline:3px}
}
@container(min-width:971px) and (max-width:1030px){
  .name,.model{min-width:48px}
  .reply .link{font-size:12px}
  .state .tag{gap:2px;padding-inline:4px}
}
@container(max-width:970px){
  .totals{grid-template-columns:repeat(3,minmax(0,1fr));gap:16px 0;padding-block:16px}
  .totals>div:nth-child(4){border-left:0}
  .totals strong{font-size:18px}
  table,thead,tbody{display:block}
  thead tr{display:grid;grid-template-columns:repeat(12,minmax(0,1fr));padding:0 6px;background:#f8fafb;border-top:1px solid var(--border)}
  th:not(.sort-head){display:none}
  .sort-head{display:block;grid-column:span 2;padding:0;border:0;text-align:center}
  .sort-head:has([data-sort="cost"],[data-sort="output_tps"]){grid-column:span 3}
  .metric-sort{width:100%;min-height:42px;margin:0;justify-content:center}
  tbody tr{display:grid;grid-template-columns:repeat(12,minmax(0,1fr));align-items:start;gap:12px 6px;padding:15px;border-top:1px solid var(--border)}
  tr td,tr td:first-child,tr td:last-child{padding:0;border:0;max-width:none;white-space:normal;overflow-wrap:anywhere}
  .stamp{grid-area:1/1/2/6;align-self:center}.stamp small{display:inline;margin-left:6px}
  .state{grid-area:1/6/2/8;text-align:right;align-self:center}
  .reply{grid-area:1/8/2/13;align-self:center}
  .name{grid-area:2/1/3/6}.model{grid-area:2/6/3/13}
  .input-tokens{grid-column:span 2;text-align:left}
  .output-tokens,.cache-hit,.cached-input,.uncached-input{grid-column:span 2;text-align:center}
  .cache-write,.duration,.first-output,.output{grid-column:span 2}
  .amount,.speed{grid-column:span 3}
  .duration{text-align:left}
  .first-output,.output,.speed{text-align:center}
  td.right::before{display:block;font-size:12px;color:var(--muted);margin-bottom:4px;word-break:keep-all}
  .input-tokens::before{content:'输入 Token'}
  .output-tokens::before{content:'输出 Token'}
  .cache-hit::before{content:'缓存命中率'}
  .cached-input::before{content:'命中输入 Token'}
  .uncached-input::before{content:'未命中输入 Token'}
  .cache-write::before{content:'缓存写入 Token'}
  .amount::before{content:'费用'}
  .duration::before{content:'总耗时'}
  .first-output::before{content:'首次输出'}
  .output::before{content:'后续耗时'}
  .speed::before{content:'输出速度'}
}
@container(max-width:640px){
  .sort-head{grid-column:span 3}
  .sort-head:has([data-sort="input_tokens"],[data-sort="output_tokens"]){grid-column:span 4}
  .sort-head:has([data-sort="cost"]){grid-area:1/9/2/13}
  .input-tokens,.output-tokens{grid-column:span 4}
  .amount{grid-area:3/9/4/13}
  .cache-hit,.cached-input,.uncached-input,.cache-write,.duration,.first-output,.output{grid-column:span 3}
  .cache-hit{text-align:left}
  .speed{text-align:right}
}
@container(max-width:520px){
  .stamp{grid-column:1/5}
  .state{grid-column:5/8}
  .state .tag{padding-inline:6px;gap:3px}
  .cache-hit,.cached-input,.uncached-input,.cache-write,.duration,.first-output,.output,.speed{grid-column:span 6}
  .cached-input,.first-output{text-align:right}
  .uncached-input,.output{text-align:left}
  .metric-sort{padding-inline:0;gap:2px;font-size:12px}
  .totals{grid-template-columns:repeat(2,minmax(0,1fr))}
  .totals>div:nth-child(odd){border-left:0}
  .totals>div:nth-child(even){border-left:1px solid var(--border)}
  .totals>div:last-child{grid-column:1/-1}
  .pagination{padding:14px;justify-content:center}
  .stamp small{display:block;margin-left:0}
}
@container(max-width:378px){
  .metric-sort{flex-direction:column;gap:0}
  .metric-sort:is([data-sort$="cached_input_tokens"],[data-sort="cache_write_tokens"]) span{width:61px}
}
</style>
