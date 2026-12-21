<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { ElDialog, ElMessage, ElSwitch } from 'element-plus'
import { ExternalLink, Plus, RefreshCw } from 'lucide-vue-next'
import WindowBars from './WindowBars.vue'
import { historical } from './windowTime'
import { api, ask, when, type UsageWindow } from './api'

const props = defineProps<{ now: number; revision: number }>()
const emit = defineEmits<{ headers: [windows: UsageWindow[], startedAt:number] }>()
const accounts = ref<UsageWindow[]>([])
const loading = ref(false)
const failed = ref(false)
const changed = new Map<string,number>()
const working = ref(new Set<string>())
const checkingInvites = ref(new Set<string>())
const adding = ref(false)
const saving = ref(false)
const auto = ref(false)
const refreshing = ref(false)
const freshForm = () => ({ name:'', base_url:'', account_id:'', admin_key:'' })
const form = ref(freshForm())
const active = computed(() => loading.value || refreshing.value || working.value.size > 0 || saving.value)

let alive = true
let revision = 0
let interval: number | undefined
onBeforeUnmount(() => {
  alive = false
  window.clearInterval(interval)
})

async function list() {
  const request = ++revision
  const startedAt = performance.now()
  loading.value = true
  try {
    const rows = await api<UsageWindow[]>('/windows')
    if (request !== revision || !alive) return
    accounts.value = rows.filter(row => row.kind === 'codex' || row.kind === 'sub2api').map(row=>
      (changed.get(row.id) || 0) > startedAt ? accounts.value.find(r=>r.id===row.id) ?? row : row)
    emit('headers',rows.filter(row => row.kind === 'header'),startedAt)
    failed.value = false
  } catch {
    if (request === revision) failed.value = true
  } finally { if (request === revision) loading.value = false }
}
watch(() => props.revision, list, {immediate:true})

function replace(item: UsageWindow) {
  changed.set(item.id,performance.now())
  accounts.value = accounts.value.map(row => row.id === item.id ? item : row)
}

async function query(row: UsageWindow) {
  if (working.value.has(row.id)) return
  working.value.add(row.id)
  try {
    const latest = await api<UsageWindow>('/windows/' + encodeURIComponent(row.id) + '/refresh', 'POST')
    replace(latest)
  } catch (e) {
    replace({ ...row, error: e instanceof Error ? e.message : '查询失败，请稍后重试' })
  } finally { working.value.delete(row.id) }
}

async function queryInvites(row: UsageWindow) {
  if (row.kind !== 'sub2api' || working.value.has(row.id)) return
  working.value.add(row.id)
  checkingInvites.value.add(row.id)
  try {
    const data = await api<UsageWindow>('/windows/' + encodeURIComponent(row.id) + '/invites', 'POST')
    replace(data)
    if (data.invites == null) ElMessage.warning('Sub2API 未提供可邀请人数')
    else ElMessage.success('可邀请人数已更新')
  } catch { /* api reports errors */ } finally {
    checkingInvites.value.delete(row.id)
    working.value.delete(row.id)
  }
}

async function refreshVisible() {
  if (active.value || !alive || document.hidden) return
  refreshing.value = true
  try {
    await list()
    if (failed.value) return
    for (const row of accounts.value) {
      if (!alive || !auto.value || document.hidden) break
      await query(row)
    }
  } finally { refreshing.value = false }
}
watch(auto, enabled => {
  window.clearInterval(interval)
  if (enabled) {
    refreshVisible()
    interval = window.setInterval(refreshVisible, 3 * 60 * 1000)
  }
})

function subBase(url?: string) {
  if (!url) return ''
  try {
    const u = new URL(url)
    const local = ['127.0.0.1', 'localhost', '[::1]'].includes(u.hostname)
    if (u.username || u.password || u.search || u.hash || !(u.protocol === 'https:' || (local && u.protocol === 'http:'))) return ''
    return u.href.replace(/\/+$/, '')
  } catch { return '' }
}
async function add() {
  if (saving.value) return
  const name = form.value.name.trim()
  const base_url = subBase(form.value.base_url.trim())
  const admin_key = form.value.admin_key.trim()
  const account_id = Number(form.value.account_id)
  if (!name || !admin_key) return ElMessage.warning('请填写监测名称和管理 API 密钥')
  if (!Number.isSafeInteger(account_id) || account_id <= 0) return ElMessage.warning('请填写 Sub2API 的数字账号 ID')
  if (!base_url) return ElMessage.warning('请填写本机地址或可信 HTTPS 站点地址，不要包含账号、密码或查询参数')
  saving.value = true
  try {
    const row = await api<UsageWindow>('/windows', 'POST', { name, base_url, account_id, admin_key })
    form.value = freshForm()
    adding.value = false
    if (!accounts.value.some(a => a.id === row.id)) accounts.value.push(row)
    else replace(row)
    ElMessage.success('已添加账号监测')
    if (!row.updated_at && !row.error) await query(row)
  } catch { /* api reports errors */ } finally { saving.value = false }
}

async function remove(row: UsageWindow) {
  if (row.kind !== 'sub2api' || working.value.has(row.id)) return
  if (!await ask('移除账号监测？','将从此网关移除「'+row.name+'」的监测设置。Sub2API 账号和渠道不受影响。','确认移除')) return
  working.value.add(row.id)
  try {
    await api('/windows/'+encodeURIComponent(row.id),'DELETE')
    accounts.value = accounts.value.filter(item => item.id !== row.id)
    ElMessage.success('已移除监测')
  } catch { /* api reports errors */ } finally { working.value.delete(row.id) }
}
</script>

<template>
  <section class="panel account-panel" aria-labelledby="usage-heading">
    <div class="account-head">
      <div>
        <h2 id="usage-heading">独立用量监测</h2>
        <p>仅查看本机 Codex 与 Sub2API 账号额度。接入 ChatGPT 请点上方「新增渠道」。</p>
      </div>
      <div class="controls">
        <label class="auto"><ElSwitch v-model="auto" size="small" aria-label="自动刷新账号用量"/>每 3 分钟刷新</label>
        <button class="btn small" :disabled="active" @click="adding=true"><Plus/>添加 Sub2API 监测</button>
      </div>
    </div>
    <div v-if="failed" class="failed" role="alert">
      账号用量加载失败{{ accounts.length ? '，仍显示上次记录' : '' }}
      <button class="link" :disabled="loading" @click="list">重试</button>
    </div>
    <div class="account-grid titles" aria-hidden="true">
      <span>账号 / 来源</span><span>用量窗口 · 剩余比例 / 距重置</span><span>额度信息</span><span class="right">操作</span>
    </div>
    <div class="account-grid account" v-for="row in accounts" :key="row.id">
      <div class="identity">
        <strong>{{ row.name }}</strong>
        <small v-if="row.kind==='codex'">Codex CLI 登录账号</small>
        <small v-else>Sub2API · #{{ row.account_id }}</small>
        <small v-if="row.plan" class="plan">{{ row.plan }}</small>
      </div>
      <div class="usage">
        <WindowBars :source="row" :now="now"/>
        <small v-if="row.updated_at">{{ historical(row,now) ? '上次采样' : '更新于' }} {{when(row.updated_at)}}</small>
        <small v-else-if="!row.error">{{working.has(row.id) ? '查询中，请稍候…' : '点击查询获取用量'}}</small>
      </div>
      <div class="extra">
        <span v-if="row.credits != null && row.credits !== ''">{{historical(row,now)?'上次点数':'剩余点数'}} <b>{{row.credits}}</b></span>
        <span v-if="row.resets != null">{{historical(row,now)?'上次可用重置次数':'可用重置次数'}} <b>{{row.resets}}</b></span>
        <button v-if="row.kind==='sub2api'" class="link invites" :disabled="loading || refreshing || working.has(row.id)"
          :title="(row.invites_at?'上次查询 '+when(row.invites_at)+' · ':'')+'点击查询可邀请人数，不会发送邀请'"
          :aria-label="'查询 '+row.name+' 可邀请人数'" @click="queryInvites(row)">
          <RefreshCw :class="{spin:checkingInvites.has(row.id)}"/>可邀请 {{ row.invites ?? '—' }}
        </button>
        <span v-else-if="!row.credits && row.resets == null" class="unavailable">—</span>
      </div>
      <div class="actions">
        <button class="link" :disabled="loading || refreshing || working.has(row.id)" :aria-label="'查询 '+row.name+' 用量'" @click="query(row)">
          <RefreshCw :class="{spin:working.has(row.id) && !checkingInvites.has(row.id)}"/>{{working.has(row.id) && !checkingInvites.has(row.id) ? '处理中' : '查询'}}
        </button>
        <template v-if="row.kind==='sub2api'">
          <a class="link" v-if="subBase(row.base_url)" :href="subBase(row.base_url)+'/admin/accounts'" target="_blank" rel="noopener noreferrer" title="在 Sub2API 账号管理中查看重置和邀请选项">前往 Sub2API<ExternalLink/></a>
          <button class="link danger" :disabled="active" @click="remove(row)">移除监测</button>
        </template>
      </div>
      <div v-if="row.error" class="notice problem" role="status">{{row.error}}<span v-if="row.updated_at"> · 用量沿用上次采样</span></div>
    </div>
    <p v-if="!accounts.length && !failed" class="placeholder">{{loading ? '正在读取账号用量…' : '暂无可查询的账号'}}</p>
  </section>
  <ElDialog v-model="adding" title="添加 Sub2API 账号监测" width="520px" :close-on-click-modal="false"
    :close-on-press-escape="!saving" :show-close="!saving" @closed="form=freshForm()" destroy-on-close>
    <form class="stack" @submit.prevent="add">
      <div class="pair">
        <label class="field"><span>监测名称 *</span><input autofocus required placeholder="例如 研发组" maxlength="96" v-model="form.name"/></label>
        <label class="field"><span>账号 ID *</span><input required placeholder="例如 1" type="number" min="1" step="1" v-model="form.account_id"/></label>
      </div>
      <label class="field"><span>Sub2API 站点地址 *</span>
        <input required type="url" v-model="form.base_url" placeholder="https://sub2api.example.com" maxlength="512"/>
        <small>填写本机或可信 HTTPS 地址，不含 /v1。可在
          <a v-if="subBase(form.base_url)" :href="subBase(form.base_url)+'/admin/accounts'" target="_blank" rel="noopener noreferrer">账号管理 <ExternalLink :size="12"/></a>
          <template v-else>账号管理</template>
          查看数字 ID。
        </small>
      </label>
      <label class="field"><span>Sub2API 管理 API 密钥 *</span>
        <input required type="password" v-model="form.admin_key" autocomplete="new-password" placeholder="输入管理 API 密钥"/>
        <small>只接受 adm_sc_ 开头的自定义管理密钥。请仅授予下方查询权限，勿填写员工 Key 或登录密码。</small>
      </label>
      <details class="instructions">
        <summary>如何在 Sub2API 创建只读密钥？</summary>
        <ol>
          <li>依次进入「系统设置 → 安全 → 管理员访问密钥」。</li>
          <li>创建自定义密钥，选择 OpenAI 平台、OAuth 类型和账号所属分组。未分组时勾选「包含未分组账户」。</li>
          <li>授予 <code>openai.quota.read</code>。如需查询可邀请人数，再勾选 <code>openai.referrals.read</code>。</li>
        </ol>
      </details>
      <p class="notice">请核对站点地址。查询时网关会向该站点发送管理密钥，账号监测不影响现有渠道和员工额度。</p>
      <div class="footer">
        <button class="btn" type="button" :disabled="saving" @click="adding=false">取消</button>
        <button class="btn primary" :disabled="saving">{{saving ? '添加中…':'添加监测'}}</button>
      </div>
    </form>
  </ElDialog>
</template>
<style scoped>
.account-panel{margin-top:20px}
.account-head,.controls,.auto,.failed{display:flex;align-items:center;gap:14px;flex-wrap:wrap}
.account-head{justify-content:space-between;padding:18px 22px}
.account-head p{font-size:13px;margin-top:3px}
.auto{gap:7px;font-size:13px;color:var(--soft);cursor:pointer}
.failed{background:#fff5ee;color:#aa5427;padding:8px 22px}
.account-grid{display:grid;grid-template-columns:minmax(124px,1fr) minmax(270px,1.6fr) minmax(100px,.75fr) minmax(110px,.9fr);column-gap:22px;border-top:1px solid #ebeff2;align-items:center;padding:16px 22px}
.titles{font-size:13px;color:var(--muted);background:#f8fafb;padding-block:12px}
.account{row-gap:12px}
.identity,.extra{overflow-wrap:anywhere}
.plan{display:inline-block;background:#e8f4f1;color:var(--primary);padding:2px 6px;border-radius:4px}
.usage small{margin-top:7px}
.extra{display:grid;gap:5px;font-size:12px;color:var(--muted)}
.extra b{font-weight:500;color:var(--ink);font-variant-numeric:tabular-nums}
.invites{min-height:20px;justify-content:flex-start;font-size:12px}
.invites svg{width:13px;height:13px}
.unavailable{color:#94a3af}
.actions{flex-wrap:wrap;gap:0 12px}
.problem{grid-column:1/-1;padding:8px 12px}
.placeholder{padding:18px 22px}
.field a{color:var(--primary)}.field a:hover{text-decoration:underline}
.instructions{font-size:13px;color:var(--soft);line-height:1.75;overflow-wrap:anywhere}
.instructions summary{color:var(--primary);cursor:pointer}
.instructions ol{margin:8px 0 0;padding-left:22px}
@media(max-width:1030px){
  .account-grid{gap:10px 12px;padding-inline:16px;grid-template-columns:minmax(96px,1fr) minmax(248px,1.65fr) minmax(80px,.65fr) minmax(78px,.6fr)}
}
@media(max-width:680px){
  .account-head,.account{padding:16px}
  .titles{display:none}
  .account{grid-template-columns:minmax(0,1fr) auto;gap:12px}
  .identity{grid-area:1/1}
  .usage{grid-area:2/1/3/-1}
  .usage:before{content:'用量窗口 · 剩余比例 / 距重置';font-size:12px;color:var(--muted);display:block;margin-bottom:8px}
  .extra{grid-area:3/1/4/-1;display:flex;gap:10px;flex-wrap:wrap}
  .extra:has(.unavailable){display:none}
  .actions{grid-area:1/2;max-width:145px}
}
</style>
