<script setup lang="ts">
import {computed,onBeforeUnmount,ref,watch} from 'vue'
import {ElPopover} from 'element-plus'
import {Bell,CheckCheck,ChevronRight,Coins,KeyRound,Network,ReceiptText,ShieldAlert,ShieldCheck} from 'lucide-vue-next'
import {api,attentionRefresh,int,reload} from './api'
import {useOperations} from './useOperations'

type Counts={reauth:number;pending:number;expiring:number;warning:number}
const counts=ref<Counts>()
const open=ref(false)
const failed=ref(false)
const {state,failed:healthError,refresh}=useOperations()
let version=0
async function load(){
  const id=++version
  try {
    const data=await api<Counts>('/attention')
    if(id===version){counts.value=data;failed.value=false}
  } catch {if(id===version)failed.value=true}
}
watch([reload,attentionRefresh],load,{immediate:true})
const tick=()=>{if(document.visibilityState==='visible') void load()}
const timer=window.setInterval(tick,60000)
document.addEventListener('visibilitychange',tick)
onBeforeUnmount(()=>{
  version++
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
    if(ops.cert_expires && Date.parse(ops.cert_expires)-Date.now()<7*86400000) alarms.push('证书有效期')
  }
  return [
    {icon:ReceiptText,name:'费用待核对',description:'所有日期的异常费用',count:c?.pending || 0,href:'#logs?review=pending'},
    {icon:KeyRound,name:'密钥即将到期',description:'未来 7 天内到期的有效密钥',count:c?.expiring || 0,href:'#employees?status=expiring'},
    {icon:Coins,name:'员工额度预警',description:'任一周期已使用 80% 或以上',count:c?.warning || 0,href:'#employees?status=warning'},
    {icon:ShieldCheck,name:'ChatGPT 需要重新授权',description:'缺少授权或上次查询确认已退出',count:c?.reauth || 0,href:'#channels?status=reauth'},
    {icon:Network,name:'渠道异常',description:'查看失败原因与重试时间',count:Object.keys(ops?.issues || {}).length,href:'#channels?status=incident'},
    {icon:ShieldAlert,name:'系统状态需检查',description:alarms.join('、'),count:alarms.length,href:'#settings'}
  ].filter(item=>item.count>0)
})
const total=computed(()=>tasks.value.reduce((sum,item)=>sum+item.count,0))
const stale=computed(()=>failed.value || healthError.value)
function jump(href:string){
  open.value=false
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
</template>
<style scoped>
.bell{position:relative;margin-inline:4px}
.badge{position:absolute;right:-6px;top:-4px;font-size:10px;font-weight:600;line-height:15px;min-width:19px;padding:0 4px;border-radius:14px;background:#c24236;border:2px solid white;color:white}
.heading,.clear,.error-msg,.task-list a,.symbol{display:flex;align-items:center}
.heading{justify-content:space-between;color:var(--ink);font-size:15px;padding:12px 12px 14px}
.heading span,.task-list a{color:var(--muted);font-size:12px}
.task-list{max-height:60dvh;overflow:auto}
.task-list a{gap:9px;padding:12px;border-radius:10px}
.task-list a:hover{background:#f4f8f8}
.text{flex:1;min-width:0}
.text strong,b{color:var(--ink);font-size:14px}
.symbol{width:34px;height:34px;border-radius:10px;background:#eaf6f2;color:var(--primary);justify-content:center}
.clear,.error-msg{justify-content:center;gap:8px;color:var(--primary);padding:24px 8px}
.error-msg{color:var(--red);padding:8px}
</style>
