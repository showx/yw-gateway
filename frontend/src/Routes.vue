<script setup lang="ts">
import { ref, watch, computed, onBeforeUnmount } from 'vue'
import { ElDialog, ElMessage, ElSwitch } from 'element-plus'
import { Network, Boxes, Plus, Search, KeyRound, ShieldCheck } from 'lucide-vue-next'
import { api, ask, reload, usd, type Channel, type Route, type UsageWindow, type ChannelAuthorization } from './api'
import { modelDraft, modelPayload } from './billing'
import AccountWindows from './AccountWindows.vue'
import ChannelList from './ChannelList.vue'
import CodexCLI from './CodexCLI.vue'
import ChannelModelPicker from './ChannelModelPicker.vue'
import ChatGPTAuthorization from './ChatGPTAuthorization.vue'
import UsageAccess from './UsageAccess.vue'
import { employeeUnbound } from './employeeChannels'
const props = defineProps<{section:string}>()
const byChannel = props.section === 'channels'
const now = ref(Date.now())
const list = ref<InstanceType<typeof ChannelList>>()
const picker = ref<Channel>()
function receive(samples:UsageWindow[], startedAt:number) {
  list.value?.receive(samples,startedAt)
}
const revision = ref(0)
let mounted = true
onBeforeUnmount(() => { mounted = false })
if (byChannel) {
  const timer = window.setInterval(() => { now.value = Date.now() }, 15000)
  onBeforeUnmount(() => window.clearInterval(timer))
}
const title = byChannel ? '上游渠道' : '模型管理'
const noun = byChannel ? '渠道' : '模型'
const base = byChannel ? '/channels':'/models'
const channels = ref<Channel[]>([])
const models = ref<Route[]>([])
const error = ref(false)
const loaded = ref(false)
const search = ref('')
const editor = ref(false)
const busy = ref(false)
const current = ref(0)
const originalBase = ref('')
const selectedChannel = ref(!byChannel ? new URLSearchParams(location.hash.split('?')[1]).get('channel') || '' : '')
const mode = ref<Channel['auth_type']>('chatgpt')
const chat = computed(() => byChannel && mode.value==='chatgpt')
const previous = ref<Channel>()
const owner = computed(()=>previous.value?.owner_employee_id)
const needsReauth = ref(false)
const quickLogin = ref(false)
const confirming = ref(false)
const grantSaveError = ref(false)
const permission = ref<ChannelAuthorization>({ready:false})
const authorization = ref<InstanceType<typeof ChatGPTAuthorization>>()
let suggestedName = ''
const channelForm = ref({ name:'',base_url:'',api_key:'',enabled:true,priority:0,protocol:'openai' })
const originalProtocol = ref('openai')
const modelForm = ref(modelDraft())
const keyRequired = computed(()=>!current.value || previous.value?.auth_type==='chatgpt' || channelForm.value.protocol!==originalProtocol.value || channelForm.value.base_url.trim().replace(/\/+$/,'')!==originalBase.value)
const channelById = computed(() => new Map(channels.value.map(c=>[c.id,c])))
const channel = (id:number) => channelById.value.get(id)
const isChat = (id:number) => channel(id)?.auth_type==='chatgpt'
const grant = computed(()=>chat.value && !!permission.value.id)
const awaitingLogin = computed(()=>{
  if (!chat.value || owner.value) return false
  if (!permission.value.ready) return true
  if (grant.value) return false
  return quickLogin.value || previous.value?.auth_type!=='chatgpt' || !previous.value.has_key
})
const saveLabel = computed(()=>!current.value ? '创建'+noun : (grant.value || quickLogin.value) ? '保存授权' : '保存更改')
const normalized = (value?:string)=>value?.trim().toLowerCase() || ''
const nameTaken = computed(()=>byChannel && channels.value.some(c=>c.id!==current.value && normalized(c.name)===normalized(channelForm.value.name)))
const sameAccount = computed(()=>grant.value && permission.value.email && channels.value.find(c=>
  c.id!==current.value && c.auth_type==='chatgpt' && normalized(c.email)===normalized(permission.value.email)))
const replacement = computed(()=>{
  const old = previous.value
  if (!old) return ''
  const count = models.value.filter(m=>m.channel_id===old.id).length
  const modelsHint = count ? '请核对该渠道已有的 '+count+' 个模型。' : ''
  if (mode.value!==(old.auth_type || 'api_key')) {
    return (chat.value
      ? '保存后将移除原 API Key。单独分配此渠道的员工会使用新的 ChatGPT 账号，停止继承分组账号。'
      : '保存后将移除原 ChatGPT 授权。分组无法使用此渠道。单独分配此渠道的员工将使用新的 API Key，若没有其他个人 ChatGPT 账号，还会继承分组账号。')+modelsHint
  }
  if (!grant.value) return ''
  const email = permission.value.email
  if (email && normalized(email)===normalized(old.email)) return ''
  return '保存后，渠道「'+old.name+'」会从 '+(old.email || '原账号')+' 切换至 '+(email || '未提供邮箱的新账号')+'。个人分配和分组继承此渠道的员工都会使用新账号。'+modelsHint
})
function updateAuthorization(result:ChannelAuthorization) {
  permission.value = result
  // The administrator explicitly returned to the saved account.
  if (result.ready && !result.id) quickLogin.value=false
  grantSaveError.value = false
  const f = channelForm.value
  if (!f.name.trim() || f.name === suggestedName || (result.ready && f.name === previous.value?.email)) {
    suggestedName = result.ready ? (result.email || previous.value?.name || 'ChatGPT').slice(0, 96) : ''
    f.name = suggestedName
  }
}
async function discardGrant() {
  if (!grant.value) return true
  if (confirming.value) return false
  confirming.value=true
  try {
    return await ask('放弃本次授权？','刚完成的授权尚未保存。放弃后需要重新登录，已有渠道保持不变。','放弃授权')
  } finally { confirming.value=false }
}
async function closeEditor() {
  if (busy.value || confirming.value) return
  if (!grant.value || await discardGrant()) editor.value=false
}
async function setMode(next:Channel['auth_type']) {
  if (owner.value || busy.value || confirming.value || mode.value===next) return
  if (grant.value && !await discardGrant()) return
  quickLogin.value=false
  grantSaveError.value=false
  mode.value=next
  permission.value={ready:next==='chatgpt' && previous.value?.auth_type==='chatgpt'}
  channelForm.value.api_key=''
  if (channelForm.value.name===suggestedName) channelForm.value.name=''
  suggestedName=''
}
const offered = ref<string[]>([])
const picking = ref(false)
const finding = ref(false)
const keyword = ref('')
const choices = computed(() => offered.value.filter(id=>id.toLowerCase().includes(keyword.value.trim().toLowerCase())))
let query = 0
watch([() => modelForm.value.channel_id, editor], () => {
  query++
  finding.value = false
  picking.value = false
  offered.value = []
  keyword.value = ''
})
async function fetchModels() {
  if (finding.value || !modelForm.value.channel_id || employeeUnbound(channel(modelForm.value.channel_id))) return
  const seq = ++query
  finding.value = true
  try {
    const data = await api<{models:string[]}>('/channels/'+modelForm.value.channel_id+'/models')
    if (seq!==query) return
    keyword.value = ''
    offered.value = data.models ?? []
    picking.value = !!offered.value.length
    if (!picking.value) ElMessage.warning('上游未返回可用模型，请手动输入模型 ID')
  } catch { /* api reports errors */ } finally { if (seq===query) finding.value=false }
}
function choose(id:string) {
  const f = modelForm.value
  if (!f.name || f.name===f.upstream_model) f.name = id
  f.upstream_model = id
  picking.value = false
}
const match = (str:string) => str.toLowerCase().includes(search.value.trim().toLowerCase())
const filteredModels = computed(()=>models.value.filter(m=>(!selectedChannel.value || String(m.channel_id)===selectedChannel.value) &&
  match(m.name+' '+m.upstream_model+' '+channel(m.channel_id)?.name)))
let generation = 0
async function load() {
  if (loaded.value && byChannel) revision.value++
  const token = ++generation
  try {
    const [cl,ml] = await Promise.all([api<Channel[]>('/channels'),api<Route[]>('/models')])
    if (token !== generation || !mounted) return
    channels.value = cl ?? []
    models.value = ml ?? []
    if (selectedChannel.value && !channels.value.some(c => String(c.id)===selectedChannel.value)) selectedChannel.value = ''
    error.value = false
  } catch { if (token===generation && mounted) error.value=true }
  finally { if (token===generation && mounted) loaded.value=true }
}
watch(reload,load,{immediate:true})
let startOnOpen = false
function edit(row?:Channel|Route, invalid=false, start=false) {
  if (busy.value || editor.value) return
  current.value = row?.id || 0
  needsReauth.value = invalid
  quickLogin.value = start
  startOnOpen = start
  grantSaveError.value = false
  if (byChannel) {
    const c = row as Channel|undefined
    previous.value = c
    mode.value=c ? c.auth_type || 'api_key' : 'chatgpt'
    permission.value={ready:c?.auth_type==='chatgpt'}
    suggestedName=''
    originalBase.value = c?.auth_type==='chatgpt' ? '' : c?.base_url || ''
    originalProtocol.value = c?.protocol || 'openai'
    channelForm.value = {name:c?.name || '',base_url:originalBase.value,api_key:'',enabled:c?.enabled ?? true,priority:c?.priority ?? 0,protocol:originalProtocol.value}
  } else {
    modelForm.value = modelDraft(row as Route|undefined,Number(selectedChannel.value) || channels.value[0]?.id)
  }
  editor.value = true
}
function reauthorize(c:Channel, invalid:boolean) {
  if (c.owner_employee_id) return
  edit(c,invalid,true)
}
watch(authorization, form => {
  if (editor.value && form && startOnOpen) {
    startOnOpen = false
    void form.start()
  }
}, {flush:'post'})
function updateEnabled(id:number, enabled:boolean) {
  const c = channel(id)
  if (c) c.enabled = enabled
}
async function imported(n:number) {
  ElMessage.success('已添加 ' + n + ' 个模型')
  await load()
}
async function save() {
  if (busy.value || confirming.value) return
  const f = channelForm.value
  if (awaitingLogin.value) return ElMessage.warning('请先完成 ChatGPT 授权')
  if (nameTaken.value) return ElMessage.warning('该渠道名称已存在，请换一个名称')
  const body = !byChannel ? modelPayload(modelForm.value) : chat.value
    ? {name:f.name.trim(), priority:f.priority, enabled:f.enabled, protocol:'openai', auth_type:'chatgpt', oauth_id:permission.value.id}
    : {...f, auth_type:'api_key'}
  if (!body.name.trim()) return ElMessage.warning('请填写名称')
  if (byChannel && !chat.value && keyRequired.value && !f.api_key.trim()) return ElMessage.warning('请填写上游 API Key')
  busy.value = true
  try {
    if (replacement.value && !await ask('确认替换渠道凭证？',replacement.value,'确认替换')) return
    if (!mounted || !editor.value) return
    const newGrant = grant.value
    const quota = newGrant ? permission.value.quota : undefined
    grantSaveError.value=false
    const result = await api<{id?:number}>(base+(current.value?'/'+current.value:''),current.value?'PUT':'POST',body)
    if (chat.value) authorization.value?.saved()
    editor.value = false
    search.value = ''
    selectedChannel.value = ''
    ElMessage.success(newGrant ? (f.enabled ? '授权已保存' : '授权已保存，渠道仍处于停用状态') : noun+'已保存')
    if (byChannel && result.id) list.value?.saved(result.id, newGrant || !chat.value && !!f.api_key, quota)
    await load()
    if (mounted && newGrant && result.id && !error.value) {
      const c = channel(result.id)
      if (c?.auth_type === 'chatgpt') {
        if (!quota?.updated_at || Date.now()-Date.parse(quota.updated_at) > 180000) void list.value?.refresh(c)
        if (!models.value.some(m => m.channel_id === c.id)) picker.value = c
      }
    }
  } catch {
    // The grant stays usable after a rejected save, until the server deadline.
    grantSaveError.value=grant.value
  } finally { busy.value=false }
}
async function remove(row:Channel|Route) {
  if (!await ask('删除'+noun+'？','将永久删除「'+row.name+'」'+(byChannel?'及该渠道中保存的上游凭证。':'的这条转发配置。')+'历史日志不会受影响。','确认删除')) return
  busy.value=true
  try {
    await api(base+'/'+row.id,'DELETE')
    ElMessage.success(noun+'已删除')
    await load()
  } catch { /* api reports errors */ } finally { busy.value=false }
}
</script>
<template>
  <div class="page-head">
    <div>
      <div class="inline route-title"><h1>{{ title }}</h1><CodexCLI v-if="byChannel" compact/></div>
      <p v-if="byChannel">查看<a class="link" href="#audit?action=device_login">自助授权记录</a>和<a class="link" href="#audit?action=use_reset">重置卡使用记录</a>，点击渠道编号核对当前账号。</p>
      <p v-else>同名模型优先使用个人渠道，再使用分组渠道。各自按渠道优先级选择。</p>
    </div>
    <a v-if="!byChannel&&!channels.length&&loaded" href="#channels" class="btn primary"><Network/>先添加渠道</a>
    <div v-else class="inline entry-actions">
      <UsageAccess v-if="byChannel" authorization/>
      <button class="btn primary" :disabled="!loaded || busy" @click="edit()"><Plus/>新增{{ noun }}</button>
    </div>
  </div>
  <template v-if="byChannel">
    <ChannelList ref="list" :channels="channels" :models="models" :now="now"
      :loaded="loaded" :failed="error" :busy="busy" :editing="editor || !!picker"
      @retry="load" @edit="edit" @remove="remove" @pick="picker=$event" @reauthorize="reauthorize" @enabled="updateEnabled"/>
    <AccountWindows :now="now" :revision="revision" @headers="receive"/>
    <ChannelModelPicker v-if="picker" :channel="picker" :models="models" @close="picker=undefined" @saved="imported"/>
  </template>
  <div v-else class="panel">
    <div class="filters">
      <div class="with-icon search"><Search/><input v-model="search" placeholder="搜索模型或渠道" type="search" aria-label="搜索"/></div>
      <select v-model="selectedChannel" aria-label="筛选渠道">
        <option value="">全部渠道</option><option v-for="c in channels" :key="c.id" :value="String(c.id)">{{c.name}}</option>
      </select>
      <p class="count">价格单位为 USD / 百万 Token</p>
    </div>
    <div class="table-wrap">
      <table>
        <thead><tr><th>模型名称 / 上游 ID</th><th>上游渠道</th><th>普通输入</th><th>缓存读取</th><th>缓存写入</th><th>输出</th><th>状态</th><th class="right">操作</th></tr></thead>
        <tbody>
          <tr v-for="m in filteredModels" :key="m.id">
            <td><strong>{{ m.name }}</strong><small>{{ m.upstream_model }}</small></td>
            <td>{{ channel(m.channel_id)?.name || '未找到渠道' }}<small v-if="isChat(m.channel_id)" class="chat-info">ChatGPT · 客户端工具</small></td>
            <td>{{ usd(m.input_price) }}</td>
            <td>{{ usd(m.effective_cache_read_price) }}<small v-if="m.cache_read_price == null">自动</small></td>
            <td>{{ usd(m.effective_cache_write_price) }}<small v-if="m.cache_write_price == null">自动</small></td>
            <td>{{ usd(m.output_price) }}</td>
            <td><span class="tag" :class="{good:m.enabled && channel(m.channel_id)?.enabled}">{{ !m.enabled?'已停用':channel(m.channel_id)?.enabled?'已启用':'渠道已停用' }}</span></td>
            <td><div class="actions"><a class="link" :href="'#dashboard?channel_id='+m.channel_id+'&model='+encodeURIComponent(m.name)">统计</a><button class="link" @click="edit(m)">编辑</button><button class="link danger" :disabled="busy" @click="remove(m)">删除</button></div></td>
          </tr>
        </tbody>
      </table>
    </div>
    <div class="empty" v-if="!filteredModels.length">
      <Boxes/>
      <strong>{{ !loaded?'正在加载…':error?'加载失败':search||selectedChannel?'没有匹配项':'还没有'+noun }}</strong>
      <button class="btn" v-if="error" @click="load">重试</button>
      <button class="btn" v-else-if="search || selectedChannel" @click="search='';selectedChannel=''">清空筛选</button>
      <p v-else-if="loaded">添加模型和单价后，网关会按实际用量统计消费。</p>
    </div>
  </div>
  <ElDialog v-model="editor" :title="quickLogin?'重新授权':(current?'编辑':'新增')+noun" width="540px" :close-on-click-modal="false"
    :before-close="closeEditor" :close-on-press-escape="!busy" :show-close="!busy" destroy-on-close @closed="channelForm.api_key=''">
    <form class="stack" @submit.prevent="save">
      <template v-if="byChannel">
        <div v-if="owner" class="field">
          <strong>ChatGPT · 员工 #{{owner}} 专属</strong>
          <p v-if="employeeUnbound(previous)" class="notice">员工已解绑。请本人在授权页选择「管理已有专属绑定」重新绑定后再启用渠道。</p>
          <small v-else>仅员工本人可以换绑或解除授权。管理员可维护名称、优先级、启用状态和模型。</small>
        </div>
        <div v-else class="field">
          <span>认证方式</span>
          <div class="mode" role="group" aria-label="认证方式">
            <button type="button" :disabled="busy" :aria-pressed="chat" @click="setMode('chatgpt')"><ShieldCheck/>ChatGPT 授权</button>
            <button type="button" :disabled="busy" :aria-pressed="!chat" @click="setMode('api_key')"><KeyRound/>API Key</button>
          </div>
        </div>
        <div class="pair">
          <label class="field">
            <span>渠道名称 *</span>
            <input autofocus required :placeholder="chat?'授权成功后自动填写':'例如 OpenAI'" :aria-invalid="nameTaken" maxlength="96" v-model="channelForm.name"/>
            <small v-if="nameTaken" class="danger" role="alert">名称已存在，请修改后保存。</small>
          </label>
          <label class="field"><span>优先级</span><input type="number" step="1" min="-1000000" max="1000000" required v-model.number="channelForm.priority"/></label>
        </div>
        <ChatGPTAuthorization v-if="chat && editor && !owner" ref="authorization" :existing="previous" :needs-reauth="needsReauth" :saving="busy" @change="updateAuthorization"/>
        <template v-else-if="!chat">
        <label class="field"><span>上游协议 *</span>
          <select v-model="channelForm.protocol"><option value="openai">OpenAI 兼容</option><option value="anthropic">Anthropic Messages（原生）</option></select>
          <small>客户端须使用同一种协议，网关不转换请求格式。</small>
        </label>
        <label class="field"><span>Base URL *</span><input type="url" required maxlength="512" :placeholder="channelForm.protocol==='anthropic'?'https://api.anthropic.com/v1':'https://api.openai.com/v1'" v-model="channelForm.base_url"/>
          <small>保留 /v1 等接口前缀，不要填写具体请求路径。HTTP 仅用于本机或内网 IP。</small>
        </label>
        <label class="field"><span>上游 API Key {{ keyRequired?'*':'' }}</span>
          <input type="password" :required="keyRequired" autocomplete="new-password" :placeholder="keyRequired?'输入上游服务商签发的密钥':'留空保留现有密钥'" v-model="channelForm.api_key"/>
          <small>修改地址或协议时请重新填写密钥。不要把此密钥发给员工。</small>
        </label>
        </template>
        <p v-if="replacement" class="notice" role="status">{{replacement}}</p>
        <p v-if="sameAccount" class="notice" role="status">渠道「{{sameAccount.name}}」已使用此邮箱。请确认是否需要重复接入。</p>
        <p v-if="grantSaveError && grant" class="notice" role="alert">尚未确认保存结果。请核对渠道名称和状态，授权有效期内可以重试保存。</p>
        <div class="switch-row"><strong>启用渠道</strong><ElSwitch aria-label="启用渠道" v-model="channelForm.enabled" :disabled="employeeUnbound(previous)"/></div>
      </template>
      <template v-else>
        <label class="field"><span>上游渠道 *</span><select v-model.number="modelForm.channel_id" required>
          <option v-for="c in channels" :key="c.id" :value="c.id">{{c.name}}{{c.owner_employee_id?'（员工 #'+c.owner_employee_id+' 专属）':c.auth_type==='chatgpt'?'（ChatGPT）':''}}{{ c.enabled?'':'（已停用）' }}</option>
        </select>
        <small v-if="employeeUnbound(channel(modelForm.channel_id))">员工已解绑。可维护已有模型，待本人重新绑定后再获取上游模型。</small>
        <small v-else-if="isChat(modelForm.channel_id)">使用 Responses 可让 Codex 在员工电脑上调用工具。Chat Completions 仅支持文本聊天。</small>
        </label>
        <div class="field">
          <label for="upstream-id">上游模型 ID *</label>
          <div class="inline">
            <input id="upstream-id" placeholder="输入服务商提供的模型 ID" required maxlength="150" v-model="modelForm.upstream_model" @blur="modelForm.name ||= modelForm.upstream_model.trim()"/>
            <button type="button" class="btn" :disabled="finding || !modelForm.channel_id || employeeUnbound(channel(modelForm.channel_id))" @click="fetchModels">{{ finding?'正在获取…':'获取上游模型' }}</button>
          </div>
          <div v-if="picking" class="picker">
            <div class="inline">
              <input v-model="keyword" type="search" aria-label="搜索上游模型" :placeholder="'搜索 '+offered.length+' 个模型'" @keydown.enter.prevent="choices.length && choose(choices[0])" />
              <button type="button" class="link" @click="picking=false">收起</button>
            </div>
            <div class="choices">
              <button v-for="name in choices" type="button" :key="name" @click="choose(name)">{{name}}</button>
              <p v-if="!choices.length">没有匹配项，可手动输入模型 ID。</p>
            </div>
          </div>
        </div>
        <label class="field"><span>模型名称 *</span><input placeholder="在客户端使用的名称" required maxlength="150" v-model="modelForm.name"/>
          <small>默认沿用上游 ID，也可以自定义。修改后请同步更新客户端中的模型名称。</small></label>
        <div>
          <div class="pair">
            <label class="field"><span>普通输入价格</span><input type="number" min="0" max="1000000" step="0.000001" required v-model.number="modelForm.input_price"/></label>
            <label class="field"><span>输出价格</span><input type="number" min="0" max="1000000" step="0.000001" required v-model.number="modelForm.output_price"/></label>
            <label class="field"><span>缓存读取价格</span><input type="number" min="0" max="1000000" step="0.000001" placeholder="自动" aria-describedby="price-hint" v-model.number="modelForm.cache_read_price"/></label>
            <label class="field"><span>缓存写入价格</span><input type="number" min="0" max="1000000" step="0.000001" placeholder="自动" aria-describedby="price-hint" v-model.number="modelForm.cache_write_price"/></label>
          </div>
          <small id="price-hint">单位为美元 / 百万 Token。填 0 表示该项免费。缓存价格留空时，网关根据上游模型 ID 和输入价格自动计算，未匹配的模型沿用普通输入价。</small>
          <small v-if="isChat(modelForm.channel_id)">单价仅用于网关内的额度结算。ChatGPT 实际用量请在渠道页查询。</small>
        </div>
        <div class="switch-row"><strong>启用模型</strong><ElSwitch aria-label="启用模型" v-model="modelForm.enabled"/></div>
      </template>
      <div class="footer"><button type="button" class="btn" @click="closeEditor" :disabled="busy || confirming">取消</button>
        <button class="btn primary" :disabled="busy || confirming || awaitingLogin || nameTaken">{{saveLabel}}</button></div>
    </form>
  </ElDialog>
</template>
<style scoped>
.page-head p .link{display:inline;margin-inline:3px}
.route-title{gap:0 14px;flex-wrap:wrap;margin-bottom:5px}
.route-title h1{margin:0}
.entry-actions{flex-wrap:wrap;flex-shrink:0;max-width:100%}
td:first-child,td code{white-space:normal;overflow-wrap:anywhere;max-width:320px}
td code{display:inline-block}small svg{vertical-align:-2px}
.picker{border:1px solid var(--border);padding:10px;border-radius:10px}
.choices{margin-top:8px;max-height:160px;overflow:auto}
.choices button{padding:9px;display:block;width:100%;text-align:left;border-radius:6px;overflow-wrap:anywhere}
.choices button:hover,.choices button:focus{background:#e5f4ef;color:var(--primary)}
.mode{display:grid;grid-template-columns:1fr 1fr;gap:4px;padding:4px;border-radius:10px;background:#f0f3f6}
.mode button{display:flex;align-items:center;justify-content:center;gap:7px;min-height:36px;border-radius:7px;font-size:13px;font-weight:600;color:var(--soft)}
.mode button[aria-pressed=true]{color:var(--primary);background:white;box-shadow:0 1px 3px #162c4224}
.mode svg{height:16px;width:16px}
.chat-info{color:var(--primary)}
</style>
