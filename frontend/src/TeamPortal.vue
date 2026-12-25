<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { ArrowRight, KeyRound, LockKeyhole, LogOut, UserRound } from 'lucide-vue-next'
import { AccessError, loginHash, teamApi, type TeamSession } from './teamPortal'
import TeamPortalTraffic from './TeamPortalTraffic.vue'

const session = ref<TeamSession>()
const httpLAN = location.protocol === 'http:' && !['localhost','127.0.0.1','[::1]'].includes(location.hostname)
const password = ref('')
const newPassword = ref('')
const confirmPassword = ref('')
const editing = ref(false)
const error = ref('')
const busy = ref(false)
const checking = ref(false)
const revision = ref(0)
const changing = computed(()=>session.value?.must_change || editing.value)
const displayName = computed(()=>session.value?.name || session.value?.username)
const scope = computed(()=>JSON.stringify(session.value))
let version = 0

function resetForm() {
  password.value = newPassword.value = confirmPassword.value = ''
  error.value = ''
}
function setSession(next?:TeamSession) {
  resetForm()
  editing.value = false
  session.value = next
}
function returnToLogin(reason: keyof typeof loginHash) {
  setSession()
  location.replace('/' + loginHash[reason])
}
async function refresh(previouslySignedIn = false) {
  if (busy.value || checking.value) return
  const ticket = ++version
  checking.value = true
  try {
    const next = await teamApi<TeamSession>('session')
    if (ticket!==version) return
    if (!next.authenticated) return returnToLogin(previouslySignedIn || session.value ? 'expired' : 'start')
    if (JSON.stringify(next)!==scope.value) setSession(next)
    revision.value++
  } catch (e) {
    if (ticket!==version) return
    setSession()
    error.value = (e as Error).message
  } finally { if (ticket===version) checking.value = false }
}
function accessChanged() {
  // Drop the report and its open detail dialog before checking new permissions.
  version++
  checking.value = false
  setSession()
  void refresh(true)
}
async function submit(logout = false) {
  if (busy.value) return
  error.value = ''
  if (!logout) {
    if ([...newPassword.value.trim()].length<12 || new TextEncoder().encode(newPassword.value).length>72) {
      error.value = '新密码至少 12 个字符，最多 72 字节'
    } else if (newPassword.value===password.value) error.value = '新密码不能与原密码相同'
    else if (newPassword.value!==confirmPassword.value) error.value = '两次输入的新密码不一致'
    if (error.value) return
  }
  const ticket = ++version
  checking.value = false
  busy.value = true
  try {
    if (logout) {
      setSession()
      await teamApi('logout',{})
      if (ticket===version) location.replace('/')
    } else {
      await teamApi('password',{old_password:password.value,password:newPassword.value})
      if (ticket===version) returnToLogin('changed')
    }
  } catch (e) {
    if (ticket!==version) return
    if (!logout && e instanceof AccessError) {
      busy.value = false
      return refresh()
    }
    password.value = ''
    error.value = logout ? '未能确认退出，请检查网络并刷新页面' : (e as Error).message
  } finally { if (ticket===version) busy.value = false }
}
function checkVisible() {
  if (document.visibilityState==='visible' && session.value?.authenticated) void refresh()
}
function clearPage() {
  version++
  checking.value = busy.value = false
  setSession()
}
function restorePage(e:PageTransitionEvent) { if (e.persisted) void refresh() }
let timer:number
onMounted(()=>{
  void refresh()
  timer = window.setInterval(checkVisible,60000)
  document.addEventListener('visibilitychange',checkVisible)
  window.addEventListener('pagehide',clearPage)
  window.addEventListener('pageshow',restorePage)
})
onBeforeUnmount(()=>{
  clearPage()
  clearInterval(timer)
  document.removeEventListener('visibilitychange',checkVisible)
  window.removeEventListener('pagehide',clearPage)
  window.removeEventListener('pageshow',restorePage)
})
</script>

<template>
  <div v-if="!session" class="full-center" aria-live="polite">
    <p>{{ error || (busy ? '正在退出…' : '正在确认登录状态…') }}</p>
    <button class="btn" v-if="error" @click="refresh()" :disabled="checking">重新连接</button>
  </div>
  <div class="entry" v-else-if="changing">
    <form class="panel stack login" @submit.prevent="submit()">
      <div class="brand"><img :src="'/team/mark.svg'" alt=""/>YW Gateway</div>
      <div>
        <h1>{{ session.must_change ? '设置新密码' : '修改密码' }}</h1>
        <p v-if="session.must_change">首次登录需要修改密码。临时密码有效期为 24 小时。</p>
        <p v-else>保存后需使用新密码重新登录。</p>
        <p v-if="httpLAN" class="notice">此连接未加密。请仅在可信内网登录，或向管理员索取 HTTPS 地址。</p>
      </div>
      <label class="field">
        <span>登录账号</span>
        <div class="with-icon"><UserRound/><input name="username" readonly
          autocomplete="username" :value="session.username"/></div>
      </label>
      <label class="field">
        <span>{{ session.must_change?'临时密码':'当前密码' }}</span>
        <div class="with-icon"><LockKeyhole/><input required type="password" v-model="password" name="password"
          autocomplete="current-password" placeholder="请输入密码"/></div>
      </label>
      <label class="field"><span>新密码</span>
        <input name="new-password" required type="password" autocomplete="new-password" v-model="newPassword" placeholder="至少 12 个字符，最多 72 字节"/>
      </label>
      <label class="field"><span>确认新密码</span>
        <input name="confirm-password" required type="password" autocomplete="new-password" v-model="confirmPassword" placeholder="再次输入新密码"/>
      </label>
      <p class="danger" role="alert" v-if="error">{{error}}</p>
      <button class="btn primary" :disabled="busy">{{ busy?'请稍候…':'保存新密码' }}<ArrowRight/></button>
      <div class="actions">
        <button class="link" type="button" v-if="!session.must_change" :disabled="busy" @click="resetForm();editing=false">返回看板</button>
        <button class="link" type="button" :disabled="busy" @click="submit(true)">退出登录</button>
      </div>
    </form>
  </div>
  <div v-else>
    <header>
      <div class="bar">
        <div class="brand"><img :src="'/team/mark.svg'" alt=""/>YW Gateway</div>
        <span class="account" :title="displayName"><UserRound :size="16"/><b>{{displayName}}</b></span>
        <button class="link" @click="resetForm(); editing=true"><KeyRound/>修改密码</button>
        <button class="link" @click="submit(true)"><LogOut/>退出</button>
      </div>
    </header>
    <TeamPortalTraffic :key="scope" :session="session" :revision="revision" :checking="checking"
      @refresh="refresh" @denied="accessChanged"/>
  </div>
</template>

<style scoped>
.entry{min-height:100dvh;display:grid;place-items:center;padding:28px 16px;background:radial-gradient(ellipse at top,#dcf1eb,transparent 70%)}
.login{width:min(416px,100%);padding:clamp(24px,5vw,38px);box-shadow:0 16px 45px #102c3410}
.login .brand{margin-bottom:10px}
.login input,.login .primary{height:44px}
.login p{font-size:13px;overflow-wrap:anywhere}
header{background:white;border-bottom:1px solid var(--border)}
.bar{max-width:1420px;margin:auto;display:flex;align-items:center;gap:22px;padding:15px 34px}
.bar .link{color:var(--soft)}
.bar .link:hover{color:var(--primary)}
.account{margin-left:auto;display:flex;gap:6px;align-items:center;min-width:0}
.account b{overflow:hidden;text-overflow:ellipsis;white-space:nowrap;font-weight:500}
@media(max-width:780px){.bar{padding:12px 15px;gap:14px}.brand{font-size:17px}.brand img{width:30px;height:30px}}
@media(max-width:560px){.bar .brand{margin-right:auto;gap:6px}.account,.bar .link svg{display:none}.bar{gap:12px}}
</style>
