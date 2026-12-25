<script setup lang="ts">
import {computed,ref,watch} from 'vue'
import {Copy,LockKeyhole,RotateCcw,Save} from 'lucide-vue-next'
import {ElMessage,ElSwitch} from 'element-plus'
import {api,settings,clearSession,copy,passwordCheck,validSessionHours,type ResponsesBodyLimit,type ChatGPTOutputLimit} from './api'
import RuntimeStatus from './RuntimeStatus.vue'
import CodexCLI from './CodexCLI.vue'
import TrafficPolicy from './TrafficPolicy.vue'
import { progressThresholds, timeoutClasses } from './activeRequests'
import { lanChatAddresses } from './usageAccess'

const chat=computed(()=>lanChatAddresses(settings.value))
const timeouts=computed(()=>settings.value?.timeout_policy)
const limit=computed(()=>settings.value?.responses_body)
const draft=ref<number | ''>('')
const saving=ref(false)
const valid=computed(()=>typeof draft.value==='number' && Number.isInteger(draft.value) && draft.value>=1 && draft.value<=512)
watch(limit, value=>{ draft.value=value?.max_mib ?? '' }, {immediate:true})
async function saveLimit(useConfig=false) {
  if (!limit.value || saving.value || (!useConfig && (!valid.value || draft.value===limit.value.max_mib))) return
  saving.value=true
  try {
    const result=await api<ResponsesBodyLimit>('/settings/responses','PUT',
      useConfig ? {use_config:true} : {max_mib:draft.value})
    if (!settings.value) return
    settings.value.responses_body=result
    ElMessage.success('新请求的上限已设为 '+result.max_mib+' MiB')
  } catch { /* api reports errors */ } finally { saving.value=false }
}

const output=computed(()=>settings.value?.chatgpt_output)
const outputEnabled=ref(false)
const outputDraft=ref<number | ''>('')
const outputSaving=ref(false)
const outputKiB=computed(()=>outputEnabled.value ? outputDraft.value : 0)
const outputChanged=computed(()=>outputKiB.value!==output.value?.max_kib)
const outputInRange=computed(()=>typeof outputDraft.value==='number'
  && Number.isInteger(outputDraft.value) && outputDraft.value>=1 && outputDraft.value<=16384)
const outputValid=computed(()=>!outputEnabled.value || outputInRange.value)
watch(output, value=>{
  if (!value) return
  outputEnabled.value=value.max_kib>0
  if (outputEnabled.value || !outputInRange.value) outputDraft.value=value.max_kib || value.config_kib || 256
}, {immediate:true})
function outputLabel(kib:number) {
  return kib ? kib+' KiB' : '不额外截断'
}
async function saveOutput(useConfig=false) {
  if (!output.value || outputSaving.value || (!useConfig && (!outputValid.value || !outputChanged.value))) return
  outputSaving.value=true
  try {
    const result=await api<ChatGPTOutputLimit>('/settings/chatgpt-output','PUT',
      useConfig ? {use_config:true} : {max_kib:outputKiB.value})
    if (!settings.value) return
    settings.value.chatgpt_output=result
    ElMessage.success(result.max_kib ? 'ChatGPT 默认回复上限已设为 '+outputLabel(result.max_kib) : '网关默认不再额外截断 ChatGPT 回复')
  } catch { /* api reports errors */ } finally { outputSaving.value=false }
}

const sessionHours=computed(()=>settings.value?.session_hours)
const sessionDraft=ref<number | ''>('')
const sessionSaving=ref(false)
const sessionValid=computed(()=>validSessionHours(sessionDraft.value))
const sessionChanged=computed(()=>sessionDraft.value!==sessionHours.value)
watch(sessionHours, hours=>{ sessionDraft.value=hours ?? '' }, {immediate:true})
function sessionDuration(hours:number) {
  if (hours<24) return hours+' 小时'
  return Math.floor(hours/24)+' 天'+(hours%24 ? ' '+hours%24+' 小时' : '')
}
async function saveSessionHours() {
  if (sessionSaving.value || !sessionValid.value || !sessionChanged.value) return
  sessionSaving.value=true
  try {
    const result=await api<{session_hours:number}>('/settings/session','PUT',{session_hours:sessionDraft.value})
    if (!settings.value) return
    settings.value.session_hours=result.session_hours
    ElMessage.success('登录有效期已设为 '+sessionDuration(result.session_hours)+'，下次登录时生效')
  } catch { /* api reports errors */ } finally { sessionSaving.value=false }
}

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
  <div class="page-head"><div><h1>系统设置</h1><p>查看网关状态，管理请求限制、用量告警、登录有效期和超级管理员密码。</p></div></div>
  <RuntimeStatus/>
  <section v-if="timeouts && settings" class="panel pad timeouts" aria-labelledby="timeout-title">
    <div class="switch-row">
      <h2 id="timeout-title">请求超时与进展提醒</h2>
      <a class="link" href="#logs?status=pending">查看活动请求</a>
    </div>
    <div class="budgets">
      <div v-for="(name,key) in timeoutClasses" :key="key">
        <span>{{name}}</span><strong>{{key==='default' ? settings.timeout : timeouts[key]}} 秒</strong>
      </div>
    </div>
    <p class="hint">{{progressThresholds(timeouts)}}。提醒不会中断请求。各项时长可在网关电脑的 config.yaml 修改，重启后生效。</p>
  </section>
  <TrafficPolicy/>
  <CodexCLI/>
  <section v-if="limit" class="panel pad body-limit" aria-labelledby="limit-title">
    <div>
      <div class="inline limit-title">
        <h2 id="limit-title">中转请求体上限</h2>
        <span class="tag" role="status">当前 {{limit.max_mib}} MiB · {{limit.overridden?'后台设置':'配置文件'}}</span>
      </div>
      <p class="hint">适用于 Responses、上下文压缩、独立搜索、图片和生图 MCP 请求，包含历史消息、工具结果和内嵌图片。其他接口仍为 16 MiB。</p>
      <p class="hint">保存后立即用于新请求，重启后保留。上游可能另有限制。</p>
    </div>
    <form @submit.prevent="saveLimit()" :aria-busy="saving">
      <div class="inline edit-limit">
        <label for="responses-max">单次上限</label>
        <input id="responses-max" type="number" min="1" max="512" step="1" required v-model.number="draft"
          :disabled="saving" aria-describedby="limit-range" :aria-invalid="!valid"/>
        <span>MiB</span>
        <button class="btn primary" :disabled="saving || !valid || draft===limit.max_mib">
          <Save/>{{saving?'保存中…':'保存上限'}}
        </button>
      </div>
      <div class="inline limit-meta">
        <small id="limit-range" :class="{danger:!valid}">{{valid?'范围 1–512 MiB':'请输入 1–512 的整数'}}</small>
        <button v-if="limit.overridden" type="button" class="link" :disabled="saving" @click="saveLimit(true)">
          <RotateCcw/>恢复配置文件值（{{limit.config_mib}} MiB）
        </button>
      </div>
    </form>
  </section>
  <section v-if="output" class="panel pad body-limit wide-limit" aria-labelledby="output-title">
    <div>
      <div class="inline limit-title">
        <h2 id="output-title">ChatGPT 默认回复上限</h2>
        <span class="tag" role="status">当前 {{outputLabel(output.max_kib)}} · {{output.overridden?'后台设置':'配置文件'}}</span>
        <span v-if="outputChanged" class="tag pending" role="status">修改未保存</span>
      </div>
      <p class="hint">适用于 ChatGPT 渠道的 Chat Completions 和简单文本提示，按 UTF-8 字节计算。Codex 原生 Responses 和工具调用不受此项限制。</p>
      <p class="hint">客户端指定上限时以客户端为准。上游限制和对应场景的请求超时仍然生效。</p>
      <p class="hint">保存后立即用于新请求，重启后保留。较长回复可能增加用量。</p>
    </div>
    <form @submit.prevent="saveOutput()" :aria-busy="outputSaving">
      <div class="inline edit-limit">
        <span>启用上限</span>
        <ElSwitch aria-label="启用 ChatGPT 默认回复上限" v-model="outputEnabled" :disabled="outputSaving"/>
        <div v-if="outputEnabled" class="inline">
          <input type="number" min="1" max="16384" step="1" required v-model.number="outputDraft"
            :disabled="outputSaving" aria-label="ChatGPT 默认回复上限（KiB）" aria-describedby="output-range" :aria-invalid="!outputValid"/>
          <span>KiB</span>
        </div>
        <span v-else>不额外截断</span>
        <button class="btn primary" :disabled="outputSaving || !outputValid || !outputChanged">
          <Save/>{{outputSaving?'保存中…':'保存设置'}}
        </button>
      </div>
      <div class="inline limit-meta">
        <small id="output-range" :class="{danger:!outputValid}">{{outputValid?'范围 1–16384 KiB':'请输入 1–16384 的整数'}}</small>
        <button v-if="output.overridden" type="button" class="link" :disabled="outputSaving" @click="saveOutput(true)">
          <RotateCcw/>恢复配置文件值（{{outputLabel(output.config_kib)}}）
        </button>
      </div>
    </form>
  </section>
  <section v-if="sessionHours" class="panel pad body-limit wide-limit" aria-labelledby="session-title">
    <div>
      <div class="inline limit-title">
        <h2 id="session-title">登录有效期</h2>
        <span class="tag" role="status">当前 {{sessionDuration(sessionHours)}}</span>
        <span v-if="sessionChanged" class="tag pending" role="status">修改未保存</span>
      </div>
      <p class="hint">适用于超级管理员和团队账号。新时长从下次登录起生效，已登录账号的到期时间不变。</p>
      <p class="hint">更新或重启网关会保留登录状态，不会延长有效期。到期、退出或改密后需重新登录。</p>
    </div>
    <form @submit.prevent="saveSessionHours" :aria-busy="sessionSaving">
      <div class="inline edit-limit">
        <label for="session-hours">保持登录</label>
        <input id="session-hours" type="number" min="1" max="720" step="1" required v-model.number="sessionDraft"
          :disabled="sessionSaving" aria-describedby="session-range" :aria-invalid="!sessionValid"/>
        <span>小时</span>
        <button class="btn primary" :disabled="sessionSaving || !sessionValid || !sessionChanged">
          <Save/>{{sessionSaving?'保存中…':'保存有效期'}}
        </button>
      </div>
      <div class="inline limit-meta">
        <small id="session-range" :class="{danger:!sessionValid}">
          <template v-if="!sessionValid">请输入 1–720 的整数</template>
          <template v-else-if="sessionChanged && sessionDraft">保存后为 {{sessionDuration(sessionDraft)}}</template>
          <template v-else>范围 1–720 小时，默认 7 天</template>
        </small>
        <a class="link" href="#audit?action=session_lifetime">查看修改记录</a>
      </div>
    </form>
  </section>
  <div class="config-grid">
    <div class="panel pad">
      <h2>运行配置</h2>
      <dl v-if="settings">
        <div><dt>本机 API 地址</dt><dd><code>{{ settings.api_base }}</code><button class="icon-btn" aria-label="复制本机地址" @click="copy(settings.api_base)"><Copy/></button></dd></div>
        <template v-if="chat">
          <div v-for="(url,scheme) in chat" :key="scheme"><dt>局域网聊天 API · {{scheme.toUpperCase()}}</dt><dd><code>{{url}}</code><button class="icon-btn" :aria-label="'复制 '+scheme.toUpperCase()+' 聊天地址'" @click="copy(url)"><Copy/></button></dd></div>
        </template>
        <div v-else><dt>局域网 API 地址</dt><dd><template v-if="settings.lan_enabled && settings.lan_base"><code>{{settings.lan_base}}</code><button class="icon-btn" aria-label="复制局域网地址" @click="copy(settings.lan_base)"><Copy/></button></template>
          <span v-else>未启用</span></dd></div>
        <div><dt>服务端口</dt><dd>{{settings.port}}</dd></div>
        <div><dt>计费时区</dt><dd>{{settings.timezone}}</dd></div>
        <div><dt>每人最大并发</dt><dd>{{settings.concurrency}}</dd></div>
        <div v-if="!timeouts"><dt>请求超时</dt><dd>{{settings.timeout}} 秒</dd></div>
        <div><dt>网关版本</dt><dd>{{settings.version}}</dd></div>
      </dl>
      <div class="empty" v-else>未读取到配置，请刷新重试。</div>
      <p class="hint">以上运行配置需在网关电脑的 config.yaml 中修改，重启后生效。</p>
      <p v-if="chat" class="notice">HTTP 和 HTTPS 可长期并行，员工可任选聊天地址，原配置和 Key 继续有效。HTTP 会明文传输密钥和聊天内容，请仅在可信内网使用。员工自助授权仍需 HTTPS。</p>
      <p v-else-if="settings?.lan_base?.startsWith('http://')" class="notice">当前使用 HTTP，请仅在可信内网分发员工 API 地址。配置证书后可在 config.yaml 中启用 lan_tls。</p>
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
.timeouts{margin-bottom:20px}
.timeouts .switch-row{flex-wrap:wrap}
.budgets{display:grid;grid-template-columns:repeat(auto-fit,minmax(125px,1fr));gap:14px;margin:14px 0}
.budgets span{font-size:13px;color:var(--soft)}
.budgets strong{display:block;font-size:18px;margin-top:4px;font-variant-numeric:tabular-nums}
.config-grid{display:grid;grid-template-columns:1.35fr 1fr;gap:20px;align-items:start}
dl{margin:12px 0 18px}
dl>div{display:flex;align-items:center;justify-content:space-between;gap:8px;flex-wrap:wrap;border-bottom:1px solid var(--border);min-height:55px;padding:12px 0}
dt{color:var(--muted)}
dd{display:flex;align-items:center;gap:3px;margin:0;word-break:break-all}
form.stack{margin-top:24px}
.body-limit{display:flex;gap:18px 30px;flex-wrap:wrap;align-items:center;justify-content:space-between;margin-bottom:20px}
.limit-title,.edit-limit,.limit-meta{flex-wrap:wrap}
.limit-title{gap:12px;margin-bottom:10px}
.limit-title .tag{color:var(--primary-dark);background:#e5f4ef}
.limit-title .pending{color:#865b18;background:#fff7e6}
.wide-limit>div{flex:1 1 415px}
.wide-limit form{width:min(100%,380px)}
.wide-limit .edit-limit .btn{margin-left:auto}
.edit-limit input[type=number]{width:90px}
.edit-limit .btn{margin-left:6px}
.limit-meta{justify-content:space-between;margin-top:8px;min-height:30px}
.limit-meta small{margin-top:0}
@media(max-width:460px){.body-limit form,.edit-limit .btn{width:100%}.edit-limit .btn{margin:4px 0 0}}
.notice{margin-top:14px}
@media(max-width:1100px){.config-grid{grid-template-columns:1fr}}
</style>
