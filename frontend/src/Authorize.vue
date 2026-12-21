<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { ArrowRight, Check, CircleAlert, Copy, ExternalLink, KeyRound, LoaderCircle, LogOut, RefreshCw, ShieldCheck, UserRound } from 'lucide-vue-next'
import { remainingTime } from './chatgpt'
import { AuthorizationError, deviceAuth, employeeAuth, modelAccess, secureOrigin, type DeviceLogin, type PersonalChannel } from './employeeAuth'

const secure=secureOrigin(location)
const keyField=ref<HTMLInputElement>()
const codeField=ref<HTMLInputElement>()
// Keep the employee credential outside the component's reactive state.
let key=''
const managing=ref(false)
const saved=ref(false)
const account=ref<PersonalChannel>()
const login=ref<DeviceLogin>()
const removing=ref(false)
const error=ref('')
const notice=ref('')
const countdown=ref('')
const copyStatus=ref('')
const needsRefresh=ref(false)
const steps=computed(()=>managing.value?['验证身份','授权登录','确认绑定']:['获取设备码','官方验证','确认授权'])
const step=computed(()=>login.value?.status==='authorized'?2:login.value || account.value?1:0)
const accessNote=computed(()=>account.value && modelAccess(account.value))
type Action=keyof ReturnType<typeof employeeAuth>
const busy=ref<Action>()
const saving=computed(()=>busy.value==='confirm' || busy.value==='unbind')
let active:AbortController|undefined
let poll:number|undefined
let tick:number|undefined

function loginClient(signal?:AbortSignal) {
  return managing.value?employeeAuth(key,signal):deviceAuth(signal)
}
function interrupt() {
  active?.abort()
  active=undefined
  busy.value=undefined
}
function endLogin(discard=false) {
  window.clearInterval(tick)
  window.clearTimeout(poll)
  const id=login.value?.id
  login.value=undefined
  copyStatus.value=''
  countdown.value=''
  if (discard && id) {
    // An unreachable attempt expires on the server even if this page closes.
    void loginClient().cancel(id,true).catch(()=>{})
  }
}
function clear() {
  interrupt()
  endLogin(true)
  key=''
  if (keyField.value) keyField.value.value=''
  account.value=undefined
  error.value=notice.value=''
  saved.value=managing.value=false
  removing.value=needsRefresh.value=false
}
function manageBinding() {
  clear()
  managing.value=true
}

async function run<T>(action:Action,send:(signal:AbortSignal)=>Promise<T>,done:(value:T)=>void) {
  if (busy.value) return
  const request=new AbortController()
  active=request
  busy.value=action
  error.value=notice.value=''
  const timeout=window.setTimeout(()=>request.abort(),action==='start'?25000:15000)
  try {
    const data=await send(request.signal)
    if (active===request) done(data)
  } catch (e) {
    if (active!==request) return
    const timeoutReached=request.signal.aborted
    const status=e instanceof AuthorizationError ? e.status : 0
    if (!managing.value) {
      if (status===401 || status===403 || status===409) endLogin(true)
    } else if (status===401 || status===403 || !account.value) {
      manageBinding()
    } else if (status===409 || saving.value || action==='account') {
      endLogin(true)
      removing.value=false
      needsRefresh.value=true
    }
    error.value=timeoutReached ? '请求超时，请稍后重试。'
      : e instanceof AuthorizationError ? e.message : '请求未完成，请稍后重试。'
    if (!managing.value && action==='confirm' && !status) {
      error.value='未能确认保存结果，请先联系管理员核对授权记录，避免重复授权。'
      endLogin(true)
    }
    if (needsRefresh.value && status!==409) error.value+='请刷新账号状态，确认当前绑定。'
  } finally {
    window.clearTimeout(timeout)
    if (active===request) {
      active=undefined
      busy.value=undefined
    }
  }
}
function refresh() {
  if (!secure || !managing.value || busy.value || login.value) return
  if (keyField.value) {
    key=keyField.value.value.trim()
    keyField.value.value=''
  }
  void run('account',signal=>employeeAuth(key,signal).account(),data=>{
    account.value=data
    needsRefresh.value=false
  })
}
function updateTime() {
  if (!login.value) return
  const deadline=Date.parse(login.value.expires_at)
  const now=Date.now()
  countdown.value=remainingTime(deadline,now)
  if (now>=deadline && !saving.value && busy.value!=='cancel') {
    interrupt()
    endLogin(true)
    error.value='授权已过期，请重新获取设备码。'
  }
}
function schedule() {
  window.clearTimeout(poll)
  poll=window.setTimeout(checkStatus,2000)
}
function start() {
  const a=account.value
  if (!secure || managing.value && !a || login.value || needsRefresh.value || saved.value) return
  void run('start',signal=>a?employeeAuth(key,signal).start(a.revision):deviceAuth(signal).start(),data=>{
    login.value=data
    tick=window.setInterval(updateTime,1000)
    updateTime()
    if (login.value) schedule()
  })
}
function checkStatus() {
  const job=login.value
  if (!job || job.status!=='waiting' || busy.value) return
  window.clearTimeout(poll)
  void run('status',signal=>loginClient(signal).status(job.id),data=>{
    if (data.status==='failed' || data.status==='expired') {
      endLogin(true)
      error.value=data.status==='expired' ? '授权已过期或已取消，请重新获取设备码。'
        : '登录未完成，请确认账号允许设备码登录后重试。'
      return
    }
    Object.assign(job,data)
    if (data.status==='authorized' || data.reading_quota) job.auth_url=job.user_code=''
    updateTime()
    if (login.value && data.status==='waiting') schedule()
  })
}
function cancel() {
  const job=login.value
  if (!job || saving.value || busy.value==='cancel') return
  interrupt()
  window.clearTimeout(poll)
  void run('cancel',signal=>loginClient(signal).cancel(job.id),()=>{
    endLogin()
    notice.value=account.value?.bound?'已取消本次授权，原有绑定保持不变。':'已取消本次授权。'
  })
}
function confirm() {
  const job=login.value
  if (!job || job.status!=='authorized') return
  if (!managing.value) {
    void run('confirm',signal=>deviceAuth(signal).confirm(job.id),()=>{
      endLogin()
      saved.value=true
    })
    return
  }
  void run('confirm',signal=>employeeAuth(key,signal).confirm(job.id),data=>{
    endLogin()
    account.value=data
    notice.value='已保存你的 ChatGPT 授权。'
  })
}
function unbind() {
  const a=account.value
  if (!a?.bound || !removing.value) return
  void run('unbind',signal=>employeeAuth(key,signal).unbind(a.revision),data=>{
    removing.value=false
    account.value=data
    notice.value='已解除绑定，后续请求不会再使用这个账号。'
  })
}
async function copyCode() {
  const job=login.value
  if (!job?.user_code) return
  try {
    await navigator.clipboard.writeText(job.user_code)
    if (login.value===job) copyStatus.value='已复制设备码，请仅粘贴到官方验证页。'
  } catch {
    if (login.value!==job) return
    codeField.value?.select()
    copyStatus.value='浏览器不允许自动复制，请手动复制设备码。'
  }
}
function resume() {
  if (!document.hidden && !busy.value && login.value?.status==='waiting') {
    updateTime()
    checkStatus()
  }
}
onMounted(()=>{
  window.addEventListener('pagehide',clear)
  document.addEventListener('visibilitychange',resume)
})
onBeforeUnmount(()=>{
  window.removeEventListener('pagehide',clear)
  document.removeEventListener('visibilitychange',resume)
  clear()
})
</script>

<template>
  <main class="portal">
    <div class="wrap">
      <header class="switch-row">
        <div class="brand"><img :src="'/authorize/mark.svg'" alt=""/>YW Gateway</div>
        <button v-if="account" class="link" :disabled="saving" @click="clear"><LogOut/>退出并清空</button>
        <span v-else>员工自助授权</span>
      </header>
      <section class="panel stack">
        <div v-if="!secure" class="notice line" role="alert">
          <CircleAlert/>当前连接未加密。请向管理员索取 HTTPS 授权链接，在受信任的连接中打开。
        </div>
        <template v-else>
          <ol v-if="!saved && (!account?.bound || login)" aria-label="授权进度">
            <li v-for="(label,i) in steps" :key="label" :class="{done:i<step}" :aria-current="step===i?'step':undefined">
              <span><Check v-if="i<step" :size="14"/><template v-else>{{i+1}}</template></span>{{label}}
            </li>
          </ol>
          <div v-if="account || login" class="switch-row identity">
            <strong v-if="account" class="line"><UserRound/>{{account.employee}}</strong>
            <span v-if="login" class="time">剩余 {{countdown}}</span>
            <button v-else-if="!removing && !needsRefresh" class="link" :disabled="!!busy" @click="refresh">
              <RefreshCw :class="{spin:busy==='account'}"/>刷新状态
            </button>
          </div>
          <template v-if="saved">
            <div role="status">
              <h1 class="success"><Check/>授权成功</h1>
              <p>管理员核对账号后会配置使用权限。你可以关闭本页了。</p>
            </div>
            <button class="btn" @click="clear">返回首页</button>
          </template>
          <template v-else-if="!managing && !login">
            <div>
              <h1>授权 ChatGPT 账号</h1>
              <p>获取设备码后，前往官方页面登录，再回到这里确认授权。</p>
            </div>
            <p v-if="notice" class="feedback line" role="status"><Check/>{{notice}}</p>
            <div class="consent line">
              <ShieldCheck/>
              <p>确认后，网关会保存登录凭据。管理员可查看邮箱和套餐，核对后配置使用权限。已有专属绑定不受影响。</p>
            </div>
            <button class="btn primary" :disabled="!!busy" @click="start">
              <LoaderCircle v-if="busy" class="spin"/>
              {{busy?'正在获取设备码…':'获取设备码'}}<ArrowRight v-if="!busy"/>
            </button>
            <button v-if="busy" class="link" @click="clear">取消</button>
            <button v-else class="link" @click="manageBinding">管理已有专属绑定</button>
          </template>
          <form v-else-if="managing && !account" class="stack" autocomplete="off" @submit.prevent="refresh">
            <div>
              <h1>管理已有专属绑定</h1>
              <p>用你本人的员工 Key 验证身份。密钥已轮换时，请使用新 Key。</p>
            </div>
            <label class="field">
              <span>员工密钥</span>
              <div class="with-icon"><KeyRound/>
                <input ref="keyField" type="password" required :disabled="!!busy" autocomplete="off" autocapitalize="none"
                  spellcheck="false" placeholder="粘贴管理员发给你的员工 Key"/>
              </div>
            </label>
            <button class="btn primary" :disabled="!!busy">
              {{busy?'正在验证…':'验证身份'}}<LoaderCircle v-if="busy" class="spin"/><ArrowRight v-else/>
            </button>
            <button type="button" class="link" @click="clear">{{busy?'取消并清空':'返回自助授权'}}</button>
          </form>
          <template v-else-if="needsRefresh">
            <h1>请重新确认绑定状态</h1>
            <button class="btn primary" :disabled="!!busy" @click="refresh"><RefreshCw :class="{spin:busy==='account'}"/>刷新账号状态</button>
          </template>
          <template v-else-if="removing">
            <div>
              <h1>解除 ChatGPT 绑定？</h1>
              <p>网关将停用你的专属渠道，后续请求不会再使用 {{account?.email || '当前账号'}}。恢复使用时需重新授权，并联系管理员启用渠道。</p>
            </div>
            <div class="pair">
              <button class="btn" :disabled="!!busy" @click="removing=false">保留绑定</button>
              <button class="btn destructive" :disabled="!!busy" @click="unbind">{{busy?'正在解绑…':'确认解绑'}}</button>
            </div>
          </template>
          <template v-else-if="login">
            <template v-if="login.status==='authorized'">
              <div><h1>{{managing?'确认绑定账号':'核对 ChatGPT 账号'}}</h1><p>请核对下方邮箱和套餐，确认这是你本人登录的账号。</p></div>
              <div class="account"><strong>{{login.email}}</strong><span>{{login.plan || '未提供套餐'}}</span></div>
              <p v-if="account?.bound" class="notice">确认后将替换 {{account.email || '原账号'}}，后续通过此渠道的请求将使用新账号。</p>
              <p v-else-if="!managing">确认后，网关将保存登录凭据，管理员可查看邮箱和套餐并配置使用权限。</p>
              <button class="btn primary" :disabled="!!busy" @click="confirm">
                <Check/>{{saving?'正在保存…':!managing?'确认授权':account?.bound?'确认替换并绑定':'确认绑定'}}
              </button>
            </template>
            <template v-else-if="login.reading_quota">
              <h1 class="line"><LoaderCircle class="spin"/>正在核实账号信息</h1>
              <p>登录完成。请稍候，核对账号后再确认保存。</p>
            </template>
            <template v-else>
              <div>
                <h1>登录你的 ChatGPT 账号</h1>
                <p>复制设备码，在新标签页完成官方验证。请保留本页，登录成功后回来确认。</p>
              </div>
              <div class="device">
                <input ref="codeField" readonly aria-label="设备码" :value="login.user_code" @focus="codeField?.select()"/>
                <button class="btn" @click="copyCode"><Copy/>复制设备码</button>
              </div>
              <span v-if="copyStatus" role="status" class="feedback">{{copyStatus}}</span>
              <a class="btn primary" :href="login.auth_url" target="_blank" rel="noopener noreferrer"><ExternalLink/>打开官方验证页</a>
              <small>设备码仅限本人使用，请勿转发。只在官方验证页输入本页生成的设备码。</small>
            </template>
            <div class="switch-row">
              <button v-if="error && login.status==='waiting'" class="link" :disabled="!!busy" @click="checkStatus"><RefreshCw/>继续查询</button>
              <span v-else-if="login.status==='waiting'" class="line"><LoaderCircle class="spin"/>等待确认登录</span>
              <button class="link cancel" :disabled="saving || busy==='cancel'" @click="cancel">{{busy==='cancel'?'正在取消…':'取消本次授权'}}</button>
            </div>
          </template>
          <template v-else-if="account">
            <div class="switch-row">
              <h1>我的 ChatGPT 账号</h1>
              <span class="tag" :class="{good:account.bound && !account.needs_reauth,bad:account.needs_reauth}">
                {{account.needs_reauth?'需重新授权':account.bound?'已绑定':'未绑定'}}
              </span>
            </div>
            <p v-if="notice" class="feedback line" role="status"><Check/>{{notice}}</p>
            <div v-if="account.bound" class="account">
              <strong>{{account.email || '已绑定账号'}}</strong><span>{{account.plan || '未提供套餐'}}</span>
            </div>
            <p v-if="accessNote" :class="{notice:account.bound}">{{accessNote}}</p>
            <div v-else class="models">
              <strong>专属渠道的模型</strong>
              <div class="inline"><code v-for="model in account.models" :key="model">{{model}}</code></div>
              <small>同名模型按渠道优先级调用。要指定个人账号，请联系管理员设置独立别名。</small>
            </div>
            <div class="consent line">
              <ShieldCheck/>
              <p>网关电脑上的 Codex 将保存登录凭据，管理员可查看邮箱和套餐、配置模型。持有你名下有效 Key 的人可使用此渠道或管理绑定，请勿共享。</p>
            </div>
            <button class="btn primary" :disabled="!!busy" @click="start">
              <LoaderCircle v-if="busy==='start'" class="spin"/>
              {{busy==='start'?'正在获取设备码…':account.bound?'重新授权或更换账号':'获取设备码'}}<ArrowRight v-if="!busy"/>
            </button>
            <button v-if="account.bound" class="link danger" :disabled="!!busy" @click="removing=true">解除绑定</button>
          </template>
          <p v-if="error" class="notice line" role="alert"><CircleAlert/>{{error}}</p>
        </template>
      </section>
      <footer v-if="secure && managing">
        <small class="line"><ShieldCheck/>{{account?'退出会清除本页的员工 Key 和临时授权信息，已保存的绑定会保留。':'员工 Key 仅在本页内存中使用。请勿粘贴 ChatGPT 密码、Cookie 或网页 Session。'}}</small>
      </footer>
    </div>
  </main>
</template>

<style scoped>
.portal{max-width:none;min-height:100dvh;display:grid;grid-template-columns:minmax(0,1fr);place-items:center;padding:36px 18px;background:radial-gradient(ellipse at top,#ddf2ec,transparent 70%)}
.wrap{width:min(510px,100%);min-width:0;overflow-wrap:anywhere}
header{margin:0 3px 21px;font-size:13px;color:var(--muted)}
.brand{color:var(--ink)}
.panel{padding:clamp(23px,5vw,36px);box-shadow:0 14px 42px #102c3410;border-radius:16px}
.stack{gap:20px}
h1{margin:0;font-size:24px}
h1+p{margin-top:8px}
p{font-size:14px;line-height:1.7;color:var(--soft)}
.line{display:flex;align-items:flex-start;gap:7px}
.line svg{width:17px;height:17px;margin-top:2px}
ol{display:flex;list-style:none;gap:9px;margin:0;padding:0 0 20px;border-bottom:1px solid var(--border)}
li,li span{display:flex;align-items:center;gap:6px}
li{font-size:13px;white-space:nowrap;color:var(--muted)}
li span{justify-content:center;border-radius:50%;width:23px;height:23px;background:#eef2f4;font-weight:600;font-size:12px}
li+li{flex:1}
li+li:before{content:'';height:1px;flex:1;background:var(--border);margin-right:3px}
li[aria-current],li.done{color:var(--primary);font-weight:600}
li[aria-current] span{color:white;background:var(--primary)}
li.done span{background:#e2f6ef}
.identity,.switch-row .line{color:var(--soft);font-size:13px}
.switch-row .line{align-items:center}
.switch-row .line svg{margin:0}
input[type=password],.btn{height:44px}
.destructive{color:white;background:var(--red);border-color:transparent}
.destructive:hover{background:#ab3939}
.account,.device{display:flex;align-items:center;gap:12px;flex-wrap:wrap}
.account{background:#f4f8f8;border-radius:10px;padding:18px;justify-content:space-between}
.account strong{font-size:16px}
.account span,.models code{color:var(--primary-dark);border-radius:6px;padding:3px 8px;font-size:13px;background:#e0f3ed}
.models .inline{flex-wrap:wrap;margin-top:8px}
.models code{overflow-wrap:anywhere;min-width:0}
.consent{padding:13px 15px;background:#eef8f5;color:var(--primary);border-radius:10px}
.consent p,.feedback{font-size:13px}
.feedback{color:var(--primary)}
.success{display:flex;align-items:center;gap:8px;color:var(--primary)}
.time{margin-left:auto;font-variant-numeric:tabular-nums;white-space:nowrap}
.device input[readonly]{height:48px;flex:1;min-width:175px;text-align:center;color:var(--primary-dark);background:#eef8f5;font:600 21px/1.4 Consolas,monospace;letter-spacing:2px}
.device button{flex:auto}
.cancel{margin-left:auto;color:var(--soft)}
footer{margin:17px 6px 0}
footer small{font-size:13px}
@media(max-width:440px){
  .portal{padding:20px 13px}
  .panel{padding:22px 17px}
  h1{font-size:21px}
  .stack{gap:16px}
  ol{gap:4px;padding-bottom:16px}
  li{gap:4px;font-size:12px}
  li span{width:20px;height:20px}
  li+li:before{margin-right:0}
  .brand{font-size:17px}
  .device{display:grid;gap:8px}
}
</style>
