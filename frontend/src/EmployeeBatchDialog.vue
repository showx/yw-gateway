<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef } from 'vue'
import { ElDialog, ElMessage } from 'element-plus'
import { ArrowRight } from 'lucide-vue-next'
import { api, settings } from './api'
import { periods } from './employeeQuota'
import { prepareBatch, quotaDraft, type BatchEmployee } from './employeeBatch'

const props = defineProps<{action:'quotas'|'rpm'|'enabled', title:string, people:BatchEmployee[]}>()
const emit = defineEmits<{close:[], refresh:[]}>()
const quotas = ref(quotaDraft())
const rpm = ref('')
const inherit = ref(false)
const globalRPM = computed(()=>settings.value?.traffic_policy?.rpm)
const enabled = ref<boolean|null>(null)
const busy = ref(false)
const error = ref('')
const review = shallowRef<Exclude<ReturnType<typeof prepareBatch>,string>>()
const names = computed(()=>props.people.slice(0,4).map(p=>p.name).join('、')+(props.people.length>4?' 等':''))
const hasDelta = computed(()=>periods.some(p=>quotas.value[p.limit].mode!=='set'))
const effect = computed(()=>{
  if (props.action==='enabled') return enabled.value===null ? '仅调整员工状态，保留原有密钥、渠道授权和历史用量。' :
    enabled.value ? '启用后，仍然有效的密钥可按原有权限恢复调用。请确认持有人仍获授权。' :
      '停用后，所选员工的所有密钥都将暂停接受新请求。已受理的请求可能继续完成。'
  if (props.action==='rpm') return '同一员工的所有密钥合并计数。修改对新请求生效。'
  return '额度按人独立计算，保留已用金额。任一周期用尽都会暂停新请求。'
})

let disposed = false
onBeforeUnmount(()=>{ disposed = true })
function preview() {
  const draft = props.action==='quotas' ? {quotas:quotas.value} :
    props.action==='rpm' ? {rpm:inherit.value ? null : rpm.value} : {enabled:enabled.value}
  const result = prepareBatch(props.people,draft)
  if (typeof result==='string') { error.value = result; return }
  error.value = ''
  review.value = result
}
async function save() {
  const plan = review.value
  if (!plan?.updated || busy.value || error.value) return
  busy.value = true
  try {
    const result = await api<{updated:number}>('/employees/batch','POST',plan.body,undefined,'inline')
    if (disposed) return
    if (result.updated!==plan.updated) {
      ElMessage.warning('实际更新 '+result.updated+' 人，与预览不一致，请核对刷新后的名单')
    } else {
      ElMessage.success('已更新 '+result.updated+' 名员工'+(plan.rows.length>result.updated?'，其余员工保持不变':''))
    }
    emit('refresh')
  } catch (e) {
    // A lost write receipt must not offer a one-click repeat of an increase.
    error.value = e instanceof Error ? e.message : '更新结果未确认，请刷新核对'
  } finally { busy.value = false }
}
</script>

<template>
  <ElDialog :model-value="true" :title="review ? '确认'+title : title" width="630px"
    :close-on-click-modal="false" :close-on-press-escape="!busy" :show-close="!busy"
    @close="review && error ? emit('refresh') : emit('close')">
    <form v-if="!review" class="stack" @submit.prevent="preview" @input="error=''" @change="error=''">
      <div class="summary"><strong>已选 {{people.length}} 人</strong><span>{{names}}</span></div>
      <template v-if="action==='quotas'">
        <div>
          <div class="block-title">每人额度（USD）</div>
          <p class="hint">留空保持原额度，设为 0 取消该周期的上限。</p>
          <div class="quota-fields" v-for="p in periods" :key="p.limit">
            <label :for="'batch-'+p.id">{{p.title}}额度</label>
            <select v-model="quotas[p.limit].mode" :aria-label="p.title+'调整方式'">
              <option value="set">设为</option><option value="add">增加</option><option value="subtract">减少</option>
            </select>
            <div class="with-icon amount">
              <span>$</span>
              <input :id="'batch-'+p.id" v-model="quotas[p.limit].amount" inputmode="decimal" maxlength="24"
                :placeholder="quotas[p.limit].mode==='set'?'保持不变':'输入金额'"/>
            </div>
          </div>
          <p v-if="hasDelta" class="hint">增减时跳过原本不限的周期。减少后的额度须大于 0。</p>
        </div>
      </template>
      <template v-else-if="action==='rpm'">
        <label class="field"><span>每人每分钟请求上限（RPM）</span>
          <input v-model="rpm" inputmode="numeric" :disabled="inherit" :placeholder="inherit?'跟随全局':'输入 0 至 100000，0 表示不限'"/>
        </label>
        <label class="inline inherit"><input type="checkbox" v-model="inherit"/>跟随全局设置
          <span v-if="globalRPM!=null">（当前{{globalRPM ? globalRPM+' 次/分钟' : '不限次数'}}）</span>
        </label>
      </template>
      <div v-else class="pair state" role="group" aria-label="员工状态">
        <button type="button" :aria-pressed="enabled===true" @click="enabled=true; error=''">启用员工</button>
        <button type="button" :aria-pressed="enabled===false" @click="enabled=false; error=''">停用员工</button>
      </div>
      <p class="hint">{{effect}}</p>
      <p v-if="error" class="notice" role="alert">{{error}}</p>
      <div class="footer">
        <button type="button" class="btn" @click="emit('close')">取消</button>
        <button class="btn primary">预览变更<ArrowRight/></button>
      </div>
    </form>
    <div v-else class="stack">
      <div>
        <div class="summary"><strong>将更新 {{review.updated}} 人</strong>
          <span>已选 {{people.length}} 人 · {{people.length-review.updated}} 人不变</span>
        </div>
        <p class="hint">{{effect}}</p>
      </div>
      <div v-if="review.reached || review.unlimited.length" class="notice" role="alert">
        <div v-if="review.unlimited.length">将取消所选员工的{{review.unlimited.join('、')}}额度上限。</div>
        <div v-if="review.reached">{{review.reached}} 人已用金额达到或超过新上限，新请求将被拒绝。</div>
      </div>
      <div class="roster" aria-label="逐人预览" tabindex="0">
        <div v-for="{person,changes} in review.rows" :key="person.id" class="entry">
          <div class="identity"><strong>{{person.name}}</strong>
            <small>{{person.team_name || '未分组'}} · #{{person.id}}{{person.enabled?'':' · 已停用'}}</small>
          </div>
          <div>
            <p v-if="!changes.length">保持不变</p>
            <div v-for="c in changes" :key="c.title" class="change" :class="{skipped:c.skipped}">
              <span>{{c.title}}</span><span>{{c.before}}</span><ArrowRight :size="13"/>
              <strong :class="{danger:c.reached}">{{c.after}}</strong>
              <small v-if="c.spent" :class="{danger:c.reached}">已用 {{c.spent}}{{c.reached?' · 已达新上限':''}}</small>
            </div>
          </div>
        </div>
      </div>
      <p v-if="error" class="notice" role="alert">{{error}}</p>
      <div class="footer">
        <button v-if="error" class="btn primary" @click="emit('refresh')">刷新名单</button>
        <template v-else>
          <button class="btn" :disabled="busy" @click="review=undefined">返回修改</button>
          <button class="btn primary" :class="{stop:action==='enabled' && !enabled}"
            :disabled="busy || !review.updated" @click="save">
            {{busy ? '提交中…' : review.updated ? '确认更新 '+review.updated+' 人' : '没有变更'}}
          </button>
        </template>
      </div>
    </div>
  </ElDialog>
</template>

<style scoped>
.summary{display:flex;align-items:center;gap:12px;padding:10px 13px;border-radius:8px;background:#ecf8f4;color:var(--primary)}
.summary strong{flex:none}.summary span{font-size:13px;color:var(--soft);overflow:hidden;white-space:nowrap;text-overflow:ellipsis}
.quota-fields{display:grid;grid-template-columns:90px 108px 1fr;gap:12px;align-items:center;margin-top:12px}
.amount{min-width:0}.amount span{position:absolute;left:13px;top:9px;color:var(--muted);pointer-events:none}
.inherit{cursor:pointer;flex-wrap:wrap;gap:4px}
.state button{border:1px solid var(--border);border-radius:8px;padding:14px}
.state [aria-pressed=true]{border-color:var(--primary);color:var(--primary);background:#ecf8f4}
.state button:last-of-type[aria-pressed=true]{border-color:var(--red);color:var(--red);background:#fff3f2}
.btn.primary.stop{background:var(--red)}
.roster{border:1px solid var(--border);border-radius:9px;max-height:40vh;overflow:auto;font-size:13px;font-variant-numeric:tabular-nums}
.entry{display:grid;grid-template-columns:32% 1fr;gap:14px;align-items:center;padding:11px 14px;overflow-wrap:anywhere}
.entry+.entry{border-top:1px solid var(--border)}
.identity strong{color:var(--ink);font-size:14px}
.change{display:flex;align-items:center;flex-wrap:wrap;gap:3px 8px}
.change+.change{margin-top:8px}
.change strong{color:var(--primary)}
.change.skipped,.skipped strong{color:var(--muted)}
.change strong.danger{color:var(--red)}
.change small{margin:0}
@media(max-width:560px){
  .quota-fields{grid-template-columns:auto 78px minmax(0,1fr);gap:8px;font-size:13px}
  .quota-fields select{padding:0 6px}
  .amount input:not([type=checkbox]){padding:0 5px 0 24px}
  .amount span{left:9px}
  .entry{grid-template-columns:1fr;gap:9px}
  .identity{display:flex;align-items:baseline;gap:0 10px;flex-wrap:wrap}
}
</style>
