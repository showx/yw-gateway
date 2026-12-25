<script setup lang="ts">
import { computed } from 'vue'
import { ArrowUpRight, ChevronRight } from 'lucide-vue-next'
import { int, usd, type Dashboard, type ReportFiltersValue } from './api'
import { logLink, percent } from './analytics'
const props=defineProps<{data:Dashboard;active:ReportFiltersValue}>()
const s=computed(()=>props.data.summary)
const labels:Record<number,string>={
  0:'处理中',200:'成功',201:'已创建',204:'无内容',400:'请求错误',401:'认证失败',403:'拒绝访问',404:'未找到',
  408:'请求超时',413:'请求过大',429:'限流或额度不足',499:'请求中断',500:'内部错误',502:'网关错误',503:'服务不可用',504:'网关超时'
}
const statuses=computed(()=>props.data.quality.statuses.map(({status,requests})=>{
  const success=status>=200 && status<300
  return {
    status,requests,share:100*requests/s.value.requests,
    name:labels[status] ?? (success?'成功':'失败'),
    color:success ? '#19a28b' : !status ? '#90a1ae' : status===429 ? '#edaa40' : status>=500 ? '#e26b58' : '#8772ce',
    link:logLink(props.active,status ? {code:String(status)} : {status:'pending'})
  }
}))
</script>
<template>
  <section class="panel statuses">
    <header>
      <h2>请求状态</h2>
      <a v-if="s.failed" class="link danger" :href="logLink(active,{status:'error'})">失败 {{int(s.failed)}} 次<ArrowUpRight/></a>
      <small v-else-if="s.requests && !data.quality.incomplete">无失败请求</small>
    </header>
    <div class="distribution" aria-hidden="true">
      <i v-for="r in statuses" :key="r.status" :style="{background:r.color,flex:r.requests}"/>
    </div>
    <div class="quick" v-if="s.server_error || s.pending || data.quality.incomplete">
      <a v-if="data.quality.incomplete" :href="logLink(active,{status:'incomplete'})">2xx 回复未完成 {{int(data.quality.incomplete)}} 次</a>
      <a v-if="s.server_error" :href="logLink(active,{status:'server_error'})">5xx 服务错误 {{int(s.server_error)}}</a>
      <a v-if="s.pending" :href="logLink(active,{status:'pending'})">处理中 {{int(s.pending)}}</a>
    </div>
    <div class="list">
      <a v-for="r in statuses" :href="r.link" :key="r.status">
        <i :style="{background:r.color}"/>
        <span>{{r.status || ''}} {{r.name}}</span>
        <b>{{int(r.requests)}}</b>
        <span class="share">{{percent(r.share)}}</span>
      </a>
      <p v-if="!statuses.length">暂无调用记录</p>
    </div>
    <footer>
      <a :href="s.estimated?logLink(active,{estimated:'true'}):undefined">
        计量不全或历史估算<b>{{int(s.estimated)}} 笔</b><ChevronRight/>
      </a>
      <a :href="s.review?logLink(active,{review:active.review||'all'}):undefined">
        {{active.review==='done'?'已核对费用':active.review==='pending'?'待核对费用':'费用核对记录'}}<b>{{int(s.review)}} 笔</b><ChevronRight/>
      </a>
      <small v-if="s.estimated_cost">结算金额含历史估算 {{usd(s.estimated_cost)}}。</small>
      <small v-if="s.held_cost">预留 {{usd(s.held_cost)}}，未计入结算。</small>
      <small v-if="!s.unreviewed && s.overage_cost">超额未扣 {{usd(s.overage_cost)}}，未计入结算。</small>
    </footer>
  </section>
</template>
<style scoped>
.statuses{padding:18px 22px 12px;display:flex;flex-direction:column;font-variant-numeric:tabular-nums}
header,.distribution,.statuses a{display:flex;align-items:center;gap:8px}
header{justify-content:space-between;min-height:30px}
.distribution{height:10px;margin:14px 0 11px;gap:0;border-radius:4px;overflow:hidden;background:#eff3f5}
.distribution i{height:100%}
.quick{display:flex;gap:14px;font-size:12px;color:var(--muted);margin-bottom:6px;flex-wrap:wrap}
.quick a:hover{color:var(--primary);text-decoration:underline}
.list{flex:1;overflow:auto;max-height:162px;scrollbar-width:thin}
.list a,footer a,.list p{font-size:13px;color:var(--soft);min-height:32px}
.list i{width:9px;height:9px;border-radius:3px;flex:none}
.list b,footer b{margin-left:auto;color:var(--ink);text-align:right;overflow-wrap:anywhere}
.list a:hover,.list a:hover b,footer a[href]:hover{color:var(--primary)}
.list p{text-align:center;margin-top:24px;color:var(--muted)}
.share{color:var(--muted);width:53px;text-align:right;font-size:12px}
footer{margin-top:10px;border-top:1px solid var(--border);padding-top:6px}
footer a{font-size:12px}
footer a:not([href]),footer a:not([href]) b{color:var(--muted)}
footer svg{width:14px;height:14px}
footer a:not([href]) svg{visibility:hidden}
@media(max-width:600px){.statuses{padding:16px}}
</style>
