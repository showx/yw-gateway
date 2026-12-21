<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ElMessage, ElSelect, ElOption } from 'element-plus'
import { Search, SlidersHorizontal, ChevronDown } from 'lucide-vue-next'
import { api, reload, reportRange, type ReportFiltersValue } from './api'
import { weekdays, hourLabel } from './analytics'

type Named = { id:number; name:string; employee_id?:number }
type Options = { employees:Named[];teams:Named[];keys:Named[];channels:Named[];models:string[];departments:string[];legacy_channels:string[] }
const props=defineProps<{value:ReportFiltersValue;loading:boolean;dashboard?:boolean}>()
const emit=defineEmits<{apply:[value:ReportFiltersValue];dirty:[value:boolean]}>()
const options=ref<Options>()
const failed=ref(false)
const form=ref<ReportFiltersValue>({})
const expanded=ref(false)
const dates=['今天','昨天','本周','近 7 天','近 30 天','本月','上月']
const chosen=ref(props.dashboard?'本月':'')
const currentRange=computed(()=>{
  const matches=(label:string)=>{
    const r=reportRange(label)
    return r.from===form.value.from && r.to===form.value.to
  }
  return chosen.value && matches(chosen.value) ? chosen.value : dates.find(matches)
})
const extra=['team_id','department','department_empty','auth_type','status','estimated','request_id','review','weekday','hour','code','min_ms']
const extraCount=computed(()=>extra.filter(k=>form.value[k]).length)
watch(()=>props.value,v=>{
  form.value={...v}
  if (extraCount.value) expanded.value=true
},{immediate:true})
let seq=0
async function loadOptions(){
  const token=++seq
  try {
    const data=await api<Options>('/report-options')
    if(token===seq) {options.value=data;failed.value=false}
  } catch {if(token===seq) failed.value=true}
}
watch(reload,loadOptions,{immediate:true})
const owners=computed(()=>new Map(options.value?.employees.map(e=>[e.id,e.name])))
const keys=computed(()=>options.value?.keys.filter(k=>!form.value.employee_id || String(k.employee_id)===form.value.employee_id) || [])
function syncKey(){
  if(form.value.key_id && !keys.value.some(k=>String(k.id)===form.value.key_id)) delete form.value.key_id
}
const channel=computed({
  get:()=>form.value.channel_empty ? 'empty' : form.value.channel ? 'name:'+form.value.channel : form.value.channel_id || '',
  set:(val:string)=>{
    const f=form.value
    delete f.channel_id;delete f.channel;delete f.channel_empty
    if(!val)return
    if(val==='empty'){ f.channel_empty='1';f.channel_id='0' }
    else if(val.startsWith('name:')){ f.channel_id='0';f.channel=val.slice(5) }
    else f.channel_id=val
  }
})
const department=computed({
  get:()=>form.value.department_empty ? 'empty' : form.value.department ? 'name:'+form.value.department : '',
  set:(val:string)=>{
    delete form.value.department;delete form.value.department_empty
    if(val==='empty')form.value.department_empty='1'
    else if(val) form.value.department=val.slice(5)
  }
})
function cleaned(value:ReportFiltersValue) {
  return Object.fromEntries(Object.entries(value).filter(([,v])=>v!=null).map(([k,v])=>[k,String(v).trim()]).filter(([,v])=>v).sort(([a],[b])=>a.localeCompare(b)))
}
const dirty=computed(()=>JSON.stringify(cleaned(form.value))!==JSON.stringify(cleaned(props.value)))
watch(dirty,value=>emit('dirty',value),{immediate:true})
function apply(){
  const v=cleaned(form.value)
  if (v.from && v.to && v.from>v.to) return ElMessage.warning('开始日期不能晚于结束日期')
  if (props.dashboard && (!v.from||!v.to||Date.parse(v.to)-Date.parse(v.from)>365*86400000)) return ElMessage.warning('请选择完整日期，看板最多查询 366 天')
  if (v.code && !/^[1-5]\d{2}$/.test(v.code)) return ElMessage.warning('HTTP 状态码应为 100 至 599')
  if (v.min_ms && (!/^\d+$/.test(v.min_ms) || !Number.isSafeInteger(Number(v.min_ms)))) return ElMessage.warning('最短耗时应为非负整数，单位为毫秒')
  emit('apply',v)
}
function reset(){
  expanded.value=false
  chosen.value=props.dashboard?'本月':''
  form.value=props.dashboard?reportRange():{}
  apply()
}
function quick(label:string){
  chosen.value=label
  Object.assign(form.value,reportRange(label))
  apply()
}
</script>
<template>
  <form class="panel report-filters" @submit.prevent="apply">
    <div class="period">
      <div class="ranges">
        <button type="button" v-for="d in dates" :key="d" :disabled="loading" :aria-pressed="currentRange===d" @click="quick(d)">{{ d }}</button>
      </div>
      <div class="date-inputs">
        <input type="date" aria-label="开始日期" :required="dashboard" v-model="form.from"/>
        <span>至</span>
        <input type="date" aria-label="结束日期" :required="dashboard" v-model="form.to"/>
      </div>
    </div>
    <div class="main">
      <div class="fields">
        <ElSelect v-model="form.employee_id" clearable filterable aria-label="员工" placeholder="全部员工" @change="syncKey">
          <ElOption v-for="e in options?.employees" :key="e.id" :value="String(e.id)" :label="e.name+' #'+e.id"/>
        </ElSelect>
        <ElSelect v-model="form.key_id" clearable filterable aria-label="密钥" placeholder="全部密钥">
          <ElOption v-for="k in keys" :key="k.id" :value="String(k.id)" :label="(owners.get(k.employee_id!)||'')+' · '+k.name+' #'+k.id"/>
        </ElSelect>
        <ElSelect v-model="channel" clearable filterable aria-label="渠道" placeholder="全部渠道">
          <ElOption v-for="ch in options?.channels" :key="ch.id" :value="String(ch.id)" :label="ch.name+' #'+ch.id"/>
          <ElOption v-for="n in options?.legacy_channels" :key="'name:'+n" :value="'name:'+n" :label="n+'（历史）'"/>
          <ElOption value="empty" label="未记录渠道"/>
        </ElSelect>
        <ElSelect v-model="form.model" clearable filterable aria-label="模型" placeholder="全部模型">
          <ElOption v-for="n in options?.models" :key="n" :value="n" :label="n"/>
        </ElSelect>
      </div>
      <div class="tools">
        <button type="button" class="link more" :aria-expanded="expanded" @click="expanded=!expanded"><SlidersHorizontal/>更多{{extraCount?' ('+extraCount+')':''}}<ChevronDown/></button>
        <button class="btn small primary" :disabled="loading"><Search/>{{loading?'查询中':'查询'}}</button>
        <button type="button" class="link" :disabled="loading" @click="reset">重置</button>
      </div>
    </div>
    <div v-if="expanded" class="fields extra">
      <ElSelect v-model="form.team_id" clearable filterable aria-label="当前分组" placeholder="全部分组">
        <ElOption value="0" label="未分组"/>
        <ElOption v-for="t in options?.teams" :key="t.id" :value="String(t.id)" :label="t.name"/>
      </ElSelect>
      <ElSelect v-model="department" clearable filterable aria-label="部门" placeholder="全部部门">
        <ElOption value="empty" label="未分部门"/>
        <ElOption v-for="d in options?.departments" :key="d" :value="'name:'+d" :label="d"/>
      </ElSelect>
      <ElSelect v-model="form.auth_type" clearable aria-label="认证方式" placeholder="全部认证方式">
        <ElOption value="chatgpt" label="ChatGPT 授权"/><ElOption value="api_key" label="API Key"/><ElOption value="unknown" label="未记录认证方式"/>
      </ElSelect>
      <ElSelect v-model="form.status" clearable aria-label="调用状态" placeholder="全部状态">
        <ElOption value="success" label="成功"/><ElOption value="error" label="失败"/><ElOption value="pending" label="处理中"/><ElOption value="limited" label="限流或额度不足 (429)"/><ElOption value="server_error" label="服务错误 (5xx)"/>
      </ElSelect>
      <ElSelect v-model="form.estimated" clearable aria-label="计量类型" placeholder="全部计量类型">
        <ElOption value="true" label="估算"/><ElOption value="false" label="非估算结算"/>
      </ElSelect>
      <ElSelect v-model="form.review" clearable aria-label="费用核对" placeholder="全部核对类型">
        <ElOption value="pending" label="待核对"/><ElOption value="done" label="已核对"/>
        <ElOption value="all" label="全部异常费用"/><ElOption value="overage" label="超额未扣"/><ElOption value="uncertain" label="上游费用不确定"/>
      </ElSelect>
      <ElSelect v-model="form.weekday" clearable aria-label="星期" placeholder="全部星期">
        <ElOption v-for="(label,i) in weekdays" :key="i" :value="String(i)" :label="label"/>
      </ElSelect>
      <ElSelect v-model="form.hour" clearable aria-label="开始时段" placeholder="全部时段">
        <ElOption v-for="i in 24" :key="i" :value="String(i-1)" :label="hourLabel(i-1)"/>
      </ElSelect>
      <label class="numeric"><span v-if="form.code">HTTP</span><input type="search" inputmode="numeric" v-model="form.code" aria-label="HTTP 状态码" placeholder="HTTP 状态码" maxlength="3"/></label>
      <label class="numeric"><span v-if="form.min_ms">耗时 ≥</span><input type="search" inputmode="numeric" v-model="form.min_ms" aria-label="最短耗时（毫秒）" placeholder="最短耗时 (ms)" maxlength="16"/><span v-if="form.min_ms">ms</span></label>
      <input class="request-id" type="search" v-model="form.request_id" aria-label="请求 ID" placeholder="请求 ID 精确查询" maxlength="64"/>
    </div>
    <small v-if="expanded && form.team_id">按分组当前成员统计，包含入组前的调用。</small>
    <small v-if="failed" class="danger">筛选项加载失败 <button type="button" @click="loadOptions">重试</button></small>
    <small v-if="dirty && !loading" class="unsaved" role="status">条件已修改，点击「查询」更新结果。</small>
  </form>
</template>
<style scoped>
.report-filters{padding:17px 20px;display:grid;gap:13px;container-type:inline-size}
.period,.main,.tools,.ranges,.date-inputs{display:flex;align-items:center;gap:10px}
.period,.main{justify-content:space-between;flex-wrap:wrap}
.tools{gap:16px;margin-left:auto}
.date-inputs{font-size:13px;color:var(--muted)}
.date-inputs input,.extra input.request-id{height:34px;padding:0 8px;font-size:13px}
.ranges{gap:2px;flex-wrap:wrap}
.ranges button{font-size:13px;padding:8px 11px;white-space:nowrap;color:var(--soft);border-radius:7px}
.ranges button:hover{background:#f5f8fa}
.ranges button[aria-pressed=true]{color:var(--primary);background:#e4f5ef;font-weight:600}
.fields{display:grid;gap:10px;flex:1;grid-template-columns:repeat(4,minmax(110px,1fr))}
.extra{grid-template-columns:repeat(6,minmax(0,1fr));border-top:1px solid var(--border);padding-top:13px}
.numeric{display:flex;align-items:center;background:white;gap:5px;padding-inline:9px;border:1px solid #dbe3e8;border-radius:8px;color:var(--muted);white-space:nowrap;font-size:12px}
.numeric:focus-within{border-color:var(--primary)}
.extra .numeric input[type=search]{border:none;box-shadow:none;height:32px;padding:0;color:var(--ink);font-size:13px}
.request-id{grid-column:span 2}
@container(max-width:960px){.extra{grid-template-columns:repeat(4,minmax(0,1fr))}}
.fields :deep(.el-select__wrapper){font-size:13px;min-height:34px;box-shadow:0 0 0 1px #dbe3e8 inset}
.fields :deep(input.el-select__input){height:22px;line-height:22px;border:none;padding:0;background:none;box-shadow:none}
.more{color:var(--soft)}.more[aria-expanded=true] svg:last-child{transform:rotate(180deg)}
.unsaved{margin:0;color:#955b18}
@container(max-width:720px){
  .fields,.extra{grid-template-columns:1fr 1fr;width:100%;flex-basis:100%}
  .request-id{grid-column:1/-1}
}
@container(max-width:480px){
  .date-inputs{width:100%;gap:5px}.date-inputs input{font-size:12px;padding-inline:4px}
  .ranges{width:100%;gap:0;justify-content:space-between}
  .ranges button{padding:7px 4px;font-size:12px}
}
</style>
