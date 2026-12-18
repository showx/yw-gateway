<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { CircleCheck, ExternalLink, Copy, RefreshCw, ShieldCheck, LoaderCircle, CircleAlert } from 'lucide-vue-next'
import { api, type Channel, type ChannelAuthorization, type ChatGPTSession } from './api'
import { authorizationLink, loginAttempt, remainingTime } from './chatgpt'

const props = defineProps<{ existing?: Channel; saving: boolean; needsReauth?: boolean }>()
const emit = defineEmits<{ change: [auth: ChannelAuthorization] }>()
const savedAccount = computed(() => props.existing?.auth_type === 'chatgpt' ? props.existing : undefined)
const stage = ref<'idle'|'starting'|'restoring'|'waiting'|'paused'|'authorized'|'failed'|'expired'>('idle')
const profile = ref<{email?:string; plan?:string}>({})
const identity = computed(() => stage.value === 'authorized' ? profile.value : savedAccount.value)
const link = ref('')
const blocked = ref(false)
const manualCopy = ref(false)
const complaint = ref('')
const remaining = ref('')
const route = '/oauth/chatgpt/'
const channelID = props.existing?.id || 0
const storage = loginAttempt(channelID)
let attempt = storage.read()
const target = () => ({ channel_id:channelID, attempt })
const restored = ref(false)
let expiry = 0
let generation = 0
let pendingID = ''
let timer: number | undefined
let poll: number | undefined
let popup: Window | null = null

// A normal editor dismissal abandons the attempt, even during startup.
function discard(id: string) {
  if (!id) return
  void fetch('/admin/api' + route + encodeURIComponent(id), {
    method:'DELETE', body:'{}', headers:{ 'Content-Type':'application/json' },
    credentials:'same-origin', keepalive:true
  }).catch(() => { /* An unreachable session expires automatically. */ })
}
function closePopup() {
  try { if (popup && !popup.closed) popup.close() } catch { /* Cross-origin isolation can sever the reference. */ }
  popup = null
}
function cleanup(consumed = false) {
  generation++
  window.clearInterval(timer)
  window.clearTimeout(poll)
  closePopup()
  if (!consumed) discard(pendingID)
  storage.forget(attempt)
  attempt = ''
  restored.value = false
  timer = undefined
  pendingID = ''
  link.value = ''
  manualCopy.value = false
  profile.value = {}
  complaint.value = ''
  remaining.value = ''
}
function cancel() {
  cleanup()
  stage.value = 'idle'
  emit('change',{ready:!!savedAccount.value})
}
function fail(message: string, expired = false) {
  cleanup()
  stage.value = expired ? 'expired' : 'failed'
  complaint.value = message
  emit('change',{ready:false})
}
function tick() {
  const now = Date.now()
  remaining.value = remainingTime(expiry, now)
  if (now >= expiry && !props.saving) fail('授权会话已过期，请重新发起授权。',true)
}
function handle(session: ChatGPTSession, token: number, startError = '') {
  if (token !== generation) return
  if (session.status === 'expired') return fail(startError || '授权已取消或过期，请重新发起授权。', !startError)
  if (!session.id || (pendingID && pendingID !== session.id)) return fail('授权会话无效，请重试。')
  pendingID = session.id
  if (session.status === 'failed') return fail(session.error || '登录未完成，请重试。')
  expiry = Date.parse(session.expires_at)
  if (!Number.isFinite(expiry)) return fail('授权会话无效，请重试。')
  timer ??= window.setInterval(tick, 1000)
  tick()
  if (token !== generation) return
  if (session.status === 'authorized') {
    closePopup()
    profile.value = { email:session.email, plan:session.plan }
    link.value = ''
    stage.value = 'authorized'
    emit('change',{ready:true,id:pendingID,email:session.email})
    return
  }
  if (session.status !== 'waiting') return fail('无法确认授权状态，请重试。')
  if (session.auth_url) {
    link.value = authorizationLink(session.auth_url)
    if (!link.value) return fail('授权地址无效，已停止打开链接。')
    if (stage.value === 'starting') {
      blocked.value = !popup || popup.closed
      try {
        if (popup && !popup.closed) popup.location.replace(link.value)
      } catch {
        closePopup()
        blocked.value = true
      }
    }
  }
  // A reload may arrive while Codex is still starting up.
  stage.value = link.value ? 'waiting' : 'restoring'
  poll = window.setTimeout(() => check(token), 1800)
}
async function check(token: number, startError = '') {
  if (token !== generation) return
  const resume = !pendingID || !link.value
  try {
    const session = resume
      ? await api<ChatGPTSession>(route+'resume','POST',target())
      : await api<ChatGPTSession>(route+encodeURIComponent(pendingID))
    if (token !== generation) {
      if (resume) discard(session.id)
      return
    }
    handle(session,token,startError)
  } catch {
    if (token !== generation) return
    // Do not destroy the login just because a status request failed.
    stage.value = 'paused'
    emit('change',{ready:false})
  }
}
function resume() {
  if (!attempt || props.saving || (stage.value !== 'idle' && stage.value !== 'paused')) return
  stage.value = 'restoring'
  restored.value = true
  emit('change',{ready:false})
  void check(generation)
}

async function start() {
  if (props.saving || !['idle','authorized','failed','expired'].includes(stage.value)) return
  cleanup()
  const token = generation
  attempt = storage.create()
  stage.value = 'starting'
  emit('change',{ready:false})
  // Reserve a tab inside the click event before awaiting the server. The
  // destination never receives access to the gateway through window.opener.
  try {
    popup = window.open('about:blank','_blank')
    if (popup) {
      popup.opener = null
      popup.document.title = '正在准备 ChatGPT 授权'
      popup.document.body.innerText = '正在打开 ChatGPT 登录页，请稍候…'
    }
  } catch { closePopup() }
  try {
    const session = await api<ChatGPTSession>(route+'start','POST',target())
    if (token !== generation) { discard(session.id); return }
    handle(session,token)
  } catch (e) {
    if (token !== generation) return
    closePopup()
    stage.value = 'restoring'
    restored.value = true
    // The server may have started a login even when its response was lost.
    await check(token, e instanceof Error ? e.message : '无法启动授权，请重试。')
  }
}
async function copyLink() {
  try {
    await navigator.clipboard.writeText(link.value)
    ElMessage.success('已复制授权链接，仅限本机本人使用')
  } catch { manualCopy.value = true }
}
onMounted(() => {
  resume()
  window.addEventListener('online',resume)
})
onBeforeUnmount(() => {
  window.removeEventListener('online',resume)
  cleanup(props.saving)
})
defineExpose({ saved: () => cleanup(true), start: () => { if (stage.value === 'idle' && !attempt) return start() } })
</script>

<template>
  <div class="auth-box">
    <div class="summary">
      <ShieldCheck :size="19"/>
      <div>
        <strong>ChatGPT · Codex 授权</strong>
        <p>在本机浏览器登录，凭证与本机 Codex CLI 分开保管。无需填写 API Key。</p>
      </div>
    </div>
    <div class="status" aria-live="polite">
      <template v-if="stage==='starting' || stage==='waiting' || stage==='restoring'">
        <div class="line"><LoaderCircle class="spin"/><strong>{{ stage==='starting' ? '正在准备授权' : stage==='restoring' ? '正在恢复授权' : '等待浏览器授权' }}</strong><time>{{remaining}}</time></div>
        <template v-if="stage==='waiting'">
          <p>{{ restored ? '已恢复上次授权。请继续登录，或重新打开授权页。' : blocked ? '新标签页未打开，请点击下方链接。' : '请在新标签页完成登录，成功后此处会自动更新。' }}</p>
          <div class="links">
            <a class="link" :href="link" target="_blank" rel="noopener noreferrer"><ExternalLink/>打开授权页</a>
            <button type="button" class="link" @click="copyLink"><Copy/>复制授权链接</button>
          </div>
          <input v-if="manualCopy" aria-label="授权链接" readonly :value="link" @focus="($event.target as HTMLInputElement).select()"/>
          <small>链接仅供本人在这台电脑使用，请勿转发。</small>
        </template>
        <button type="button" class="link stop" @click="cancel">取消授权</button>
      </template>
      <template v-else-if="stage==='paused'">
        <div class="line"><CircleAlert/><strong>授权查询已暂停</strong><time>{{remaining}}</time></div>
        <p>暂时无法连接网关。请保留登录页，连接恢复后继续查询。</p>
        <div class="links">
          <button type="button" class="btn small" @click="resume"><RefreshCw/>继续查询</button>
          <button type="button" class="link" @click="cancel">取消授权</button>
        </div>
      </template>
      <template v-else-if="stage==='expired' || stage==='failed'">
        <div class="line danger"><CircleAlert/><strong>{{stage==='expired' ? '授权超时' : '授权失败'}}</strong></div>
        <p>{{complaint}}</p>
        <div class="links">
          <button type="button" class="btn small" @click="start"><RefreshCw/>重新授权</button>
          <button v-if="savedAccount" type="button" class="link" @click="cancel">沿用原账号</button>
        </div>
      </template>
      <template v-else-if="identity">
        <div v-if="needsReauth && stage!=='authorized'" class="line danger"><CircleAlert/><strong>需要重新授权</strong></div>
        <div v-else class="line approved"><CircleCheck/><strong>已授权</strong><span v-if="identity.plan" class="plan">{{identity.plan}}</span></div>
        <div v-if="identity.email" class="email">{{identity.email}}</div>
        <p v-if="stage==='authorized'">{{ restored ? '已恢复上次授权。' : '' }}请核对账号并在 {{remaining}} 内保存渠道。</p>
        <div class="links">
          <button type="button" class="link" :disabled="saving" @click="start"><RefreshCw/>重新授权</button>
          <button v-if="stage==='authorized' && savedAccount" type="button" class="link" :disabled="saving" @click="cancel">沿用原账号</button>
        </div>
      </template>
      <button v-else type="button" class="btn primary start" @click="start"><ExternalLink/>使用 ChatGPT 授权</button>
    </div>
    <p class="note">仅限授权者本人在本机使用。支持 Chat Completions 和 Responses 纯文本请求，不支持工具或附件。此渠道不向局域网员工开放，团队调用请选择 API Key。</p>
  </div>
</template>

<style scoped>
.auth-box{border:1px solid var(--border);border-radius:11px;overflow:hidden}
.summary,.line,.links{display:flex;align-items:center;gap:8px}
.summary{align-items:flex-start;padding:15px 16px 0;color:var(--primary)}
.summary p{margin-top:4px}
.auth-box p,.auth-box small{font-size:12px;line-height:1.6;overflow-wrap:anywhere}
.status{padding:14px 16px}
.status p{margin-top:6px;color:var(--soft)}
.line{font-size:14px;color:var(--soft)}
.line svg{width:17px;height:17px}
.line.approved{color:var(--primary)}
.line.danger{color:var(--red)}
.email{margin-top:6px;font-size:14px;font-weight:600;overflow-wrap:anywhere}
.plan{font-size:12px;padding:2px 6px;border-radius:4px;background:#dff7ef;overflow-wrap:anywhere}
.links{gap:16px;flex-wrap:wrap;margin-top:8px}
.start{width:100%}
.stop{color:var(--soft);margin-top:6px}
.note{background:#f5f8fa;color:#4f626d;padding:11px 16px}
time{margin-left:auto;font-variant-numeric:tabular-nums}
</style>
