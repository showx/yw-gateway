<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, shallowRef } from 'vue'
import { ChevronDown, ChevronUp, LoaderCircle, LockKeyhole } from 'lucide-vue-next'
import { api, when } from './api'

interface Message { role:string; text:string }
type Transcript = { available:false } | {
  available:true; input:Message[] | null; output:Message[] | null
  input_truncated:boolean; output_truncated:boolean; expires_at:string
}
const props = defineProps<{id:number; openReply?:boolean}>()
const emit = defineEmits<{close:[]}>()
const roles:Record<string,string> = {
  user:'用户', assistant:'模型', system:'系统指令', developer:'开发者指令', tool_call:'工具调用', tool:'工具结果'
}
const record = shallowRef<Transcript>()
const loading = ref(false)
const error = ref('')
const expanded = computed(() => loading.value || !!record.value)
const part = ref<'input'|'output'>('input')
let request:AbortController | undefined
let expiry:ReturnType<typeof setTimeout> | undefined

function clear() {
  request?.abort()
  request = undefined
  clearTimeout(expiry)
  record.value = undefined
  loading.value = false
  error.value = ''
}
function close() {
  clear()
  emit('close')
}
async function view() {
  if (expanded.value) return close()
  const controller = new AbortController()
  request = controller
  loading.value = true
  error.value = ''
  try {
    const result = await api<Transcript>('/logs/'+props.id+'/transcript', 'GET', undefined, controller.signal, 'inline')
    if (controller.signal.aborted) return
    if (result.available) {
      part.value = props.openReply || !result.input?.length ? 'output' : 'input'
      expiry = setTimeout(close, Date.parse(result.expires_at) - Date.now())
    }
    record.value = result
  } catch (e) {
    if (!controller.signal.aborted) error.value = e instanceof Error ? e.message : '正文加载失败'
  } finally {
    if (request === controller) {
      loading.value = false
      request = undefined
    }
  }
}
function hideWhenAway() {
  if (document.hidden) close()
}
onMounted(() => {
  document.addEventListener('visibilitychange', hideWhenAway)
  if (props.openReply) {
    if (document.hidden) return close()
    void view()
  }
})
onBeforeUnmount(() => {
  document.removeEventListener('visibilitychange', hideWhenAway)
  clear()
})
</script>

<template>
  <section class="transcript" :class="{standalone:openReply}" aria-label="对话正文">
    <template v-if="openReply">
      <small class="inline"><LockKeyhole :size="14"/>仅超管可见，查看会记入审计。切换标签页后自动关闭。</small>
      <p v-if="loading" class="hint inline" role="status"><LoaderCircle :size="15" class="spin"/>正在加载回复…</p>
    </template>
    <div v-else class="switch-row">
      <div>
        <strong class="inline"><LockKeyhole :size="14"/>对话正文</strong>
        <small>仅超管可见，查看会记入审计。切换标签页后自动收起。</small>
      </div>
      <button class="link" :aria-expanded="expanded" @click="view">
        <LoaderCircle v-if="loading" class="spin"/><ChevronUp v-else-if="expanded"/><ChevronDown v-else/>
        {{loading ? '取消加载' : expanded ? '收起' : '查看正文'}}
      </button>
    </div>
    <template v-if="record?.available">
      <div class="parts inline">
        <button :aria-pressed="part==='input'" @click="part='input'">输入与历史 ({{record.input?.length || 0}})</button>
        <button :aria-pressed="part==='output'" @click="part='output'">本次回复 ({{record.output?.length || 0}})</button>
      </div>
      <p class="notice" v-if="part==='input' ? record.input_truncated : record.output_truncated">正文超出记录上限，仅显示部分内容。</p>
      <div class="messages" :key="part" tabindex="0" :aria-label="part==='input'?'输入与历史':'本次回复'">
        <article v-for="(message,index) in record[part]" :key="index">
          <strong>{{roles[message.role] || message.role}}</strong>
          <pre>{{message.text}}</pre>
        </article>
        <p v-if="!record[part]?.length">没有记录到{{part==='input'?'输入':'回复'}}正文。</p>
      </div>
      <small>保留至 {{when(record.expires_at)}}（上海时间）</small>
    </template>
    <p v-else-if="record" class="hint" role="status">这次调用未保存正文，或正文已过期。</p>
    <div v-else-if="error" class="hint inline" role="alert">
      <span class="danger">{{error}}</span>
      <button v-if="openReply" class="link" @click="view">重试</button>
    </div>
  </section>
</template>

<style scoped>
.transcript{margin-top:18px;padding:14px 16px;background:#f4f7f9;border-radius:10px}
.transcript.standalone{margin:0;padding:0;background:none}
.standalone .messages{max-height:58vh}
.standalone pre{font-size:14px;line-height:1.75}
.switch-row strong{color:var(--ink);gap:6px}
.parts{margin-top:12px;gap:5px;flex-wrap:wrap}
.parts button{border-radius:7px;padding:7px 9px;font-size:13px}
.parts button:hover,.parts button[aria-pressed=true]{color:var(--primary);background:#dff2ed}
.messages{margin:9px 0 6px;padding:12px 14px;background:white;border:1px solid var(--border);border-radius:8px;max-height:44vh;overflow:auto}
.messages strong{font-size:12px;color:var(--primary)}
article+article{border-top:1px solid var(--border);margin-top:12px;padding-top:12px}
pre{font:13px/1.65 Consolas,monospace;white-space:pre-wrap;overflow-wrap:anywhere;unicode-bidi:plaintext;margin:5px 0 0;color:var(--ink)}
.notice{margin-top:8px;padding:6px 10px}
@media(max-width:480px){
  .transcript,.messages{padding:10px}
  .parts button{padding:6px}
}
</style>
