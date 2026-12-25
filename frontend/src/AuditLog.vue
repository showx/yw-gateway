<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { ElPagination } from 'element-plus'
import { AlertTriangle, ArrowRight, History, LoaderCircle, RotateCcw, ShieldCheck } from 'lucide-vue-next'
import { api, int, reload, reportRange, reviewLabels, when } from './api'
import { measuredSeconds } from './duration'

const resources:Record<string,string> = {
  settings:'系统设置',
  team:'员工分组', leader:'组长与管理员', transcript:'对话正文',
  employee:'员工', key:'Key', channel:'渠道', model:'模型', monitor:'账号监测', log:'调用日志', admin:'超管'
}
const actions:Record<string,string> = {
  session_lifetime:'修改登录有效期',
  channel_quota:'修改渠道用量自动刷新设置',
  traffic_policy:'修改请求限制与用量告警',
  batch_update:'批量修改员工',
  body_limit:'修改中转请求体上限', output_limit:'修改 ChatGPT 默认回复上限', import_employees:'批量导入员工',
  device_login:'自助授权', use_reset:'使用重置卡', self_bind:'员工自助绑定', self_unbind:'员工自助解绑',
  reset:'重置临时密码', configure:'设置对话记录', view:'查看对话正文',
  create:'新建', update:'修改', delete:'删除', issue:'发放 Key', rotate:'轮换 Key', revoke:'撤销 Key',
  toggle:'调整启用状态', import:'导入模型', bind:'绑定监测', unbind:'移除监测',
  review:'修改核对状态', export:'导出日志', password:'修改密码'
}
const changes:Record<string,string> = {
  quotas:'调整额度', rpm:'调整每分钟请求上限',
  reset_used:'已使用 1 张', reset_duplicate:'已处理，未重复扣卡', reset_unknown:'结果待核对',
  reset_empty:'无可用卡', reset_ineligible:'暂不符合重置条件',
  role_admin:'角色为管理员',role_leader:'角色为组长',types:'调整记录内容',
  ...reviewLabels, reopen:'重新核对',enable:'启用',disable:'停用',expiry:'修改有效期',
  enable_expiry:'启用并修改有效期',disable_expiry:'停用并修改有效期',
  immediate:'立即停用旧 Key',handover24:'交接 24 小时',handover72:'交接 72 小时'
}
const options:Record<string,string[]> = {
  settings:['session_lifetime','body_limit','output_limit','traffic_policy','channel_quota'],
  team:['create','update','delete','import_employees'],leader:['create','update','reset','password'],
  employee:['create','update','batch_update','issue','self_bind','self_unbind'], key:['create','issue','rotate','update','revoke'],
  channel:['device_login','use_reset','create','update','delete','toggle','import'], model:['create','update','delete'],
  monitor:['bind','unbind'], log:['review','export'], transcript:['configure','view'], admin:['password']
}
interface AuditEvent {
  id:number; created_at:string; resource:string; action:string; change?:string; target_id:number; related_id:number
  status:number; duration_ms:number
}
interface AuditPage {
  items:AuditEvent[]; total:number; success:number; failed:number; missed:number
}

const periods = ['今天','近 7 天','近 30 天','全部时间']
const defaults = () => ({ ...reportRange('近 30 天'), resource:'', action:'', target_id:'', result:'' })
const filters = reactive(defaults())
const initialAction = new URLSearchParams(location.hash.split('?')[1]).get('action')
if (initialAction==='device_login' || initialAction==='use_reset') {
  filters.resource='channel'
  filters.action=initialAction
} else if (initialAction==='batch_update') {
  filters.resource='employee'
  filters.action=initialAction
} else if (initialAction==='channel_quota' || initialAction==='session_lifetime') {
  filters.resource='settings'
  filters.action=initialAction
}
const availableActions = computed(() => options[filters.resource] ?? Object.keys(actions))
const noTargetId = computed(() => ['admin','settings'].includes(filters.resource))
const rows = ref<AuditPage>()
const page = ref(1)
const size = ref(30)
const loading = ref(false)
const error = ref('')
const results = ref<HTMLElement>()
const tabs = computed(() => [
  { value:'', label:'全部', count:rows.value && rows.value.success + rows.value.failed },
  { value:'success', label:'成功', count:rows.value?.success },
  { value:'failed', label:'失败', count:rows.value?.failed }
])
const validation = computed(() => {
  if ([filters.from, filters.to].some(day => day && (day < '1000-01-01' || day > '9998-12-31'))) return '请检查日期范围'
  if (filters.to && filters.from > filters.to) return '开始日期不能晚于结束日期'
  if (filters.target_id && (!/^[1-9]\d{0,19}$/.test(filters.target_id) ||
    BigInt(filters.target_id) > 18446744073709551615n)) return '请输入有效的正整数编号'
  return ''
})

function dateRange(period:string) {
  return period === '全部时间' ? {from:'',to:''} : reportRange(period)
}
function selectedPeriod(period:string) {
  const range = dateRange(period)
  return range.from === filters.from && range.to === filters.to
}
function focusObject(resource:string, id:number) {
  Object.assign(filters, {resource, target_id:String(id), action:'', result:''})
  results.value?.scrollIntoView({block:'start'})
}
function relatedResource(row:AuditEvent) {
  if(row.action==='self_bind' || row.action==='self_unbind') return 'channel'
  return row.action === 'issue' ? 'employee' : 'key'
}
function relatedLabel(row:AuditEvent) {
  if(row.action==='self_bind' || row.action==='self_unbind') return '专属渠道'
  return row.action === 'issue' ? '所属员工' : row.action === 'rotate' ? '原 Key' : '默认 Key'
}
function success(row:AuditEvent) { return row.status >= 200 && row.status < 300 }

let generation = 0
let timer:ReturnType<typeof setTimeout> | undefined
async function load(p:number, scroll=false) {
  clearTimeout(timer)
  const request = ++generation
  if (validation.value) return
  loading.value = true
  error.value = ''
  try {
    const params = new URLSearchParams({...filters, page:String(p), size:String(size.value)})
    const data = await api<AuditPage>('/audit?' + params)
    if (request !== generation) return
    const last = Math.max(1, Math.ceil(data.total / size.value))
    if (p > last) return void load(last, scroll)
    rows.value = data
    page.value = p
    if (scroll) results.value?.scrollIntoView({block:'start'})
  } catch (err) {
    if (request === generation) {
      rows.value = undefined
      error.value = err instanceof Error ? err.message : '审计记录加载失败'
    }
  } finally {
    if (request === generation) loading.value = false
  }
}

watch(() => filters.resource, () => {
  if (!availableActions.value.includes(filters.action)) filters.action = ''
  if (noTargetId.value) filters.target_id = ''
})
watch(filters, () => {
  ++generation
  clearTimeout(timer)
  page.value = 1
  rows.value = undefined
  error.value = ''
  loading.value = !validation.value
  if (!validation.value) timer = setTimeout(() => void load(1), 180)
})
watch(reload, () => void load(page.value), {immediate:true})
onBeforeUnmount(() => { ++generation; clearTimeout(timer) })
</script>

<template>
  <div class="page-head">
    <div>
      <h1>操作审计</h1>
      <p>查看自助授权、配置变更、Key 操作、权限变更、日志导出和对话查阅记录。时间按上海时区显示。</p>
    </div>
    <div class="privacy inline"><ShieldCheck :size="16"/>审计记录不含姓名、密钥或对话正文</div>
  </div>
  <div class="stack">
    <section class="panel audit-filters" aria-label="筛选审计记录">
      <div class="dates">
        <div class="inline">
          <input type="date" aria-label="开始日期" v-model="filters.from" min="1000-01-01" max="9998-12-31">
          <ArrowRight :size="14" aria-hidden="true" />
          <input type="date" aria-label="结束日期" v-model="filters.to" min="1000-01-01" max="9998-12-31">
        </div>
        <div class="ranges">
          <button v-for="period in periods" :key="period" :aria-pressed="selectedPeriod(period)"
            @click="Object.assign(filters, dateRange(period))">{{ period }}</button>
        </div>
      </div>
      <div class="criteria">
        <select aria-label="操作对象" v-model="filters.resource">
          <option value="">全部对象</option>
          <option v-for="(label, key) in resources" :key="key" :value="key">{{ label }}</option>
        </select>
        <select aria-label="操作类型" v-model="filters.action">
          <option value="">全部操作</option>
          <option v-for="action in availableActions" :key="action" :value="action">{{ actions[action] }}</option>
        </select>
        <input aria-label="对象或关联编号" placeholder="对象或关联编号" inputmode="numeric"
          v-model.trim="filters.target_id" :disabled="noTargetId" maxlength="20">
        <button class="btn" @click="Object.assign(filters, defaults())"><RotateCcw/>重置</button>
      </div>
    </section>
    <p v-if="rows?.missed" class="notice" role="alert">
      服务本次启动后有 {{ int(rows.missed) }} 条审计记录写入失败，请检查数据库和服务日志。
    </p>
    <section class="panel records" ref="results" :aria-busy="loading">
      <div class="bar">
        <div class="inline">
          <button v-for="tab in tabs" :key="tab.value" :aria-pressed="filters.result === tab.value"
            @click="filters.result = tab.value">
            {{ tab.label }} <span :class="{failures:tab.value === 'failed' && tab.count}">{{ tab.count == null ? '–' : int(tab.count) }}</span>
          </button>
        </div>
        <small class="desktop">点击自助授权或重置卡记录中的渠道编号查看账号，其他编号可筛选关联记录</small>
      </div>
      <div class="empty" v-if="validation || error" role="alert">
        <AlertTriangle/><strong>{{ validation || error }}</strong>
        <button class="btn small" v-if="error" @click="load(page)">重新加载</button>
      </div>
      <div class="empty" v-else-if="!rows && loading" role="status">
        <LoaderCircle class="spin"/>正在加载审计记录
      </div>
      <div class="empty" v-else-if="!rows?.total">
        <History/><strong>没有符合条件的操作记录</strong>
        <p>审计从功能启用时开始记录。可调整日期或筛选条件。</p>
      </div>
      <template v-else>
        <div class="table-wrap">
          <table aria-label="操作审计明细">
            <thead><tr>
              <th>操作时间</th><th>操作</th><th>对象</th><th>关联对象</th>
              <th>结果</th><th class="right">耗时</th><th class="right">审计编号</th>
            </tr></thead>
            <tbody>
              <tr v-for="row in rows.items" :key="row.id">
                <td class="stamp"><time :datetime="row.created_at">{{ when(row.created_at) }}</time></td>
                <td class="action"><strong>{{ actions[row.action] || row.action }}</strong><small v-if="row.change">{{ changes[row.change] }}</small></td>
                <td class="target" data-label="对象">
                  <a v-if="(row.action==='device_login' || row.action==='use_reset') && row.target_id" class="link" :href="'#channels?channel_id='+row.target_id" title="查看渠道当前账号">
                    渠道 #{{ row.target_id }} <ArrowRight :size="14"/>
                  </a>
                  <button class="link" v-else-if="row.target_id" @click="focusObject(row.resource, row.target_id)">
                    {{ resources[row.resource] }} #{{ row.target_id }}
                  </button>
                  <template v-else>{{ resources[row.resource] || row.resource }}</template>
                </td>
                <td class="relation" data-label="关联对象">
                  <button class="link" v-if="row.related_id" @click="focusObject(relatedResource(row), row.related_id)">
                    {{ relatedLabel(row) }} #{{ row.related_id }}
                  </button>
                  <span v-else class="muted">—</span>
                </td>
                <td class="outcome">
                  <span v-if="row.change==='reset_unknown'" class="tag pending">待核对 · {{ row.status }}</span>
                  <span v-else-if="row.action==='batch_update' && !row.target_id && success(row)" class="tag">无变更 · {{ row.status }}</span>
                  <span v-else class="tag" :class="success(row) ? 'good' : 'bad'">
                    {{ success(row) ? '成功' : '失败' }} · {{ row.status }}
                  </span>
                </td>
                <td class="right duration">{{ measuredSeconds(row.duration_ms) }}</td>
                <td class="right muted serial">#{{ row.id }}</td>
              </tr>
            </tbody>
          </table>
        </div>
        <div class="pagination">
          <p>共 {{ int(rows.total) }} 条记录</p>
          <select aria-label="每页数量" v-model.number="size" @change="load(1)">
            <option v-for="n in [20,30,50,100]" :value="n" :key="n">{{ n }} 条 / 页</option>
          </select>
          <ElPagination layout="prev, pager, next" :total="rows.total" :current-page="page"
            :page-size="size" :pager-count="5" :disabled="loading" @current-change="load($event, true)" />
        </div>
      </template>
    </section>
  </div>
</template>

<style scoped>
.privacy,.muted,.dates{color:var(--muted);font-size:13px}
.privacy svg{color:var(--primary)}
.audit-filters{display:grid;gap:14px;padding:18px 22px}
.dates,.ranges,.bar{display:flex;align-items:center;gap:14px;flex-wrap:wrap}
.dates .inline{width:min(100%,330px)}
.dates input{font-variant-numeric:tabular-nums}
.ranges{gap:3px}
.ranges button{padding:7px 11px;border-radius:7px}
.ranges button:hover,.ranges button[aria-pressed=true]{color:var(--primary);background:#e9f6f2}
.criteria{display:grid;grid-template-columns:repeat(3,minmax(130px,190px)) auto;gap:12px;justify-content:start}
.records{scroll-margin-top:14px}
.bar{justify-content:space-between;padding:0 22px}
.bar .inline{gap:22px}
.bar button{font-weight:500;color:var(--soft);padding:17px 0 15px;border-bottom:2px solid transparent}
.bar button:hover,.bar button[aria-pressed=true]{color:var(--primary)}
.bar button[aria-pressed=true]{border-color:var(--primary)}
.bar span{display:inline-block;font-size:12px;font-variant-numeric:tabular-nums;border-radius:6px;padding:2px 6px;background:#f2f5f7;margin-left:3px}
.bar button[aria-pressed=true] span{background:#e4f6ef}
.bar span.failures{color:var(--red);background:#fff1f0!important}
.pagination select{width:auto;font-size:13px;height:32px}
.records td{padding-block:12px}
.tag.pending{color:#865b18;background:#fff7e6}
@media(max-width:780px){
  table,tbody{display:block}
  thead{position:absolute;width:1px;height:1px;overflow:hidden;clip-path:inset(50%)}
  tbody tr{display:grid;grid-template-columns:minmax(0,1fr) auto;align-items:center;gap:8px;
    grid-template-areas:'action outcome' 'target target' 'relation relation' 'stamp duration' 'serial serial';
    border-top:1px solid var(--border);padding:16px}
  .records td{border:0;padding:0}
  .action{grid-area:action}
  .outcome{grid-area:outcome;text-align:right}
  .target{grid-area:target}
  .relation{grid-area:relation}
  .target,.relation{display:flex;align-items:center;gap:6px}
  [data-label]::before{content:attr(data-label);color:var(--muted);width:64px}
  .records .link{min-height:24px}
  .stamp{grid-area:stamp}
  .duration{grid-area:duration}
  .serial{grid-area:serial;text-align:left}
  .serial::before{content:'审计编号 '}
  .stamp,.duration,.serial{font-size:12px;color:var(--muted)}
}
@media(max-width:660px){
  .audit-filters{padding:15px;gap:10px}
  .criteria{grid-template-columns:1fr 1fr;gap:9px}
  .dates{gap:8px}
  .dates .inline{width:100%}
  .dates input{padding:0 5px}
  .ranges{width:100%;justify-content:space-between}
  .ranges button{padding:7px 5px}
  .bar{padding:0 14px}
  .bar .inline{gap:14px;flex-wrap:wrap}
  .pagination{padding:12px;justify-content:center}
}
</style>
