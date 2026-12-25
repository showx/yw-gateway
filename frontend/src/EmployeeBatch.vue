<script setup lang="ts">
import { computed, shallowRef, watch } from 'vue'
import { Coins, Gauge, Power } from 'lucide-vue-next'
import { batchLimit, type BatchEmployee } from './employeeBatch'
import EmployeeBatchDialog from './EmployeeBatchDialog.vue'

const props = defineProps<{people:BatchEmployee[], page:number, size:number, disabled:boolean}>()
const selected = defineModel<Set<number>>({required:true})
const emit = defineEmits<{refresh:[]}>()
const actions = [
  {key:'quotas', label:'批量调额', icon:Coins},
  {key:'rpm', label:'批量限流', icon:Gauge},
  {key:'enabled', label:'批量启停', icon:Power},
] as const
type Action = typeof actions[number]
const editing = shallowRef<{action:Action,people:BatchEmployee[]}>()
const current = computed(()=>props.people.slice((props.page-1)*props.size,props.page*props.size))
const onPage = computed(()=>current.value.filter(p=>selected.value.has(p.id)).length)
const fullPage = computed(()=>current.value.length>0 && onPage.value===current.value.length)
const fits = computed(()=>selected.value.size+current.value.length-onPage.value<=batchLimit)

// Time-based filters (e.g. expiring keys) can change even without input.
watch(()=>props.people, people=>{
  if (!selected.value.size) return
  const kept = people.filter(p=>selected.value.has(p.id))
  if (kept.length!==selected.value.size) selected.value = new Set(kept.map(p=>p.id))
})
function togglePage() {
  const ids = new Set(selected.value)
  for (const p of current.value) {
    if (fullPage.value) ids.delete(p.id)
    else ids.add(p.id)
  }
  selected.value = ids
}
function open(action:Action) {
  const people = props.people.filter(p=>selected.value.has(p.id))
  if (people.length && people.length<=batchLimit) editing.value = {action,people}
}
function refresh() {
  editing.value = undefined
  selected.value = new Set()
  emit('refresh')
}
</script>

<template>
  <div v-if="people.length" class="batch-bar" :class="{active:selected.size}" role="group" aria-label="批量操作">
    <div class="inline selection">
      <label class="inline">
        <input type="checkbox" :checked="fullPage" :indeterminate="onPage>0 && !fullPage"
          :disabled="disabled || !fits" @change="togglePage"/>全选本页
      </label>
      <button v-if="people.length>size && people.length<=batchLimit && selected.size<people.length" class="link"
        :aria-label="'全选筛选结果（'+people.length+' 人）'" :disabled="disabled"
        @click="selected=new Set(people.map(p=>p.id))">全选<span>筛选结果</span>{{people.length}} 人</button>
      <span v-if="people.length>batchLimit" class="hint">每批最多 {{batchLimit}} 人</span>
      <strong v-if="selected.size" aria-live="polite">已选 {{selected.size}} 人</strong>
      <button v-if="selected.size" class="link" @click="selected=new Set()">清空选择</button>
    </div>
    <div class="inline batch-actions">
      <button v-for="action in actions" :key="action.key" class="btn small"
        :disabled="disabled || !selected.size" :class="{primary:action.key==='quotas' && selected.size}"
        :title="selected.size ? action.label : '请先勾选员工'" @click="open(action)">
        <component :is="action.icon"/>{{ action.label }}
      </button>
    </div>
  </div>
  <EmployeeBatchDialog v-if="editing" :action="editing.action.key" :title="editing.action.label" :people="editing.people"
    @close="editing=undefined" @refresh="refresh"/>
</template>

<style scoped>
.batch-bar{position:sticky;top:0;z-index:2;display:flex;flex-wrap:wrap;justify-content:space-between;align-items:center;gap:8px 14px;padding:10px 22px;border-top:1px solid var(--border);box-shadow:0 1px var(--border);background:#fbfcfd;color:var(--soft);font-size:13px}
.batch-bar.active{background:#eff9f5}
.selection{flex-wrap:wrap;gap:0 14px}
.selection input{margin:0;cursor:pointer}
.selection label{cursor:pointer;min-height:30px}
.selection strong{color:var(--primary)}
.selection .hint{margin:0}
@media(max-width:780px){
  .batch-bar{padding:9px 15px;gap:5px}
  .selection{column-gap:10px}
  .selection button span{display:none}
  .batch-actions{width:100%;gap:6px}
  .batch-actions .btn{flex:1;gap:5px;padding:0 4px}
}
@media(max-width:365px){.batch-actions .btn svg{display:none}}
</style>
