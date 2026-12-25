<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { ElDialog, ElMessage, ElSwitch } from 'element-plus'
import { Settings2 } from 'lucide-vue-next'
import { api, ask, reload } from './api'

interface Recording { enabled:boolean; retention_days:number; types:string[] }
const messages = [
  {id:'user', label:'本轮用户提问', detail:'请求中最后一条用户消息'},
  {id:'assistant', label:'本次模型回复', detail:'包含流式回复'},
  {id:'history', label:'历史对话', detail:'此前的用户消息和模型回复'},
  {id:'instructions', label:'系统与开发者指令', detail:'客户端随请求提交的指令'},
  {id:'tool_call', label:'工具调用及参数', detail:'包括历史调用'},
  {id:'tool', label:'工具结果', detail:'包括历史结果，常含文件内容'}
]
const embedded = [
  {id:'code', label:'代码块与文件上下文'},
  {id:'image', label:'内嵌图片'},
  {id:'video', label:'内嵌视频'}
]
const allTypes = [...messages, ...embedded].map(item => item.id)
const endpoint = '/transcripts/settings'
const setting = ref<Recording>()
const busy = ref(false)
const editing = ref(false)
const selected = ref<string[]>([])
const valid = computed(() => messages.some(item => selected.value.includes(item.id)))
let disposed = false

async function load() {
  if (busy.value || editing.value) return
  busy.value = true
  try {
    setting.value = await api<Recording>(endpoint)
  } catch {
    setting.value = undefined
  } finally {
    busy.value = false
  }
}
function edit() {
  if (busy.value || !setting.value) return
  selected.value = [...setting.value.types]
  editing.value = true
}
function confirmation({types, retention_days:days}:Recording) {
  const recorded = messages.filter(item => types.includes(item.id)).map(item => item.label)
  const included = embedded.filter(item => types.includes(item.id)).map(item => item.label)
  return '请先告知员工。网关将记录所有员工新请求中的'+recorded.join('、')+'。'
    + (included.length ? '所选消息中也会保留'+included.join('、')+'。' : '将过滤可识别的代码块、文件上下文和内嵌图片、视频。')
    + '正文可能含代码、密钥或个人信息，仅限超管查看，保留 '+days+' 天。'
}
async function save(change:{enabled:boolean} | {types:string[]}) {
  if (busy.value || !setting.value) return
  if ('types' in change && !valid.value) return
  busy.value = true
  try {
    if ('enabled' in change && change.enabled && !await ask('开启对话记录？', confirmation(setting.value), '确认开启')) return
    if (disposed) return
    setting.value = await api<Recording>(endpoint, 'PUT', change)
    if ('types' in change) {
      editing.value = false
      if (!disposed) ElMessage.success(setting.value.enabled ? '记录内容已保存，仅对新请求生效。' : '选择已保存，对话记录仍处于关闭状态。')
      return
    }
    if (!disposed) ElMessage.success(setting.value.enabled
      ? '已开启记录。新请求结束后，可在「本次回复」列点「查看回复」。' : '已停止记录。已有正文将在保留期满后自动删除。')
  } catch {
    // A lost response may still mean the change took effect.
    editing.value = false
    setting.value = undefined
  } finally {
    busy.value = false
    if (!disposed && !setting.value) void load()
  }
}

watch(reload, load, {immediate:true})
onBeforeUnmount(() => { disposed = true })
</script>

<template>
  <div v-if="setting" class="inline recording" :title="'仅限超管查看。正文保留 '+setting.retention_days+' 天，不随 CSV 导出。'">
    记录对话正文
    <ElSwitch aria-label="记录对话正文" :model-value="setting.enabled" :disabled="busy" :loading="busy && !editing"
      @change="save({enabled:!setting.enabled})"/>
    <button class="btn" aria-haspopup="dialog" :disabled="busy" @click="edit"><Settings2/>记录内容</button>
  </div>
  <p v-else-if="busy" role="status">正在读取记录设置…</p>
  <button v-else class="link" @click="load">重试读取对话记录设置</button>
  <ElDialog v-model="editing" title="记录内容" width="580px" append-to-body destroy-on-close
    :close-on-click-modal="false" :show-close="!busy" :close-on-press-escape="!busy">
    <form v-if="setting" class="stack" @submit.prevent="save({types:selected})">
      <div>
        <p class="intro">勾选保留，取消勾选则过滤。仅对新请求生效。<template v-if="!setting.enabled">保存不会开启记录。</template></p>
        <div class="switch-row shortcuts">
          <span aria-live="polite">已选 {{selected.length}} / {{allTypes.length}} 项</span>
          <div class="inline presets">
            <button type="button" class="link" :disabled="busy" @click="selected=['user','assistant']">仅本轮问答</button>
            <button type="button" class="link" :disabled="busy" @click="selected=[...allTypes]">全选</button>
          </div>
        </div>
      </div>
      <section class="field" aria-label="消息类型">
        <strong>消息类型</strong>
        <div class="choices">
          <label v-for="item in messages" :key="item.id" :class="{chosen:selected.includes(item.id)}">
            <input type="checkbox" v-model="selected" :value="item.id" :disabled="busy"/>
            <span>{{item.label}}<small>{{item.detail}}</small></span>
          </label>
        </div>
        <p v-if="!valid" role="alert" class="danger">请至少选择一种消息类型。</p>
      </section>
      <section class="field" aria-label="所选消息中的内容">
        <strong>所选消息中的内容</strong>
        <div class="choices embedded">
          <label v-for="item in embedded" :key="item.id" :class="{chosen:selected.includes(item.id)}">
            <input type="checkbox" v-model="selected" :value="item.id" :disabled="busy"/>
            {{item.label}}
          </label>
        </div>
        <small>代码和文件按 Markdown 代码块及常见文件标签识别。工具结果常含代码，未标注的纯文本仍可能保留。图片和视频仅指文字中内嵌的数据，结构化附件始终不记录。</small>
      </section>
      <div class="footer">
        <button class="btn" type="button" :disabled="busy" @click="editing=false">取消</button>
        <button class="btn primary" :disabled="busy || !valid">{{busy?'正在保存…':'保存设置'}}</button>
      </div>
    </form>
  </ElDialog>
</template>

<style scoped>
.recording{font-size:13px;color:var(--soft);white-space:nowrap}
.recording .btn{margin-left:6px;font-size:14px;color:var(--ink)}
.intro{font-size:13px;color:var(--soft)}
.shortcuts{font-size:13px;margin-top:8px}
.presets{gap:16px}
.choices{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:8px}
.choices label{display:flex;align-items:center;gap:9px;padding:10px 12px;border:1px solid var(--border);border-radius:8px;cursor:pointer;line-height:1.5}
.choices label:hover{border-color:var(--el-color-primary-light-5)}
.choices .chosen{color:var(--primary-dark);background:#f0faf7;border-color:#a9d9cc}
.choices input{flex:none;margin:0}
.choices small{margin-top:2px;color:var(--soft)}
.embedded{grid-template-columns:1.5fr 1fr 1fr}
@media(max-width:520px){
  .choices{grid-template-columns:1fr}
  .embedded{grid-template-columns:1fr 1fr}
  .embedded label:first-child{grid-column:1/-1}
  .choices label{padding:8px 10px}
}
</style>
