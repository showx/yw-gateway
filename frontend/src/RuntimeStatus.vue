<script setup lang="ts">
import {computed} from 'vue'
import {Activity, DatabaseBackup, Network, ShieldCheck, TriangleAlert} from 'lucide-vue-next'
import {when} from './api'
import {useOperations} from './useOperations'
import {usageCertificateWarning} from './browserTrust'
defineProps<{compact?:boolean}>()
const {state,failed}=useOperations()
const running=computed(()=>state.value?.watchdog.state==='running')
const issues=computed(()=>Object.keys(state.value?.issues || {}).length)
const backupLabels={ok:'已备份',error:'备份异常',stale:'检查超时',running:'备份中',unknown:'暂无记录'}
const messages=computed(()=>{
  const result:string[]=[]
  const s=state.value
  if(failed.value)return ['状态读取失败，请刷新重试']
  if(!s)return result
  if(!running.value)result.push('自动恢复未运行或心跳超时')
  if(s.lan_configured && !s.lan_enabled)result.push('局域网接口未启动')
  const usageWarning=usageCertificateWarning(s)
  if(usageWarning)result.push(usageWarning)
  if(s.cert_expires && Date.parse(s.cert_expires)-Date.now()<7*86400000)result.push('局域网证书即将到期或已过期')
  if(!['ok','running'].includes(s.backup.status))result.push('自动备份'+backupLabels[s.backup.status])
  return result
})
</script>
<template>
  <div class="notice alerts" v-if="compact && (messages.length || issues)" role="status">
    <TriangleAlert :size="17"/>
    <a v-if="messages.length" href="#settings">{{messages.join(' · ')}} →</a>
    <a v-if="issues" href="#channels">{{issues}} 个渠道近期出现故障，查看恢复状态 →</a>
  </div>
  <section v-else-if="!compact" class="panel pad runtime">
    <header><h2>运行保障</h2><small>页面可见时每 30 秒检查一次</small></header>
    <p v-if="messages.length" class="notice" role="alert">{{messages.join(' · ')}}</p>
    <div class="services" v-if="state && !failed">
      <div>
        <span><ShieldCheck/>异常退出恢复</span>
        <strong>{{running?'守护中':'未确认运行'}}</strong>
        <small>本轮尝试重启 {{state.watchdog.restart_count}} 次</small>
        <small>心跳 {{when(state.watchdog.heartbeat_at)}}</small>
      </div>
      <div>
        <span><DatabaseBackup/>每日 SQL 备份</span>
        <strong>{{backupLabels[state.backup.status]}}</strong>
        <small>最近成功 {{when(state.backup.last_success)}}</small>
        <small>保留 14 天 · 不含密钥文件和授权目录</small>
      </div>
      <div>
        <span><Network/>局域网接口</span>
        <strong>{{!state.lan_configured?'未配置':!state.lan_enabled?'未启动':state.lan_http_compat?'HTTPS + HTTP':state.lan_tls?'HTTPS':'HTTP'}}</strong>
        <template v-if="state.lan_enabled && state.lan_http_compat">
          <small class="compat">聊天可长期任选两种协议。HTTP 会明文传输密钥和聊天内容。</small>
          <small v-if="state.lan_http_last_seen">本次启动后最近一次 HTTP API 请求 · {{when(state.lan_http_last_seen)}}</small>
          <small v-else-if="state.lan_http_last_seen===null">本次启动后尚无 HTTP API 请求</small>
        </template>
        <small v-if="state.cert_expires">证书截至 {{when(state.cert_expires)}}</small>
        <small v-else-if="state.lan_configured && !state.lan_enabled">请检查局域网地址和证书配置</small>
        <small v-else>{{state.lan_enabled?'仅限可信局域网':'仅本机可用'}}</small>
        <small v-if="state.usage_cert">授权与余量 HTTPS 证书截至 {{when(state.usage_cert.expires)}}</small>
      </div>
      <a href="#channels">
        <span><Activity/>API Key 渠道</span>
        <strong>{{issues ? issues+' 个近期异常':'暂无故障记录'}}</strong>
        <small>按实际请求判断 · 查看渠道 →</small>
      </a>
    </div>
    <p v-else-if="!failed">正在读取状态…</p>
    <p v-if="state && !running" class="hint">请在项目目录运行 gateway.cmd start 重新启用自动恢复和备份。</p>
    <p v-if="state?.backup.status==='error'" class="hint">请检查数据库、磁盘空间和备份目录权限。守护程序每 15 分钟重试一次。</p>
  </section>
</template>
<style scoped>
.alerts,header,.services span{display:flex;gap:8px;align-items:center;flex-wrap:wrap}
.alerts{gap:12px}.alerts a:hover{text-decoration:underline}
.runtime{margin-bottom:20px;container-type:inline-size}
header{justify-content:space-between}
.notice{margin-top:12px}
.services{display:grid;grid-template-columns:repeat(4,1fr);gap:16px;margin-top:20px}
.services span{font-size:13px;color:var(--soft)}
.services span svg{width:16px;height:16px;color:var(--primary)}
.services strong{display:block;font-size:18px;margin:7px 0}
.services small{display:block;line-height:1.7}
.services .compat{color:#91600f}
.services a:hover strong{color:var(--primary)}
@container(max-width:920px){.services{grid-template-columns:1fr 1fr}}
@container(max-width:470px){.services{grid-template-columns:1fr}}
</style>
