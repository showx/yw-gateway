<script setup lang="ts">
import { computed, nextTick, onMounted, ref } from 'vue'
import { ElDialog } from 'element-plus'
import { Boxes, CircleAlert, LoaderCircle, Search, ShieldCheck } from 'lucide-vue-next'
import { api, type Channel, type Route } from './api'

const props = defineProps<{ channel: Channel; models: Route[] }>()
const emit = defineEmits<{ close: []; saved: [count: number] }>()
const limit = 100
const encoder = new TextEncoder()
const open = ref(true)
const loading = ref(true)
const saving = ref(false)
const failure = ref('')
const search = ref('')
const list = ref<HTMLElement>()
const rows = ref<{ id: string; name: string; checked: boolean }[]>([])
const existing = computed(() => new Map(props.models
  .filter(m => m.channel_id === props.channel.id).map(m => [m.upstream_model, m.name])))
const taken = computed(() => new Set(props.models.filter(m => m.channel_id === props.channel.id).map(m => m.name)))
const otherAliases = computed(() => new Set(props.models.filter(m => m.channel_id !== props.channel.id).map(m => m.name)))
const results = computed(() => {
  const term = search.value.trim().toLowerCase()
  return rows.value.filter(row => row.id.toLowerCase().includes(term))
})
const available = computed(() => results.value.filter(row => !existing.value.has(row.id)))
const selected = computed(() => rows.value.filter(row => row.checked && !existing.value.has(row.id)))
const remaining = computed(() => limit - selected.value.length)
const unchecked = computed(() => available.value.filter(row => !row.checked))
const complete = computed(() => rows.value.length > 0 && rows.value.every(row => existing.value.has(row.id)))
const clearResults = computed(() => !unchecked.value.length || remaining.value === 0)
const bulkLabel = computed(() => {
  if (!available.value.length) return '全选结果'
  if (clearResults.value) return '取消全选'
  if (unchecked.value.length > remaining.value) return '选择前 ' + remaining.value + ' 个'
  return '全选结果'
})

function toggleResults() {
  if (clearResults.value) {
    for (const row of available.value) row.checked = false
  } else {
    for (const row of unchecked.value.slice(0, remaining.value)) row.checked = true
  }
}

// Reserve all original IDs first so a suggested alias never takes another row's default name.
function suggest(id: string, reserved: Set<string>) {
  if (!taken.value.has(id)) return id
  const base = encoder.encode(id).length <= 125 ? id + '-' + props.channel.id : 'model-' + props.channel.id
  let name = base
  for (let n = 2; reserved.has(name); n++) name = base + '-' + n
  reserved.add(name)
  return name
}

async function load() {
  loading.value = true
  failure.value = ''
  try {
    const data = await api<{ models: string[] }>('/channels/' + props.channel.id + '/models')
    const ids = [...new Set(data.models)]
    const reserved = new Set([...taken.value, ...ids])
    rows.value = ids.map(id => ({ id, name: suggest(id, reserved), checked: false }))
  } catch (e) {
    failure.value = e instanceof Error ? e.message : '请检查授权和网络后重试'
  } finally { loading.value = false }
}
onMounted(load)

const issues = computed(() => {
  const errors = new Map<string, string>()
  const names = new Map<string, string>()
  for (const { id, name } of selected.value) {
    const other = names.get(name)
    if (!name || /[\s\p{Cc}]/u.test(name)) errors.set(id, '请输入名称，不能含空白或控制字符')
    else if (encoder.encode(name).length > 150) errors.set(id, '名称不能超过 150 字节')
    else if (taken.value.has(name)) errors.set(id, '该渠道已有模型使用此名称')
    else if (other) {
      errors.set(id, '与本次选择的其他名称重复')
      errors.set(other, '与本次选择的其他名称重复')
    }
    names.set(name, id)
  }
  return errors
})
async function fixName() {
  search.value = ''
  await nextTick()
  list.value?.querySelector<HTMLInputElement>('input[aria-invalid="true"]')?.focus()
}
async function save() {
  if (saving.value || !selected.value.length || issues.value.size || remaining.value < 0) return
  const models = selected.value.map(row => ({ name: row.name, upstream_model: row.id }))
  saving.value = true
  try {
    const { added } = await api<{ added: number }>('/channels/' + props.channel.id + '/models/import', 'POST', { models })
    emit('saved', added)
    open.value = false
  } catch { saving.value = false } // api reports the error, keeping edits for retry
}
</script>

<template>
  <ElDialog v-model="open" title="添加模型" width="640px" :close-on-click-modal="false"
    :close-on-press-escape="!saving" :show-close="!saving" @closed="emit('close')">
    <form class="stack importer" @submit.prevent="save">
      <div class="inline channel"><ShieldCheck :size="17"/><strong>{{channel.name}}</strong><span>ChatGPT</span></div>
      <div v-if="loading" class="empty" role="status"><LoaderCircle class="spin"/>正在获取 ChatGPT 模型…</div>
      <div v-else-if="failure || !rows.length" class="empty" role="status">
        <component :is="failure ? CircleAlert : Boxes"/>
        <strong>{{ failure ? '获取模型失败' : '此账号暂未返回可用模型' }}</strong>
        <p>{{failure || '可稍后重试，或到「模型管理」手动输入上游模型 ID。'}}</p>
        <button type="button" class="btn small" @click="load">重新获取</button>
      </div>
      <template v-else>
        <div class="inline">
          <div class="with-icon search">
            <Search/><input type="search" v-model="search" :disabled="saving" placeholder="搜索上游模型" aria-label="搜索上游模型" @keydown.enter.prevent/>
          </div>
          <button type="button" class="link" :disabled="saving || !available.length || (!remaining && unchecked.length===available.length)"
            @click="toggleResults">{{bulkLabel}}</button>
        </div>
        <div class="catalog">
          <div class="row heading"><span>上游模型（{{results.length}}）</span><span>网关别名（可修改）</span></div>
          <div ref="list" class="items">
            <div v-for="row in results" :key="row.id" class="row" :class="{ picked:row.checked && !existing.has(row.id) }">
              <label>
                <input type="checkbox" v-model="row.checked" :disabled="saving || existing.has(row.id) || (!row.checked && !remaining)"/>
                <code>{{row.id}}</code>
              </label>
              <span v-if="existing.has(row.id)" class="used">已添加 · {{existing.get(row.id)}}</span>
              <div v-else-if="row.checked">
                <input v-model="row.name" :aria-label="row.id+' 的网关别名'" maxlength="150" :disabled="saving"
                  :aria-invalid="issues.has(row.id)" spellcheck="false" autocomplete="off" @keydown.enter.prevent/>
                <small v-if="issues.has(row.id)" class="danger">{{issues.get(row.id)}}</small>
                <small v-else-if="otherAliases.has(row.name)">其他渠道也使用此名称，按员工分配和渠道优先级选择</small>
                <small v-else-if="taken.has(row.id)">本渠道原名已占用，请确认新别名</small>
              </div>
              <span v-else class="suggestion">{{row.name === row.id ? '沿用上游 ID' : row.name}}</span>
            </div>
            <div v-if="!results.length" class="empty">没有匹配的模型
              <button type="button" class="link" @click="search=''">清空搜索</button>
            </div>
          </div>
        </div>
        <p v-if="complete" class="detail">此渠道返回的模型均已添加，可在「模型管理」修改别名和单价。</p>
        <p v-else class="detail">新模型默认启用，输入和输出单价均为 0。缓存读写价格根据输入价自动计算，可在「模型管理」调整。{{channel.enabled ? '' : '此渠道已停用，启用渠道后才能调用。'}}</p>
        <button v-if="issues.size" type="button" class="link danger" @click="fixName">检查 {{issues.size}} 个有问题的别名</button>
      </template>
      <div class="footer">
        <span v-if="rows.length && !complete" aria-live="polite">已选 {{selected.length}} / {{limit}}</span>
        <button type="button" class="btn" :disabled="saving" @click="open=false">{{complete ? '完成' : '稍后配置'}}</button>
        <button v-if="rows.length && !complete" class="btn primary" :disabled="saving || !selected.length || !!issues.size">{{saving?'正在添加…':'添加所选模型'}}</button>
      </div>
    </form>
  </ElDialog>
</template>

<style scoped>
.importer{gap:14px;overflow-wrap:anywhere}
.channel{color:var(--primary)}
.channel span{white-space:nowrap;background:#e5f4ef;border-radius:5px;padding:3px 6px;font-size:12px}
.search{flex:1;min-width:0}
.catalog{border:1px solid var(--border);border-radius:10px;overflow:hidden}
.items{max-height:clamp(155px,39vh,380px);overflow:auto;overscroll-behavior:contain}
.row{display:grid;grid-template-columns:minmax(0,1fr) minmax(0,1fr);gap:12px;align-items:center;padding:9px 14px;min-height:50px;border-top:1px solid var(--border)}
.heading{min-height:0;border-top:none;background:#f6f8fa;color:var(--soft);font-size:12px}
.row label{display:flex;align-items:center;gap:10px;min-height:30px;cursor:pointer}
.row input[type=checkbox]{margin:0;flex:none}
.row input:not([type=checkbox]){font-size:13px;height:32px;padding:0 9px}
.row input[aria-invalid=true]{border-color:var(--red)}
.row.picked{background:#f4fbf9}
.suggestion,.used,.detail,.footer span{font-size:13px;color:var(--muted)}
.used{color:var(--primary)}
.empty{min-height:136px}
.footer{flex-wrap:wrap}
.footer span{margin-right:auto}
@media(max-width:520px){
  .row{grid-template-columns:1fr;gap:4px;padding:8px 12px}
  .row>:nth-child(2){margin-left:25px}
  .row .suggestion,.heading span+span{display:none}
  .footer{gap:8px}
  .footer span{width:100%}
  .footer button{padding:0 10px}
}
</style>
