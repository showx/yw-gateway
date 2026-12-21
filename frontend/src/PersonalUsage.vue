<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { ArrowRight, CircleAlert, Info, KeyRound, LogOut, RefreshCw, ShieldCheck } from 'lucide-vue-next'
import { int, occupancy, periodNames, pricingNotes, readPersonalUsage, tightest, timestamp, usd, type PersonalReport } from './personalUsage'

const httpLAN = location.protocol==='http:' && !['localhost','127.0.0.1','[::1]'].includes(location.hostname)
const input = ref<HTMLInputElement>()
const report = ref<PersonalReport>()
const pending = ref(false)
const error = ref('')
// Keep the refresh credential outside reactive state, URLs and browser storage.
let key = ''
let active:AbortController|undefined

function clear() {
  key = ''
  if (input.value) input.value.value = ''
  active?.abort()
  active = undefined
  pending.value = false
  report.value = undefined
  error.value = ''
}
function restore(event:PageTransitionEvent) { if (event.persisted) clear() }
onMounted(()=>{
  window.addEventListener('pagehide',clear)
  window.addEventListener('pageshow',restore)
})
onBeforeUnmount(()=>{
  clear()
  window.removeEventListener('pagehide',clear)
  window.removeEventListener('pageshow',restore)
})
async function query() {
  if (pending.value) return
  if (input.value) {
    key = input.value.value.trim()
    input.value.value = ''
  }
  if (!/^[!-~]+$/.test(key)) {
    clear()
    error.value = '请粘贴完整的员工密钥。'
    return
  }
  error.value = ''
  const request = new AbortController()
  active = request
  pending.value = true
  const timer = window.setTimeout(()=>request.abort(),20000)
  try {
    const result = await readPersonalUsage(key,request.signal)
    if (active===request) report.value = result
  } catch (e) {
    if (active!==request) return
    const reason = request.signal.aborted ? '查询超时，请稍后重试。' : (e as Error).message
    clear()
    error.value = reason
  } finally {
    clearTimeout(timer)
    if (active===request) {
      active = undefined
      pending.value = false
    }
  }
}

const month = computed(()=>report.value?.periods.find(p=>p.period==='month'))
const binding = computed(()=>tightest(report.value?.periods ?? []))
const current = computed(()=>binding.value[0]?.remaining ?? null)
const boundNames = computed(()=>binding.value.map(p=>periodNames[p.period]).join('、'))
const rows = computed(()=>report.value?.periods.map(p=>({p,bar:occupancy(p)})))
</script>

<template>
  <div v-if="!report || !month" class="entry">
    <form class="panel stack lookup" @submit.prevent="query" autocomplete="off">
      <div class="brand"><img :src="'/usage/mark.svg'" alt=""/>YW Gateway</div>
      <div>
        <h1>个人余量查询</h1>
        <p>输入任一把有效的员工密钥，查看你名下所有密钥合计的用量和剩余额度。</p>
      </div>
      <div v-if="httpLAN" class="notice line" role="alert">
        <CircleAlert/>当前连接使用 HTTP，密钥会以明文传输。请优先使用管理员提供的 HTTPS 地址。
      </div>
      <label class="field">
        <span>员工密钥</span>
        <div class="with-icon"><KeyRound/>
          <input ref="input" type="password" required :disabled="pending" autocomplete="off" autocapitalize="none"
            spellcheck="false" placeholder="粘贴员工 Key"/>
        </div>
      </label>
      <p v-if="error" class="danger" role="alert">{{error}}</p>
      <button class="btn primary" :disabled="pending">
        {{pending?'正在查询…':'查询余量'}}<RefreshCw v-if="pending" class="spin"/><ArrowRight v-else/>
      </button>
      <button v-if="pending" type="button" class="link" @click="clear">取消并清空</button>
      <small class="line"><ShieldCheck/>密钥仅用于本页查询和刷新。退出或离开页面时清除。</small>
      <a v-if="!httpLAN" class="link" href="/authorize/" rel="noreferrer">员工自助授权 ChatGPT <ArrowRight/></a>
      <small v-else>需要绑定 ChatGPT 账号时，请向管理员索取 HTTPS 自助授权链接。</small>
    </form>
  </div>
  <div v-else>
    <header>
      <div class="bar">
        <div class="brand"><img :src="'/usage/mark.svg'" alt=""/>YW Gateway</div>
        <button class="btn small" :disabled="pending" @click="query"><RefreshCw :class="{spin:pending}"/>刷新</button>
        <button class="link" @click="clear"><LogOut/>退出并清空</button>
      </div>
    </header>
    <main class="stack" :aria-busy="pending">
      <div class="page-head">
        <div><h1>我的余量</h1><p>本人所有密钥合并统计 · 美元（USD）· 上海时间</p></div>
        <small aria-live="polite">{{pending?'正在刷新…':'更新于 '+timestamp(report.as_of)}}</small>
      </div>
      <section class="panel summary" aria-label="剩余额度">
        <div class="month">
          <h2>本月剩余</h2>
          <strong :class="{danger:month.remaining===0}">{{usd(month.remaining)}}</strong>
          <p>已结算 {{usd(month.spent)}} · 预留 {{usd(month.held)}}</p>
        </div>
        <div class="effective">
          <h2>当前可用</h2>
          <strong :class="current===0?'danger':'green'">{{usd(current)}}</strong>
          <p v-if="current===null">各周期均未设置美元额度上限。</p>
          <p v-else-if="current===0" class="danger">{{boundNames}}额度已用尽，含处理中请求的预留。</p>
          <p v-else>{{boundNames}}额度剩余最少，当前可用金额以此为限。</p>
        </div>
      </section>
      <div v-if="pricingNotes[report.pricing]" class="notice line"><Info/>{{pricingNotes[report.pricing]}}</div>
      <section class="panel">
        <div class="section-head">
          <h2>各周期用量</h2>
          <div class="legend"><i/>已结算<i class="held"/>预留</div>
        </div>
        <div class="table-wrap">
          <table>
            <thead><tr>
              <th>周期 / 重置时间</th><th>额度占用</th><th>剩余 / 上限</th><th>请求数</th><th>输入 / 输出 Token</th>
            </tr></thead>
            <tbody>
              <tr v-for="{p,bar} in rows" :key="p.period">
                <td class="period">
                  <strong>{{periodNames[p.period]}}</strong>
                  <small>{{p.reset_at?timestamp(p.reset_at).slice(0,16)+' 重置':'不重置'}}</small>
                </td>
                <td class="usage">
                  <div v-if="bar" class="progress">
                    <div class="meter" role="progressbar" :aria-label="periodNames[p.period]+'额度占用'"
                      :aria-valuenow="bar.used" aria-valuemin="0" aria-valuemax="100">
                      <span :style="{width:bar.paid+'%'}"/><span class="held" :style="{width:bar.held+'%'}"/>
                    </div>
                    <b :class="{danger:p.remaining===0}">{{bar.percent}}</b>
                  </div>
                  <small>已结算 {{usd(p.spent)}} · 预留 {{usd(p.held)}}</small>
                </td>
                <td class="remaining">
                  <strong :class="{danger:p.remaining===0}">{{usd(p.remaining)}}</strong>
                  <small v-if="p.limit!==null">上限 {{usd(p.limit)}}</small>
                </td>
                <td class="calls" data-label="请求数">{{int(p.requests)}}</td>
                <td class="tokens" data-label="输入 / 输出 Token">{{int(p.input_tokens)}} / {{int(p.output_tokens)}}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>
      <p class="hint line"><Info/>剩余额度已扣除处理中请求的预留，完成后按实际费用结算。这里显示网关内的个人额度，上游账号的余量另行计算。</p>
    </main>
  </div>
</template>

<style scoped>
.entry{display:grid;place-items:center;min-height:100dvh;padding:28px 16px;background:radial-gradient(ellipse at top,#dcf1eb,transparent 70%)}
.lookup{width:min(436px,100%);padding:clamp(24px,5vw,38px);box-shadow:0 16px 45px #102c3410;gap:20px}
.lookup .brand{margin-bottom:8px}
.lookup input,.lookup .primary{height:44px}
.lookup p,.summary p{font-size:13px}
.line{display:flex;align-items:flex-start;gap:8px}
.line svg{width:16px;height:16px;margin-top:2px}
header{background:#fff;border-bottom:1px solid var(--border)}
main,.bar{max-width:1180px;margin:auto}
.bar{display:flex;align-items:center;gap:18px;padding:15px 34px}
.bar .brand{margin-right:auto}
.bar .link{color:var(--soft)}
main{font-variant-numeric:tabular-nums}
.page-head{margin-bottom:3px;flex-wrap:wrap}
.summary{display:grid;grid-template-columns:1fr 1fr}
.summary>div{padding:24px 28px;overflow-wrap:anywhere}
.month{background:linear-gradient(110deg,#e7f6f1,#f3faf8);border-right:1px solid var(--border)}
.summary h2{font-size:15px;color:var(--soft)}
.summary strong{display:block;font-size:clamp(28px,3vw,40px);letter-spacing:-.8px;margin:8px 0}
.effective strong{font-size:clamp(24px,2.8vw,34px)}
.green{color:var(--primary)}
.section-head,.legend,.progress{display:flex;align-items:center;gap:8px}
.section-head{justify-content:space-between;padding:19px 23px}
.legend{font-size:12px;color:var(--muted)}
.legend i{display:inline-block;width:9px;height:9px;border-radius:2px;background:var(--primary)}
.legend i+i{margin-left:8px}
.legend .held,.meter .held{background:#e5a83a}
.meter{flex:1;height:7px;display:flex}
.progress b{font-size:12px;font-weight:500;min-width:32px;text-align:right}
.usage{width:30%;min-width:180px;white-space:normal;overflow-wrap:anywhere}
.remaining strong.danger,.summary strong.danger{color:var(--red)}
.hint{margin-top:0}
@media(max-width:950px){
  table,tbody{display:block}
  thead{position:absolute;width:1px;height:1px;clip-path:inset(50%);overflow:hidden}
  tr{display:grid;grid-template-columns:minmax(0,1fr) minmax(0,1.65fr);align-items:start;gap:14px;padding:18px 22px;border-top:1px solid var(--border)}
  tbody tr td,tbody tr td:first-child,tbody tr td:last-child{padding:0;border:0;white-space:normal;overflow-wrap:anywhere}
  .remaining{grid-area:1/2;text-align:right}
  .remaining strong:before{content:'剩余 ';font-size:12px;color:var(--muted);font-weight:400}
  .usage{grid-column:1/-1;width:auto;min-width:0}
  td[data-label]:before{content:attr(data-label);display:block;margin-bottom:4px;font-size:12px;color:var(--muted)}
  .tokens{text-align:right}
}
@media(max-width:680px){
  .bar{gap:12px;padding:12px 14px}
  .brand{font-size:16px;gap:6px}
  .brand img{width:28px;height:28px}
  .page-head{gap:4px}
  .summary{grid-template-columns:1fr}
  .summary>div{padding:18px}
  .month{border:0;border-bottom:1px solid var(--border)}
  .effective{display:flex;align-items:center;flex-wrap:wrap;gap:6px 12px}
  .effective strong{font-size:20px;margin:0}
  .effective p{flex-basis:100%}
  .section-head,tr{padding:16px}
}
@media(max-width:390px){
  .bar .link svg,.bar .brand img{display:none}
  .bar .btn{padding:0 8px}
}
</style>
