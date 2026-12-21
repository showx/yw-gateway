<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { CircleCheck, ExternalLink, Copy, RefreshCw, ShieldCheck, LoaderCircle, CircleAlert, Keyboard } from 'lucide-vue-next'
import { api, ask, when, type Channel, type ChannelAuthorization, type ChatGPTSession, type UsageWindow } from './api'
import WindowBars from './WindowBars.vue'
import { authorizationLink, loginAttempt, remainingTime, type LoginMethod } from './chatgpt'
import ManualCallback from './ManualCallback.vue'

const props = defineProps<{ existing?: Channel; saving: boolean; needsReauth?: boolean }>()
const emit = defineEmits<{ change: [auth: ChannelAuthorization] }>()
const savedAccount = computed(() => props.existing?.auth_type === 'chatgpt' ? props.existing : undefined)
const stage = ref<'idle'|'starting'|'restoring'|'waiting'|'paused'|'authorized'|'failed'|'expired'>('idle')
const profile = ref<{email?:string; plan?:string}>({})
const preview = ref<UsageWindow>()
const readingQuota = ref(false)
const clock = ref(Date.now())
const identity = computed(() => stage.value === 'authorized' ? profile.value : savedAccount.value)
const link = ref('')
const method = ref<LoginMethod>('browser')
const userCode = ref('')
const codeField = ref<HTMLInputElement>()
const manualAllowed = ref(false)
const submitting = ref(false)
const submitted = ref(false)
const blocked = ref(false)
const manualCopy = ref(false)
type OtherLogin = {id?:string; channel_id?:number; method?:LoginMethod; expires_at?:string}
const otherLogin = ref<OtherLogin>()
const cancelling = ref(false)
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
function clearLoginDetails() {
  link.value = ''
  userCode.value = ''
  manualAllowed.value = false
  manualCopy.value = false
  submitted.value = false
  submitting.value = false
  blocked.value = false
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
  clearLoginDetails()
  profile.value = {}
  preview.value = undefined
  readingQuota.value = false
  complaint.value = ''
  otherLogin.value = undefined
  cancelling.value = false
  remaining.value = ''
}
async function confirmAbandon() {
  const token = generation
  const ok = await ask('放弃新授权？','当前授权尚未保存。放弃后如需使用该账号，须重新登录。','放弃新授权')
  return ok && token === generation && !props.saving
}
async function cancel() {
  if (props.saving || (stage.value === 'authorized' && !await confirmAbandon())) return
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
// A different tab may be waiting for approval. Let its owner cancel it
// explicitly without exposing its authorization link or accepting its login.
async function findOtherLogin(token:number) {
  try {
    const job = await api<OtherLogin>(route+'pending')
    if (token === generation && job.id && job.expires_at && Date.parse(job.expires_at) > Date.now()) {
      otherLogin.value = job
    }
  } catch { /* The original conflict and retry choices remain visible. */ }
}
async function cancelOtherLogin() {
  const job = otherLogin.value
  if (!job?.id || props.saving || cancelling.value) return
  const token = generation
  cancelling.value = true
  try {
    const channel = job.channel_id ? '渠道 #'+job.channel_id : '新增渠道'
    const mode = job.method==='device' ? '设备码登录' : '浏览器登录'
    const confirmed = await ask('取消未完成授权？',channel+' 的'+mode+'将停止，原页面无法再完成本次登录。已保存的渠道不受影响。','取消未完成授权')
    if (!confirmed || token !== generation) return
    await api(route+encodeURIComponent(job.id)+'?waiting=1','DELETE')
    if (token !== generation) return
    ElMessage.success('已取消未完成授权，可以重新选择登录方式')
    await cancel()
  } catch {
    if (token === generation) {
      otherLogin.value = undefined
      void findOtherLogin(token)
    }
  } finally {
    if (token === generation) cancelling.value = false
  }
}
function tick() {
  const now = Date.now()
  clock.value = now
  remaining.value = remainingTime(expiry, now)
  if (now >= expiry && !props.saving) fail('授权会话已过期，请重新发起授权。',true)
}
function handle(session: ChatGPTSession, token: number, startError = '') {
  if (token !== generation) return
  if (session.status === 'expired') {
    fail(startError || '授权已取消或过期，请重新发起授权。', !startError)
    if (startError.includes('已有授权进行中')) void findOtherLogin(generation)
    return
  }
  if (!session.id || (pendingID && pendingID !== session.id)) return fail('授权会话无效，请重试。')
  pendingID = session.id
  if (session.status === 'failed') return fail(session.error || '登录未完成，请重试。')
  expiry = Date.parse(session.expires_at)
  if (!Number.isFinite(expiry)) return fail('授权会话无效，请重试。')
  timer ??= window.setInterval(tick, 1000)
  tick()
  if (token !== generation) return
  readingQuota.value = !!session.reading_quota
  if (session.status === 'authorized') {
    closePopup()
    profile.value = { email:session.email, plan:session.plan }
    preview.value = session.quota ? { id:'preview', name:'ChatGPT', kind:'codex', ...session.quota } : undefined
    clearLoginDetails()
    stage.value = 'authorized'
    emit('change',{ready:true,id:pendingID,email:session.email,quota:session.quota})
    return
  }
  if (session.status !== 'waiting') return fail('无法确认授权状态，请重试。')
  if (readingQuota.value) {
    closePopup()
    clearLoginDetails()
    stage.value = 'waiting'
    poll = window.setTimeout(() => check(token), 1000)
    return
  }
  if (session.method) {
    if (link.value && session.method !== method.value) return fail('授权方式已变化，请重新发起登录。')
    method.value = session.method
  }
  if (session.callback_submitted) submitted.value = true
  if (session.manual_callback !== undefined) manualAllowed.value = session.manual_callback
  if (session.user_code && method.value === 'device') userCode.value = session.user_code
  if (session.auth_url) {
    link.value = authorizationLink(session.auth_url,method.value)
    if (!link.value) return fail('授权地址无效，已停止打开链接。')
    if (method.value === 'device' && !/^[A-Za-z0-9-]{4,32}$/.test(userCode.value)) return fail('设备码无效，请重新发起登录。')
    if (stage.value === 'starting' && method.value === 'browser') {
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
  stage.value = link.value || submitted.value ? 'waiting' : 'restoring'
  poll = window.setTimeout(() => check(token), 1800)
}
async function check(token: number, startError = '') {
  if (token !== generation) return
  const resume = !pendingID || (!link.value && !submitted.value && !readingQuota.value)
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

async function submitCallback(callback:string) {
  if (stage.value !== 'waiting' || method.value !== 'browser' || !manualAllowed.value ||
      !pendingID || !attempt || submitting.value || submitted.value || props.saving) return
  // Ignore any status request already in flight. Even an accepted callback
  // has to wait for CLI account confirmation before the channel can be saved.
  window.clearTimeout(poll)
  const token = ++generation
  submitting.value = true
  try {
    const state = await api<ChatGPTSession>(route+encodeURIComponent(pendingID)+'/callback','POST',{...target(),callback})
    if (token !== generation) return
    submitted.value = true
    handle(state,token)
  } catch {
    // The callback may have arrived despite a network error. Check before retrying.
    if (token === generation) await check(token)
  } finally {
    if (token === generation) submitting.value = false
  }
}

async function start(next:LoginMethod='browser') {
  if (props.saving || cancelling.value || !['idle','authorized','failed','expired'].includes(stage.value)) return
  if (stage.value === 'authorized' && !await confirmAbandon()) return
  cleanup()
  method.value = next
  const token = generation
  attempt = storage.create()
  stage.value = 'starting'
  emit('change',{ready:false})
  // Reserve a tab inside the click event before awaiting the server. The
  // destination never receives access to the gateway through window.opener.
  if (next === 'browser') try {
    popup = window.open('about:blank','_blank')
    if (popup) {
      popup.opener = null
      popup.document.title = '正在准备 ChatGPT 授权'
      popup.document.body.innerText = '正在打开 ChatGPT 登录页，请稍候…'
    }
  } catch { closePopup() }
  try {
    const session = await api<ChatGPTSession>(route+'start','POST',{...target(),method:next})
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
async function copyCode() {
  if (!userCode.value) return
  try {
    await navigator.clipboard.writeText(userCode.value)
    ElMessage.success('设备码已复制，仅限本人在授权页输入')
  } catch {
    codeField.value?.select()
    ElMessage.warning('无法访问剪贴板，请手动复制设备码')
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
defineExpose({ saved: () => cleanup(true), start: (next:LoginMethod='browser') => { if (stage.value === 'idle' && !attempt) return start(next) } })
</script>

<template>
  <div class="auth-box">
    <div class="summary">
      <ShieldCheck :size="18"/><strong>ChatGPT · Codex 授权</strong>
    </div>
    <div class="status">
      <template v-if="stage==='starting' || stage==='waiting' || stage==='restoring'">
        <div class="line"><LoaderCircle class="spin"/>
          <strong role="status">{{stage==='starting' ? '正在准备授权' : stage==='restoring' ? '正在恢复授权' : readingQuota ? '登录已确认，正在读取余量' : submitted ? '回调已提交，正在确认登录' : method==='device' ? '等待设备码验证' : '等待浏览器授权'}}</strong>
          <time>{{remaining}}</time>
        </div>
        <template v-if="stage==='waiting'">
          <p v-if="readingQuota">通常只需几秒。暂时查不到余量也可以保存渠道。</p>
          <p v-else-if="submitted">正在等待 Codex 确认账号，请保留本窗口，无需重复提交。</p>
          <template v-else-if="method==='device'">
            <p>{{restored ? '已恢复设备码登录。' : ''}}复制设备码，在官方验证页登录自己的账号并输入下方代码。</p>
            <div class="code-row">
              <input ref="codeField" readonly aria-label="设备码" :value="userCode" @focus="codeField?.select()" @keydown.enter.prevent/>
              <button type="button" class="btn small" @click="copyCode"><Copy/>复制设备码</button>
            </div>
            <a class="btn primary open" :href="link" target="_blank" rel="noopener noreferrer"><ExternalLink/>打开官方验证页</a>
            <small>设备码仅限本人使用，请勿转发。若无法验证，请检查 ChatGPT 安全设置和工作区权限。</small>
          </template>
          <template v-else>
            <p>{{restored ? '已恢复上次授权。请继续登录，或重新打开授权页。' : blocked ? '新标签页未打开，请点击下方链接。' : '请在新标签页完成登录，成功后此处会自动更新。'}}</p>
            <div class="links">
              <a class="link" :href="link" target="_blank" rel="noopener noreferrer"><ExternalLink/>打开授权页</a>
              <button type="button" class="link" @click="copyLink"><Copy/>复制授权链接</button>
            </div>
            <input v-if="manualCopy" aria-label="授权链接" readonly :value="link" @keydown.enter.prevent @focus="($event.target as HTMLInputElement).select()"/>
            <small>链接仅供本人在这台电脑使用，请勿转发。</small>
            <ManualCallback v-if="manualAllowed" :login-url="link" :busy="submitting" :submit="submitCallback"/>
            <small v-else>本次登录无法手动回调。如果自动回调失败，请取消授权并选择设备码登录。</small>
          </template>
        </template>
        <button type="button" class="link stop" @click="cancel">取消授权</button>
      </template>
      <template v-else-if="stage==='paused'">
        <div class="line"><CircleAlert/><strong role="status">授权查询已暂停</strong><time>{{remaining}}</time></div>
        <p>暂时无法连接网关。请保留登录页，连接恢复后继续查询。</p>
        <div class="links">
          <button type="button" class="btn small" @click="resume"><RefreshCw/>继续查询</button>
          <button type="button" class="link" @click="cancel">取消授权</button>
        </div>
      </template>
      <template v-else>
        <template v-if="stage==='expired' || stage==='failed'">
          <div class="line danger"><CircleAlert/><strong role="alert">{{stage==='expired' ? '授权超时' : '授权失败'}}</strong></div>
          <p>{{complaint}}</p>
          <div v-if="otherLogin" class="notice other-login">
            <strong>{{otherLogin.channel_id ? '渠道 #'+otherLogin.channel_id : '新增渠道'}} · {{otherLogin.method==='device' ? '设备码登录' : '浏览器登录'}}</strong>
            <div>本次授权有效至 {{when(otherLogin.expires_at)}}（上海时间）</div>
            <button type="button" class="link danger" :disabled="saving || cancelling" @click="cancelOtherLogin">取消未完成授权</button>
          </div>
        </template>
        <template v-else-if="identity">
          <div v-if="needsReauth && stage!=='authorized'" class="line danger"><CircleAlert/><strong>需要重新授权</strong></div>
          <div v-else class="line approved"><CircleCheck/><strong role="status">已授权</strong><span v-if="identity.plan" class="plan">{{identity.plan}}</span></div>
          <div v-if="identity.email" class="email">{{identity.email}}</div>
          <template v-if="stage==='authorized'">
            <div v-if="preview" class="preview">
              <WindowBars :source="preview" :now="clock"/>
              <div class="links" v-if="preview.credits != null || preview.resets != null">
                <small v-if="preview.credits != null">剩余点数 {{preview.credits}}</small>
                <small v-if="preview.resets != null">可用重置次数 {{preview.resets}}</small>
              </div>
            </div>
            <p v-else>暂未读到余量，保存渠道后将自动重试。</p>
          </template>
          <p v-if="stage==='authorized'">{{restored ? '已恢复上次授权。' : ''}}请核对账号并在 {{remaining}} 内保存渠道。</p>
        </template>
        <p v-else>在本机浏览器登录，凭证与本机 Codex CLI 分开保管。无需填写 API Key。</p>
        <div class="choices" v-if="stage!=='authorized'">
          <button type="button" class="btn" :class="{primary:!savedAccount || needsReauth}" :disabled="saving || cancelling" @click="start('browser')">
            <ExternalLink/>{{identity || complaint ? '重新授权' : '使用 ChatGPT 授权'}}
          </button>
          <button type="button" class="btn" :disabled="saving || cancelling" @click="start('device')"><Keyboard/>设备码登录</button>
        </div>
        <small v-if="stage!=='authorized'">浏览器授权支持自动回调和手动填写 Code。端口 1455 被占用时可改用设备码登录。</small>
        <div v-if="stage==='authorized' || (savedAccount && complaint)" class="links">
          <template v-if="stage==='authorized'">
            <button type="button" class="link" :disabled="saving || cancelling" @click="start('browser')"><RefreshCw/>重新授权</button>
            <button type="button" class="link" :disabled="saving || cancelling" @click="start('device')"><Keyboard/>设备码登录</button>
          </template>
          <button v-if="savedAccount" type="button" class="link" :disabled="saving || cancelling" @click="cancel">沿用原账号</button>
        </div>
      </template>
    </div>
    <p class="note">仅限授权者本人在本机使用。支持 Chat Completions 和 Responses 纯文本请求，不支持工具或附件。团队调用请选择 API Key。</p>
  </div>
</template>

<style scoped>
.auth-box{border:1px solid var(--border);border-radius:11px;overflow:hidden}
.summary,.line,.links,.choices,.code-row{display:flex;align-items:center;gap:8px}
.summary{padding:14px 16px 0;color:var(--primary)}
.auth-box p,.auth-box small{font-size:12px;line-height:1.6;overflow-wrap:anywhere}
.status{padding:10px 16px 14px}
.status p,.status small{margin-top:6px;color:var(--soft)}
.status p:first-child{margin-top:0}
.line{font-size:14px;color:var(--soft)}
.line svg{width:17px;height:17px}
.line.approved{color:var(--primary)}
.line.danger{color:var(--red)}
.email{margin-top:6px;font-size:14px;font-weight:600;overflow-wrap:anywhere}
.preview{margin:12px 0 8px;padding:12px;background:#f5f8fa;border-radius:8px}
.preview .links small{margin:0}
.plan{font-size:12px;padding:2px 6px;border-radius:4px;background:#dff7ef;overflow-wrap:anywhere}
.links{gap:4px 16px;flex-wrap:wrap;margin-top:8px}
.other-login{margin-top:10px}
.choices{flex-wrap:wrap;margin:12px 0 8px}
.choices .btn{flex:1 1 auto;padding:0 10px}
.code-row{margin:10px 0}
.code-row input{font:600 18px/1.5 Consolas,monospace;letter-spacing:1.3px;text-align:center;background:#f1f8f6;color:var(--primary-dark)}
.code-row .btn{height:38px}
.open{color:white}
.stop{color:var(--soft);margin-top:6px}
.note{background:#f5f8fa;color:#4f626d;padding:11px 16px}
time{margin-left:auto;font-variant-numeric:tabular-nums}
@media(max-width:420px){
  .code-row{display:grid}
  .code-row .btn{width:100%}
}
</style>
