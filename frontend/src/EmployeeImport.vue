<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { ElDialog, ElMessage } from 'element-plus'
import { Check, Copy, Download, Eye, EyeOff, FileUp, KeyRound, UsersRound } from 'lucide-vue-next'
import { api, ask, copy, when, type Channel, type Route } from './api'
import { employeeConnection } from './employeeChannels'
import { exportKeysCSV, parseRoster } from './employeeImport'
import { periods, type Quotas } from './employeeQuota'
import type { Team } from './teamAdmin'
import KeyExpiry from './KeyExpiry.vue'

const props = defineProps<{
  initialTeam:number
  teams:Team[]
  people:{name:string}[]
  channels:Channel[]
  models:Route[]
}>()
const emit = defineEmits<{ done:[], imported:[team:number], refresh:[] }>()
type Row = {id:number;name:string;key:string}
type Result = {created:Row[];skipped:string[]}
const teamID = ref(props.initialTeam || (props.teams.length===1 ? props.teams[0].id : 0))
const team = computed(()=>props.teams.find(t=>t.id===teamID.value))
const available = computed(()=>employeeConnection({
  channel_ids:[],models:[],team_channel_ids:team.value?.channel_ids,team_models:team.value?.models,
},props.channels,props.models,'','').teamModels)
const roster = ref('')
const preview = computed(()=>parseRoster(roster.value,props.people))
const skipCount = computed(()=>preview.value.existing.length + preview.value.duplicates.length)
const expiry = ref<string|null|undefined>(null)
const quotas = ref<Quotas>({daily_quota:0,weekly_quota:0,quota:0,total_quota:0})
const fileInput = ref<HTMLInputElement>()
const reading = ref(false)
const busy = ref(false)
const receipt = ref<Result & {team:string,available:boolean,duplicates:string[]}>()
const copied = ref(new Set<number>())
let exported = false
const visible = ref(0)
const canSubmit = computed(()=>team.value && !reading.value && !busy.value && !preview.value.invalid.length &&
  preview.value.names.length>0 && preview.value.names.length<=200 && expiry.value!==undefined)

async function readFile() {
  const input = fileInput.value
  const file = input?.files?.[0]
  if (!input || !file) return
  input.value = ''
  if (!/\.(csv|txt|tsv)$/i.test(file.name) || file.size>512*1024)
    return ElMessage.warning('请选用 512 KB 以内的 CSV、TXT 或 TSV 文件，也可以直接粘贴姓名列')
  reading.value = true
  try {
    const text = new TextDecoder('utf-8',{fatal:true}).decode(await file.arrayBuffer())
    if (text.includes('\0')) throw new Error()
    roster.value = text
  } catch {
    ElMessage.warning('读取失败，请将文件另存为 UTF-8，或直接粘贴姓名列')
  } finally { reading.value = false }
}

let disposed = false
function warnOnExit(event:BeforeUnloadEvent) {
  if (busy.value || receipt.value?.created.length) {
    event.preventDefault()
    event.returnValue = true
  }
}
window.addEventListener('beforeunload',warnOnExit)
onBeforeUnmount(()=>{
  disposed = true
  window.removeEventListener('beforeunload',warnOnExit)
  receipt.value = undefined
})

async function submit() {
  const selected = team.value
  if (!selected || !canSubmit.value || receipt.value) return
  if (expiry.value && Date.parse(expiry.value)<=Date.now())
    return ElMessage.warning('请选择晚于当前时间的有效期')
  const {names,existing,duplicates} = preview.value
  const hasModels = available.value.length>0
  busy.value = true
  try {
    // Send only the reviewed additions. The server rechecks for names added since preview.
    const data = await api<Result>('/employees/import','POST',{
      team_id:selected.id,version:selected.version,names,...quotas.value,key_expires_at:expiry.value,
    })
    if (disposed) return
    receipt.value = {team:selected.name,available:hasModels,created:data.created,skipped:[...existing,...data.skipped],duplicates}
    emit('imported',selected.id)
  } catch {
    // Keep the draft and refresh group versions and names before a retry.
    if (!disposed) emit('refresh')
  } finally { busy.value=false }
}
async function copyKey(row:Row) {
  if (await copy(row.key)) copied.value.add(row.id)
  else visible.value = row.id
}
function download() {
  const data = receipt.value
  if (!data?.created.length) return
  const blob = new Blob([exportKeysCSV(data.team,data.created)],{type:'text/csv;charset=utf-8'})
  const link = document.createElement('a')
  link.href = URL.createObjectURL(blob)
  link.download = 'yw-keys-'+teamID.value+'-'+Date.now()+'.csv'
  link.click()
  exported = true
  window.setTimeout(()=>URL.revokeObjectURL(link.href),1000)
}
async function closeReceipt() {
  const left = (receipt.value?.created.length ?? 0) - copied.value.size
  if (!exported && left>0 && !await ask('确认已保存所有 Key？',
    '还有 '+left+' 把 Key 未点击复制。关闭后无法找回，请先复制或导出 CSV。','已另行保存，关闭')) return
  emit('done')
}
</script>

<template>
  <ElDialog :model-value="true" width="640px" :title="receipt ? '导入结果' : '批量导入员工'"
    :close-on-click-modal="false" :show-close="!busy && !receipt" :close-on-press-escape="!busy && !receipt" @close="emit('done')">
    <div v-if="receipt" class="stack batch">
      <div>
        <div class="summary"><KeyRound/>{{receipt.team}} · 已生成 {{receipt.created.length}} 把 Key</div>
        <small v-if="receipt.created.length">{{expiry ? when(expiry)+' 到期（上海时间）' : '长期有效'}} · 已复制 {{copied.size}} / {{receipt.created.length}}</small>
        <small v-if="receipt.duplicates.length" class="scroll">已合并重复项 · {{receipt.duplicates.join('、')}}</small>
        <small v-if="receipt.skipped.length" class="scroll">已有员工，未发新 Key · {{receipt.skipped.join('、')}}</small>
      </div>
      <template v-if="receipt.created.length">
        <div class="notice">
          关闭后无法再查看完整 Key。请逐人私发，或导出 CSV 妥善保管。文件含全部明文 Key，请勿群发。
          <div v-if="!receipt.available">本组暂无可用模型，配置好分组授权后才能调用。</div>
        </div>
        <div class="key-list">
          <div v-for="row in receipt.created" :key="row.id" class="key-row">
            <strong>{{row.name}}</strong>
            <code v-if="visible!==row.id">{{row.key.slice(0,14)}}…</code>
            <button type="button" class="icon-btn" :aria-label="(visible===row.id?'隐藏':'显示')+row.name+' 的 Key'" @click="visible=visible===row.id?0:row.id">
              <EyeOff v-if="visible===row.id"/><Eye v-else/>
            </button>
            <button type="button" class="link" @click="copyKey(row)">
              <template v-if="copied.has(row.id)"><Check/>已复制</template><template v-else><Copy/>复制 Key</template>
            </button>
            <code v-if="visible===row.id" class="secret">{{row.key}}</code>
          </div>
        </div>
      </template>
      <div class="footer">
        <button v-if="receipt.created.length" class="btn" @click="download"><Download/>导出 Key 明细 CSV</button>
        <button class="btn primary" @click="closeReceipt">{{receipt.created.length?'已保存，关闭':'关闭'}}</button>
      </div>
    </div>
    <div v-else-if="!teams.length" class="stack batch">
      <p>请先创建分组并分配共享账号，再按名单发放 Key。</p>
      <div class="footer"><a class="btn primary" href="#teams">前往分组与权限</a></div>
    </div>
    <form v-else class="stack batch" @submit.prevent="submit">
      <fieldset :disabled="busy || reading" class="stack">
        <div>
          <div class="pair">
            <label class="field"><span>导入分组</span>
              <select v-model="teamID" required>
                <option :value="0" disabled>选择分组</option>
                <option v-for="t in teams" :key="t.id" :value="t.id">{{t.name}}</option>
              </select>
            </label>
            <KeyExpiry v-model="expiry" label="Key 有效期"/>
          </div>
          <div v-if="team" class="access" :class="{warning:!available.length}">
            <template v-if="available.length">继承分组模型 · {{available.join('、')}}</template>
            <template v-else>本组暂无可用模型。可以先生成 Key，分配并启用分组账号和模型后才能调用。</template>
          </div>
          <small v-else>新员工将自动启用，继承所选分组的 ChatGPT 账号和模型。</small>
        </div>
        <div class="field">
          <div class="switch-row">
            <label class="block-title" for="roster">员工名单</label>
            <input ref="fileInput" type="file" hidden accept=".txt,.csv,.tsv" @change="readFile"/>
            <button type="button" class="link" @click="fileInput?.click()"><FileUp/>读取 TXT / CSV / TSV</button>
          </div>
          <textarea id="roster" v-model="roster" rows="5" spellcheck="false" autocomplete="off"
            :placeholder="'粘贴 Excel 姓名列，或直接输入名单，例如\n张三\n李四\n王五'"/>
          <small>每行一人，也可用逗号或顿号分隔。多列表请保留「姓名」表头，文件请用 UTF-8。</small>
          <div v-if="roster.trim()" class="preview" aria-live="polite">
            <div class="summary"><UsersRound/>待新增 {{preview.names.length}} 人<span v-if="skipCount"> · 跳过 {{skipCount}} 条</span></div>
            <div v-if="preview.names.length" class="scroll">{{preview.names.join('、')}}</div>
            <div v-if="preview.existing.length" class="scroll warning">已有员工 · {{preview.existing.join('、')}}。保留原分组和 Key，重名请加工号区分。</div>
            <div v-if="preview.duplicates.length" class="scroll warning">名单重复 · {{preview.duplicates.join('、')}}</div>
            <div v-if="preview.invalid.length" class="scroll danger" role="alert">{{preview.invalid.join('。')}}</div>
            <div v-if="preview.names.length>200" class="danger" role="alert">一次最多新增 200 人，请分批导入。</div>
          </div>
        </div>
        <details @invalid.capture="($event.currentTarget as HTMLDetailsElement).open=true">
          <summary>每人消费额度（USD） · {{Object.values(quotas).some(Boolean)?'已设置':'不限'}}</summary>
          <div class="pair limits">
            <label class="field" v-for="p in periods" :key="p.limit"><span>{{p.title}}额度</span>
              <input v-model.number="quotas[p.limit]" type="number" step="any" min="0" max="100000000" required/>
            </label>
          </div>
          <small>0 表示不限。额度按员工独立计算，任一项用尽即暂停该员工的调用。</small>
        </details>
      </fieldset>
      <div class="footer">
        <small>每人一把独立 Key，仅显示一次</small>
        <button type="button" class="btn" :disabled="busy" @click="emit('done')">取消</button>
        <button class="btn primary" :disabled="!canSubmit"><KeyRound/>{{busy?'正在导入…':preview.names.length?'生成 '+preview.names.length+' 把 Key':'导入并生成 Key'}}</button>
      </div>
    </form>
  </ElDialog>
</template>

<style scoped>
.batch{gap:16px;overflow-wrap:anywhere}
fieldset{margin:0;padding:0;border:0;gap:14px}
textarea{resize:vertical;min-height:110px;max-height:34vh;font:inherit;color:var(--ink);line-height:1.55;border:1px solid #d5dee4;border-radius:8px;padding:10px 12px}
textarea:focus{outline:none;border-color:#33947e;box-shadow:0 0 0 3px #11897513}
.preview,.access{border-radius:8px;background:#f5f8fa;padding:10px 12px;font-size:13px;line-height:1.6}
.access{color:var(--primary);background:#ecf8f4;margin-top:8px;max-height:72px;overflow:auto}
.access.warning{background:#fff7e6}.warning{color:#8e5b0c}
.scroll{max-height:70px;overflow:auto;margin-top:4px}
.summary{display:flex;align-items:center;gap:6px;flex-wrap:wrap;font-weight:600;color:var(--primary)}
.summary svg{width:17px;height:17px}
summary{cursor:pointer;color:var(--ink);font-weight:500}
.limits{margin:12px 0 6px;grid-template-columns:repeat(4,minmax(0,1fr))}
.key-list{max-height:46vh;overflow:auto;border:1px solid var(--border);border-radius:9px}
.key-row{display:grid;grid-template-columns:minmax(0,1fr) auto 32px 80px;gap:10px;align-items:center;padding:9px 12px}
.key-row+.key-row{border-top:1px solid var(--border)}
.key-row code{color:var(--muted)}
.key-row .icon-btn{grid-column:3}
code.secret{grid-column:1/-1;color:var(--ink);user-select:all;border-radius:6px;background:#f3f7f8;padding:8px}
.footer{flex-wrap:wrap}
.footer small{margin:0 auto 0 0}
@media(max-width:540px){
  .limits{grid-template-columns:1fr 1fr}
  .footer small{width:100%}
  .key-row{grid-template-columns:minmax(0,1fr) 32px 80px;gap:3px 6px}
  .key-row .icon-btn{grid-column:2;grid-row:1/3}
  .key-row .link{grid-column:3;grid-row:1/3}
  .key-row code:not(.secret){grid-column:1;grid-row:2}
  .key-row .secret{grid-row:3}
  .footer .btn{flex-grow:1}
}
</style>
