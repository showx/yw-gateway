<script setup lang="ts">
import {ref} from 'vue'
import {Copy,LockKeyhole} from 'lucide-vue-next'
import {ElMessage} from 'element-plus'
import {api,settings,clearSession,copy,passwordCheck} from './api'
import RuntimeStatus from './RuntimeStatus.vue'
const old=ref('')
const password=ref('')
const confirm=ref('')
const busy=ref(false)
async function update() {
  if (busy.value || !passwordCheck(password.value,confirm.value)) return
  busy.value=true
  try {
    await api('/password','POST',{ old_password:old.value,password:password.value })
    clearSession()
    ElMessage.success('密码已修改，请重新登录')
  } catch { /* api reports errors */ } finally {busy.value=false}
}
</script>
<template>
  <div class="page-head"><div><h1>系统设置</h1><p>查看网关连接信息，维护超级管理员密码。</p></div></div>
  <RuntimeStatus/>
  <div class="config-grid">
    <div class="panel pad">
      <h2>运行配置</h2>
      <dl v-if="settings">
        <div><dt>本机 API 地址</dt><dd><code>{{ settings.api_base }}</code><button class="icon-btn" aria-label="复制本机地址" @click="copy(settings.api_base)"><Copy/></button></dd></div>
        <div><dt>局域网 API 地址</dt><dd><template v-if="settings.lan_enabled && settings.lan_base"><code>{{settings.lan_base}}</code><button class="icon-btn" aria-label="复制局域网地址" @click="copy(settings.lan_base)"><Copy/></button></template>
          <span v-else>未启用</span></dd></div>
        <div><dt>服务端口</dt><dd>{{settings.port}}</dd></div>
        <div><dt>计费时区</dt><dd>{{settings.timezone}}</dd></div>
        <div><dt>每人最大并发</dt><dd>{{settings.concurrency}}</dd></div>
        <div><dt>请求超时</dt><dd>{{settings.timeout}} 秒</dd></div>
        <div><dt>网关版本</dt><dd>{{settings.version}}</dd></div>
      </dl>
      <div class="empty" v-else>未读取到配置，请刷新重试。</div>
      <p class="hint">修改本机 config.yaml 文件并重启网关后，配置才会生效。</p>
      <p v-if="settings?.lan_base?.startsWith('http://')" class="notice">当前使用 HTTP，请仅在可信内网分发员工 API 地址。配置证书后可在 config.yaml 中启用 lan_tls。</p>
    </div>
    <div class="panel pad">
      <h2>修改超级管理员密码</h2>
      <form class="stack" @submit.prevent="update">
        <input hidden value="admin" autocomplete="username"/>
        <label class="field"><span>当前密码</span><input required type="password" autocomplete="current-password" v-model="old"/></label>
        <label class="field"><span>新密码</span><input required type="password" autocomplete="new-password" placeholder="至少 12 个字符，最多 72 字节" v-model="password"/></label>
        <label class="field"><span>确认新密码</span><input required type="password" autocomplete="new-password" v-model="confirm"/></label>
        <p>修改后，所有超级管理员会话都需要重新登录。团队工作台账号不受影响。</p>
        <button class="btn primary" :disabled="busy"><LockKeyhole/>修改密码</button>
      </form>
    </div>
  </div>
</template>
<style scoped>
.config-grid{display:grid;grid-template-columns:1.35fr 1fr;gap:20px;align-items:start}
dl{margin:12px 0 18px}
dl>div{display:flex;align-items:center;justify-content:space-between;gap:8px;flex-wrap:wrap;border-bottom:1px solid var(--border);min-height:55px;padding:12px 0}
dt{color:var(--muted)}
dd{display:flex;align-items:center;gap:3px;margin:0;word-break:break-all}
form{margin-top:24px}
.notice{margin-top:14px}
@media(max-width:1100px){.config-grid{grid-template-columns:1fr}}
</style>
