<script setup lang="ts">
import { onBeforeUnmount, ref, watch } from 'vue'
import { ElMessage, ElSwitch } from 'element-plus'
import { api, ask, reload } from './api'

interface Recording { enabled:boolean; retention_days:number }
const endpoint = '/transcripts/settings'
const setting = ref<Recording>()
const busy = ref(false)
let disposed = false

async function load() {
  if (busy.value) return
  busy.value = true
  try {
    setting.value = await api<Recording>(endpoint)
  } catch {
    setting.value = undefined
  } finally {
    busy.value = false
  }
}
async function toggle() {
  if (busy.value || !setting.value) return
  const {enabled, retention_days:days} = setting.value
  busy.value = true
  try {
    if (!enabled && !await ask('开启对话记录？',
      '请先告知员工。网关将记录所有员工新请求中的输入、客户端附带的历史消息、工具调用和结果，以及模型回复。正文可能含代码、密钥或个人信息，仅限本机超管查看，保留 '+days+' 天。','确认开启')) return
    if (disposed) return
    setting.value = await api<Recording>(endpoint, 'PUT', {enabled:!enabled})
    if (!disposed) ElMessage.success(setting.value.enabled
      ? '已开启记录。可在调用详情中查看新请求的正文。' : '已停止记录。已有正文将在保留期满后自动删除。')
  } catch {
    // A lost response may still mean the change took effect.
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
  <div v-if="setting" class="inline recording" :title="'仅限本机超管查看。正文保留 '+setting.retention_days+' 天，不随 CSV 导出。'">
    记录对话正文
    <ElSwitch aria-label="记录对话正文" :model-value="setting.enabled" :loading="busy" @change="toggle"/>
  </div>
  <p v-else-if="busy" role="status">正在读取记录设置…</p>
  <button v-else class="link" @click="load">重试读取对话记录设置</button>
</template>

<style scoped>
.recording{font-size:13px;color:var(--soft);white-space:nowrap}
</style>
