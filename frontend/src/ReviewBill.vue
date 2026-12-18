<script setup lang="ts">
import {ref} from 'vue'
import {ElMessage} from 'element-plus'
import {api,reviewLabels,when,type LogEntry} from './api'

const props=defineProps<{entry:LogEntry}>()
const emit=defineEmits<{saved:[];refresh:[]}>()
const choice=ref('')
const saving=ref(false)
async function submit() {
  const row=props.entry
  const result=row.reviewed_at?'reopen':choice.value
  if (!result || saving.value) return
  saving.value=true
  try {
    await api('/logs/'+row.id+'/review','POST',{result})
    ElMessage.success(result==='reopen'?'已恢复为待核对':'核对结果已保存')
    emit('saved')
  } catch { /* A different tab may have handled this entry. */ }
  finally {
    saving.value=false
    emit('refresh')
  }
}
</script>

<template>
  <div class="review-box">
    <template v-if="entry.reviewed_at">
      <div class="inline">
        <strong>已核对 · {{reviewLabels[entry.review_result]}}</strong>
        <button class="link" :disabled="saving" @click="submit">重新核对</button>
      </div>
      <small>{{when(entry.reviewed_at)}} · 上海时间</small>
    </template>
    <template v-else>
      <strong>核对上游账单</strong>
      <small>请根据请求 ID 确认实际计费。保存结果不会更改员工额度或结算金额。</small>
      <div class="inline">
        <select v-model="choice" aria-label="核对结果" :disabled="saving">
          <option disabled value="">选择核对结果</option>
          <option v-for="(label,key) in reviewLabels" :key="key" :value="key">{{label}}</option>
        </select>
        <button class="btn primary" :disabled="!choice || saving" @click="submit">确认核对</button>
      </div>
    </template>
  </div>
</template>

<style scoped>
.review-box{padding:14px 16px;border-radius:10px;background:#f3f8f7;margin-top:18px}
.inline{justify-content:space-between}
small+.inline{margin-top:12px}
strong{color:var(--primary)}
select{min-width:0}
</style>
