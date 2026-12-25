<script setup lang="ts">
import { ref, computed } from 'vue'
import { ArrowRight, EyeOff, Eye, LockKeyhole, ShieldCheck, UserRound } from 'lucide-vue-next'
import { api, session, passwordCheck, type Session } from './api'
import { loginNotice } from './teamPortal'

// A reporting administrator also has role "admin". Only a console response
// may populate the privileged session used by the dashboard and its polls.
type LoginResult = (Session & {portal:'console'}) | {portal:'team'}
const setup = computed(() => session.value?.setup)
const insecure = !window.isSecureContext
const notice = loginNotice(location.hash)
if (notice) history.replaceState(null, '', '#dashboard')
const pending = ref(false)
const username = ref(setup.value ? 'admin' : '')
const password = ref('')
const confirm = ref('')
const reveal = ref(false)
async function submit() {
  if (pending.value || !username.value.trim() || (setup.value && !passwordCheck(password.value, confirm.value))) return
  pending.value = true
  try {
    const result = await api<LoginResult>(setup.value ? '/setup' : '/login', 'POST', {
      username: username.value.trim(), password: password.value,
    })
    password.value = ''
    confirm.value = ''
    if (result.portal === 'team') location.replace('/team/')
    else if (result.portal === 'console') session.value = result
  } catch { /* api reports errors */ } finally { pending.value = false }
}
</script>
<template>
  <div class="auth">
    <aside class="art-panel">
      <div class="brand"><img src="/mark.svg" alt="" /> YW Gateway</div>
      <div class="auth-head">
        <p>AI GATEWAY</p>
        <h1>团队模型网关</h1>
        <div>统一分配密钥，按人管理用量。</div>
      </div>
      <svg viewBox="0 0 640 440" class="waves" preserveAspectRatio="xMidYMax slice" aria-hidden="true">
        <defs>
          <linearGradient id="wave" x1="0%" y1="0%" x2="95%" y2="0%">
            <stop offset="0" stop-color="#0b746b"/>
            <stop offset=".48" stop-color="#76f7bc"/>
            <stop offset="1" stop-color="#259caa"/>
          </linearGradient>
        </defs>
        <g fill="none" stroke="url(#wave)">
          <path v-for="i in 44" :key="i" :opacity="1-i/61" :d="'M -50 '+(i*5+32)+' C 220 '+(i*3+105)+' 195 '+(380-i*4)+' 398 '+(228-i*2.7)+' S 565 '+(50+i*3)+' 710 '+(150+i*5)" />
        </g>
      </svg>
      <div class="art-footer"><ShieldCheck :size="17"/> 仅限授权人员访问</div>
    </aside>
    <div class="auth-form">
      <div class="brand compact"><img src="/mark.svg" alt="" />YW Gateway</div>
      <div v-if="session?.setup_blocked" class="form-intro">
        <h2>网关尚未初始化</h2>
        <p>请先在网关电脑上设置超级管理员密码，然后刷新本页登录。</p>
        <a class="link" href="/">返回首页 <ArrowRight/></a>
      </div>
      <form v-else @submit.prevent="submit">
        <div class="form-intro">
          <h2>{{ setup ? '设置超级管理员密码' : '登录后台' }}</h2>
          <p v-if="setup">首次启用网关，请为超级管理员设置登录密码。</p>
          <p v-else role="status">{{ notice || '登录后将根据账号权限自动进入对应工作台。' }}</p>
          <p v-if="insecure" class="notice">当前连接使用 HTTP，密码和管理数据会明文传输。请仅在可信内网登录，建议使用 HTTPS 地址。</p>
        </div>
        <label class="field"><span>登录账号</span>
          <div class="with-icon"><UserRound/><input v-model="username" name="username" required :readonly="setup"
            autocomplete="username" autocapitalize="none" spellcheck="false" maxlength="48" placeholder="请输入账号" /></div>
        </label>
        <label class="field"><span>{{ setup ? '设置密码' : '密码' }}</span>
          <div class="with-icon">
            <LockKeyhole/><input required v-model="password" :type="reveal ? 'text':'password'" name="password"
              :placeholder="setup ? '至少 12 个字符，最多 72 字节' : '请输入密码'" :autocomplete="setup ? 'new-password' : 'current-password'" />
            <button type="button" class="icon-btn" :aria-label="reveal ? '隐藏密码' : '显示密码'" @click="reveal = !reveal">
              <EyeOff v-if="reveal"/><Eye v-else/>
            </button>
          </div>
        </label>
        <label v-if="setup" class="field"><span>确认密码</span>
          <div class="with-icon"><LockKeyhole/><input required v-model="confirm" :type="reveal ? 'text':'password'" placeholder="再次输入密码" name="confirm" autocomplete="new-password" /></div>
        </label>
        <button class="btn primary submit-auth" :disabled="pending || !username.trim()">{{ pending ? '请稍候…' : setup ? '完成设置并进入' : '登录' }} <ArrowRight/></button>
        <a class="link" href="/">返回首页 <ArrowRight/></a>
      </form>
    </div>
  </div>
</template>
<style scoped>
.auth{min-height:100dvh;display:grid;grid-template-columns:45% 55%;background:#fff}
.art-panel{color:white;position:relative;overflow:hidden;padding:7vh 5vw;isolation:isolate;background:radial-gradient(ellipse at 86% 76%,#135847,transparent 58%),linear-gradient(140deg,#102b34,#08252a)}
.art-panel:before{content:'';position:absolute;inset:0;background-image:radial-gradient(#93dbc85a .65px,transparent 1px);background-size:22px 22px;z-index:-1;mask-image:linear-gradient(145deg,transparent 25%,#000)}
.auth-head{margin-top:calc(16vh - 34px)}
.auth-head p{font-size:12px;letter-spacing:3.2px;font-weight:600;color:#6be1bc}
.auth-head h1{font-size:clamp(34px,3.8vw,60px);letter-spacing:1px;margin:12px 0}
.auth-head div{color:#c1d6d3;font-size:clamp(15px,1.3vw,20px)}
.waves{position:absolute;inset:auto 0 0;width:100%;height:50%;z-index:-1}
.art-footer{position:absolute;bottom:6vh;color:#c0d8d6;font-size:13px;display:flex;align-items:center;gap:7px}
.auth-form{width:min(380px,85%);align-self:center;justify-self:center;padding:32px 0}
.compact{display:none}
.field{margin-bottom:20px}
.with-icon input:not([type=checkbox]){height:46px;padding:0 40px}
.form-intro{margin-bottom:32px}
.form-intro h2{margin-bottom:8px;font-size:28px;letter-spacing:-.3px}
.form-intro .notice,.form-intro .link{margin-top:16px}
.with-icon>svg{left:14px}
.with-icon button{position:absolute;right:7px;top:7px}
.submit-auth{width:100%;height:46px;margin-top:8px;font-size:15px}
@media(max-width:780px){
  .art-panel{display:none}.auth{display:grid;grid-template-columns:100%}.compact{display:flex;margin-bottom:50px}
}
</style>
