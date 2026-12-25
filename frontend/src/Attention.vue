<script setup lang="ts">
import {usageCertificateWarning} from './browserTrust'
import {computed,h,onBeforeUnmount,ref,watch} from 'vue'
import {ElDialog,ElNotification,ElPopover} from 'element-plus'
import {Bell,CheckCheck,ChevronRight,Coins,KeyRound,Network,ReceiptText,ShieldAlert,ShieldCheck,Timer,TrendingUp} from 'lucide-vue-next'
import {api,attentionRefresh,int,reload,session,usd,when} from './api'
import {attentionTracker,failureLogLink,quietTask,usageLogLink,type AttentionAlerts} from './attention'
import {useOperations} from './useOperations'

type Counts=AttentionAlerts & {reauth:number;pending:number;expiring:number;warning:number}
const counts=ref<Counts>()
const open=ref(false)
const details=ref(false)
const alerts=computed(()=>counts.value?.usage_alerts || [])
const failures=computed(()=>counts.value?.channel_failures || [])
const quietWarning=computed(()=>quietTask(counts.value))
const reauthLink='#channels?status=reauth'
const failed=ref(false)
const {state,failed:healthError,refresh}=useOperations()
const tracker=attentionTracker()
let notice:ReturnType<typeof ElNotification> | undefined
function showAlerts(){
  notice?.close()
  open.value=false
  details.value=true
}
function notify(data:Counts){
  if(document.visibilityState!=='visible' || !session.value?.authenticated) return
  const {usage,channels,failures,quiet}=tracker.update(data)
  if(!usage.length && !channels.length && !failures.length && !quiet){
    if(!data.reauth && !data.usage_alerts?.length && !data.channel_failures?.length && !quietWarning.value) notice?.close()
    return
  }
  notice?.close()
  // One toast per poll, with distinct keyboard-accessible actions. Render
  // names as text, since both employee and channel names are user-provided.
  const toast=ElNotification({
    type:'warning',title:'网关告警',position:'bottom-right',duration:9000,
    customClass:'yw-attention-toast',
    message:h('div',[
      quiet ? h('a',{href:quiet.href,onClick:()=>jump(quiet.href)},[
        h('span',quiet.name),
        h('strong','查看活动请求')
      ]) : null,
      failures.length ? h('button',{type:'button',onClick:()=>{notice?.close();open.value=true}},[
        h('span',failures.length===1 ? failures[0].name || '渠道 #'+failures[0].channel_id : int(failures.length)+' 个渠道'),
        h('strong','近 15 分钟多次出现 5xx · 查看详情')
      ]) : null,
      usage.length ? h('button',{type:'button',onClick:showAlerts},[
        h('span',usage.length===1 ? usage[0].employee : int(usage.length)+' 名员工'),
        h('strong','异常消耗 · 查看明细')
      ]) : null,
      channels.length ? h('a',{href:reauthLink,onClick:()=>jump(reauthLink)},[
        h('span',channels.length===1 ? channels[0].name : int(channels.length)+' 个 ChatGPT 渠道'),
        h('strong','需要重新授权 · 查看渠道')
      ]) : null
    ]),
    onClose:()=>{if(notice===toast) notice=undefined}
  })
  notice=toast
}
let version=0
async function load(){
  const id=++version
  try {
    const data=await api<Counts>('/attention')
    if(id===version){counts.value=data;failed.value=false;notify(data)}
  } catch {if(id===version)failed.value=true}
}
watch([reload,attentionRefresh],load,{immediate:true})
const tick=()=>{if(document.visibilityState==='visible') void load()}
const timer=window.setInterval(tick,60000)
document.addEventListener('visibilitychange',tick)
onBeforeUnmount(()=>{
  version++
  notice?.close()
  if(!session.value?.authenticated) tracker.clear()
  clearInterval(timer)
  document.removeEventListener('visibilitychange',tick)
})
const tasks=computed(()=>{
  const c=counts.value, ops=state.value
  const alarms:string[]=[]
  if(ops){
    if(ops.watchdog.state!=='running') alarms.push('守护进程')
    if(!['ok','running'].includes(ops.backup.status)) alarms.push('自动备份')
    if(ops.lan_configured && !ops.lan_enabled) alarms.push('局域网服务')
    if(usageCertificateWarning(ops)) alarms.push('授权与余量 HTTPS')
    if(ops.cert_expires && Date.parse(ops.cert_expires)-Date.now()<7*86400000) alarms.push('证书有效期')
  }
  return [
    {icon:ReceiptText,name:'费用待核对',description:'所有日期的异常费用',count:c?.pending || 0,href:'#logs?review=pending'},
    {icon:KeyRound,name:'密钥即将到期',description:'未来 7 天内到期的有效密钥',count:c?.expiring || 0,href:'#employees?status=expiring'},
    {icon:Coins,name:'员工额度预警',description:'任一周期已使用 80% 或以上',count:c?.warning || 0,href:'#traffic?status=warning'},
    {icon:ShieldCheck,name:'ChatGPT 需要重新授权',description:'授权缺失或已失效',count:c?.reauth || 0,href:reauthLink},
    {icon:Network,name:'渠道异常',description:'查看失败原因与重试时间',count:Object.keys(ops?.issues || {}).length,href:'#channels?status=incident'},
    {icon:ShieldAlert,name:'系统状态需检查',description:alarms.join('、'),count:alarms.length,href:'#settings'}
  ].filter(item=>item.count>0)
})
const total=computed(()=>tasks.value.reduce((sum,item)=>sum+item.count,alerts.value.length+failures.value.length+(quietWarning.value?.count ?? 0)))
const stale=computed(()=>failed.value || healthError.value)
function jump(href:string){
  notice?.close()
  open.value=false
  details.value=false
  if(location.hash===href) reload.value++
}
</script>

<template>
  <ElPopover v-model:visible="open" placement="bottom-end" trigger="click" :width="330" :show-arrow="false"
    :popper-style="{padding:'6px',borderRadius:'14px',maxWidth:'calc(100vw - 20px)'}" @show="load">
    <template #reference>
      <button class="icon-btn bell" :aria-label="'待办事项 '+(stale?'更新失败':total)" title="待办事项">
        <Bell/>
        <span v-if="stale || total" class="badge">{{stale?'!':total>99?'99+':total}}</span>
      </button>
    </template>
    <div class="heading"><strong>待办事项</strong><span>全局 · 每分钟更新</span></div>
    <div class="task-list">
      <div class="error-msg" v-if="stale">状态未能更新 <button class="link" @click="load();refresh()">重试</button></div>
      <a v-if="quietWarning" class="quiet" :class="{incident:quietWarning.urgent}" :href="quietWarning.href" @click="jump(quietWarning.href)">
        <span class="symbol"><Timer :size="17"/></span>
        <span class="text"><strong>{{quietWarning.name}}</strong><small>{{quietWarning.description}}</small></span>
        <ChevronRight :size="14"/>
      </a>
      <a v-for="f in failures" :key="f.channel_id" class="incident" :href="failureLogLink(f)" @click="jump(failureLogLink(f))">
        <span class="symbol"><Network :size="17"/></span>
        <span class="text">
          <strong>{{f.name || '渠道 #'+f.channel_id}}</strong>
          <small>近 15 分钟有 {{int(f.failures)}} 次 5xx<span v-if="f.timeouts">，含 {{int(f.timeouts)}} 次 504</span></small>
          <small>最近一次 {{when(f.last_failure_at)}}</small>
          <small class="link">查看相关日期的 5xx 日志</small>
        </span>
        <ChevronRight :size="14"/>
      </a>
      <button v-if="alerts.length" class="usage-task" @click="showAlerts">
        <span class="symbol"><TrendingUp :size="17"/></span>
        <span class="text"><strong>异常消耗</strong><small>近 24 小时内触发用量告警的员工</small></span>
        <b>{{int(alerts.length)}}</b><ChevronRight :size="14"/>
      </button>
      <a v-for="t in tasks" :key="t.href" :href="t.href" @click="jump(t.href)">
        <span class="symbol"><component :is="t.icon" :size="17"/></span>
        <span class="text"><strong>{{t.name}}</strong><small>{{t.description}}</small></span>
        <b>{{int(t.count)}}</b><ChevronRight :size="14"/>
      </a>
      <div v-if="!total && !stale" class="clear">
        <CheckCheck v-if="counts && state" :size="20"/>{{counts && state ? '暂无待办事项' : '正在检查…'}}
      </div>
    </div>
  </ElPopover>
  <ElDialog v-model="details" title="异常消耗" append-to-body destroy-on-close width="560px">
    <p class="explanation">显示近 24 小时每位员工最近一次告警，按上海时间统计 5 分钟内所有密钥的已结算用量。费用按模型单价计算，含超额未扣金额。</p>
    <div v-if="failed" class="error-msg">更新失败，当前为上次结果 <button class="link" @click="load">重试</button></div>
    <div class="usage-list">
      <article v-for="a in alerts" :key="a.id">
        <div class="identity">
          <strong>{{a.employee}}</strong>
          <a class="link" :href="usageLogLink(a)" @click="jump(usageLogLink(a))">查看调用日志<ChevronRight/></a>
        </div>
        <small>首次触发 {{when(a.detected_at)}}</small>
        <small>最近统计时段 {{when(a.window_start)}} 至 {{when(a.window_end)}}</small>
        <div class="metrics">
          <div :class="{exceeded:a.token_limit>0 && a.tokens>=a.token_limit}">
            <small>输入与输出 Token</small>
            <strong>{{int(a.tokens)}}</strong>
            <small>{{a.token_limit ? '阈值 '+int(a.token_limit) : '未设阈值'}}</small>
          </div>
          <div :class="{exceeded:a.cost_limit>0 && a.priced_cost>=a.cost_limit}">
            <small>按单价计算的费用</small>
            <strong>{{usd(a.priced_cost)}}</strong>
            <small>{{a.cost_limit ? '阈值 '+usd(a.cost_limit) : '未设阈值'}}</small>
          </div>
        </div>
      </article>
      <div v-if="!alerts.length && !failed" class="clear">近 24 小时暂无异常消耗</div>
    </div>
  </ElDialog>
</template>
<style scoped>
.bell{position:relative;margin-inline:4px}
.badge{position:absolute;right:-6px;top:-4px;font-size:10px;font-weight:600;line-height:15px;min-width:19px;padding:0 4px;border-radius:14px;background:#c24236;border:2px solid white;color:white}
.heading,.clear,.error-msg,.task-list a,.symbol,.usage-task,.identity{display:flex;align-items:center}
.heading{justify-content:space-between;color:var(--ink);font-size:15px;padding:12px 12px 14px}
.heading span,.task-list a,.usage-task{color:var(--muted);font-size:12px}
.task-list{max-height:60dvh;overflow:auto}
.task-list a,.usage-task{gap:9px;padding:12px;border-radius:10px}
.task-list a:hover,.usage-task:hover{background:#f4f8f8}
.text{flex:1;min-width:0}
.incident .symbol{background:#ffeded;color:var(--red)}
.incident .text{overflow-wrap:anywhere}
.incident small{display:block;margin-top:3px}
.text strong,b{color:var(--ink);font-size:14px}
.symbol{width:34px;height:34px;border-radius:10px;background:#eaf6f2;color:var(--primary);justify-content:center}
.clear,.error-msg{justify-content:center;gap:8px;color:var(--primary);padding:24px 8px}
.error-msg{color:var(--red);padding:8px}
.usage-task{width:100%;text-align:left}
.usage-task .symbol,.quiet:not(.incident) .symbol{color:#9b5309;background:#fff1db}
.explanation{font-size:13px}
.usage-list{max-height:56dvh;overflow:auto;margin-top:12px}
article{border-top:1px solid var(--border);padding:14px 0}
.identity{justify-content:space-between;gap:8px;flex-wrap:wrap;overflow-wrap:anywhere;color:var(--ink)}
.metrics{display:grid;grid-template-columns:repeat(auto-fit,minmax(160px,1fr));gap:8px;margin-top:10px}
.metrics>div{background:#f5f7f9;padding:10px 12px;border-radius:9px;overflow-wrap:anywhere}
.metrics small:first-child{margin:0 0 3px}
.metrics strong{font-variant-numeric:tabular-nums;font-size:16px}
.metrics .exceeded{background:#fff7e6;color:#905516}
.metrics .exceeded small{color:inherit}
</style>
<style>
.yw-attention-toast.el-notification{max-width:calc(100vw - 32px)}
.yw-attention-toast .el-notification__group{flex:1;min-width:0}
.yw-attention-toast :is(button,a){display:block;width:100%;padding:5px 0;text-align:left}
.yw-attention-toast span{display:block;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.yw-attention-toast strong{color:var(--primary);font-size:13px}
.yw-attention-toast :is(button,a):hover strong{text-decoration:underline}
</style>
