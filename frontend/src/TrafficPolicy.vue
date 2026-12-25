<script setup lang="ts">
import {computed, ref, watch} from 'vue'
import {Save} from 'lucide-vue-next'
import {ElMessage} from 'element-plus'
import {api, settings, type TrafficPolicy} from './api'

const saved = computed(() => settings.value?.traffic_policy)
const draft = ref<TrafficPolicy>()
const saving = ref(false)
function reset() {
  draft.value = saved.value && {...saved.value}
}
watch(saved, reset, {immediate:true})
const changed = computed(() => draft.value?.chatgpt_concurrency !== saved.value?.chatgpt_concurrency ||
  draft.value?.rpm !== saved.value?.rpm ||
  draft.value?.token_limit !== saved.value?.token_limit || draft.value?.cost_limit !== saved.value?.cost_limit)
const concurrencyValid = computed(() => {
  const limit = draft.value?.chatgpt_concurrency
  return limit !== undefined && Number.isInteger(limit) && limit>=1 && limit<=512
})
const valid = computed(() => {
  if (!draft.value || !concurrencyValid.value) return false
  const {rpm, token_limit:t, cost_limit:c} = draft.value
  return Number.isInteger(rpm) && rpm>=0 && rpm<=100000 &&
    Number.isInteger(t) && t>=0 && t<=1e9 && Number.isFinite(c) && c>=0 && c<=1e6 && Math.round(c*100)/100===c
})
async function save() {
  if (saving.value || !valid.value || !changed.value) return
  saving.value = true
  try {
    const data = await api<TrafficPolicy>('/settings/traffic','PUT',draft.value)
    if (settings.value) {
      settings.value.traffic_policy = data
      ElMessage.success('请求限制与用量告警已更新')
    }
  } catch { /* api reports errors */ } finally { saving.value=false }
}
</script>

<template>
  <section class="panel pad traffic" v-if="draft" aria-labelledby="traffic-title">
    <div class="inline">
      <h2 id="traffic-title">请求限制与用量告警</h2>
      <span v-if="changed" class="tag pending" role="status">修改未保存</span>
    </div>
    <p class="hint">保存后立即对新请求生效，不会中断正在处理的请求。每个 ChatGPT 账号的并发上限不影响 API Key 渠道。</p>
    <form @submit.prevent="save" :aria-busy="saving">
      <div class="fields">
        <div class="field">
          <label class="block-title" for="chatgpt-concurrency">每个 ChatGPT 账号的并发上限</label>
          <input id="chatgpt-concurrency" type="number" required min="1" max="512" step="1" :disabled="saving" v-model.number="draft.chatgpt_concurrency"
            aria-describedby="chatgpt-concurrency-hint" :aria-invalid="!concurrencyValid"/>
          <small id="chatgpt-concurrency-hint">
            <span :class="{danger:!concurrencyValid}">{{concurrencyValid?'默认 2，范围 1–512。':'请输入 1–512 的整数。'}}</span>
            使用同一登录邮箱的所有渠道、员工和 Key 共享并发名额。满额时返回 429，不会自动切换账号。
          </small>
        </div>
        <div class="field">
          <label class="block-title" for="employee-rpm">每人每分钟请求上限</label>
          <input id="employee-rpm" type="number" required min="0" max="100000" step="1" :disabled="saving" v-model.number="draft.rpm" aria-describedby="employee-rpm-hint"/>
          <small id="employee-rpm-hint">按员工合计所有 Key 最近 60 秒内已受理的请求。超限返回 429，填 0 不限。可在<a href="#employees">员工管理</a>中单独调整。</small>
        </div>
        <label class="field">
          <span>5 分钟 Token 告警阈值</span>
          <input type="number" required min="0" max="1000000000" step="1" :disabled="saving" v-model.number="draft.token_limit"/>
          <small>输入和输出合计，含零单价模型。填 0 关闭此项。</small>
        </label>
        <label class="field">
          <span>5 分钟费用告警阈值（美元）</span>
          <input type="number" required min="0" max="1000000" step="0.01" :disabled="saving" v-model.number="draft.cost_limit"/>
          <small>按模型单价计算，含超额未扣部分。填 0 关闭此项。</small>
        </label>
      </div>
      <div class="inline footer-row">
        <p class="hint">同一员工近 5 分钟结算的用量达到任一阈值时，超管后台会提醒，调用仍可继续。右上角待办保留每人近 24 小时的最新告警。</p>
        <div class="inline">
          <button class="link" type="button" v-if="changed" :disabled="saving" @click="reset">撤销修改</button>
          <button class="btn primary" :disabled="saving || !valid || !changed"><Save/>{{saving?'保存中…':'保存设置'}}</button>
        </div>
      </div>
    </form>
  </section>
</template>

<style scoped>
.traffic{margin-bottom:20px}
.inline{flex-wrap:wrap}
.pending{color:#865b18;background:#fff7e6}
a{color:var(--primary);margin:0 3px}
a:hover{text-decoration:underline}
.fields{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:20px;margin:20px 0}
.footer-row{border-top:1px solid var(--border);padding-top:16px;gap:12px;justify-content:space-between}
.footer-row p{flex:1 1 380px;margin:0}
.footer-row>div{margin-left:auto;gap:16px}
@media(max-width:980px){.fields{grid-template-columns:1fr;gap:15px}}
</style>
