<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { Activity, LoaderCircle, RadioTower } from 'lucide-vue-next'
import { api, reload, when } from './api'
import { connectionDetails, routes, sampleResult, type NetworkSample } from './requestTiming'
import { measuredSeconds } from './duration'

interface NetworkStatus { samples:NetworkSample[]; running:boolean; cooldown_ms:number }
const history = ref<NetworkSample[]>([])
const running = ref(false)
const loading = ref(false)
const failed = ref(false)
const cooldown = ref(0)
const selectedAt = ref<string>()
const selected = computed(() => history.value.find(s => s.at === selectedAt.value) ?? history.value.at(-1))
const latest = computed(() => selected.value === history.value.at(-1))
const failures = computed(() => history.value.filter(s => s.status === 'failed' || s.status === 'timeout').length)
const skipped = computed(() => history.value.filter(s => s.status === 'unsupported').length)
const scale = computed(() => Math.max(1, ...history.value.map(s => s.total_ms)))
const bars = ref<HTMLElement>()
const controller = new AbortController()
let timer:number
let countdown:number

function cool(msLeft:number) {
  clearInterval(countdown)
  const until = Date.now() + msLeft
  cooldown.value = Math.ceil(msLeft/1000)
  if (msLeft > 0) countdown = window.setInterval(() => {
    cooldown.value = Math.max(0, Math.ceil((until-Date.now())/1000))
    if (!cooldown.value) clearInterval(countdown)
  }, 1000)
}

async function load(probe=false) {
  clearTimeout(timer)
  if (document.hidden || loading.value) return
  loading.value = true
  if (probe) {
    selectedAt.value = undefined
    running.value = true
  }
  try {
    const data = await api<NetworkStatus>(probe?'/network/probe':'/network', probe?'POST':'GET', undefined, controller.signal)
    history.value = (data.samples ?? []).slice().reverse()
    running.value = data.running
    failed.value = false
    cool(data.cooldown_ms)
  } catch {
    running.value = false
    failed.value = true
  } finally {
    loading.value = false
    if (!document.hidden && !controller.signal.aborted) {
      timer = window.setTimeout(() => load(), running.value ? 1000 : 30000)
    }
  }
}
const refresh = () => void load()
watch(reload,refresh,{immediate:true})
document.addEventListener('visibilitychange',refresh)
onBeforeUnmount(() => {
  controller.abort()
  clearTimeout(timer)
  clearInterval(countdown)
  document.removeEventListener('visibilitychange',refresh)
})

function focusSample(event:KeyboardEvent,index:number) {
  const target = ({ArrowLeft:index-1, ArrowRight:index+1, Home:0, End:history.value.length-1} as Record<string,number>)[event.key]
  if (target == null) return
  event.preventDefault()
  bars.value?.querySelectorAll('button')[target]?.focus()
}
function selectSample(sample:NetworkSample) {
  selectedAt.value = sample === history.value.at(-1) ? undefined : sample.at
}
</script>

<template>
  <section class="panel network" aria-label="ChatGPT 网络监测">
    <header>
      <h2 class="inline"><Activity :size="18"/>ChatGPT 网络监测</h2>
      <small>沿用 Codex 代理设置，仅与 chatgpt.com 建立连接，不调用模型。使用 ChatGPT 渠道时每分钟最多自动检测一次。</small>
      <button v-if="failed" class="btn small" :disabled="loading" @click="refresh">重新读取</button>
      <button v-else class="btn small" :disabled="loading || running || cooldown>0" @click="load(true)">
        <LoaderCircle v-if="running" class="spin"/><RadioTower v-else/>
        {{running?'检测中…':cooldown?cooldown+' 秒后可检测':'立即检测'}}
      </button>
    </header>
    <p v-if="failed" class="danger" role="status">检测记录读取失败，请重试。</p>
    <div v-else-if="selected" class="samples">
      <div aria-live="polite">
        <div class="readout">
          <strong :class="{danger:selected.status!=='ok'}">{{sampleResult(selected)}}</strong>
          <span v-if="selected.status==='timeout'||selected.status==='failed'">已用 {{measuredSeconds(selected.total_ms)}}</span>
          <span>{{routes[selected.route]}}</span>
          <span>{{latest?'最近一次':'选中记录'}} · {{when(selected.at)}}</span>
          <button v-if="!latest" class="link" @click="selectedAt=undefined">返回最新</button>
        </div>
        <small v-if="connectionDetails(selected)">{{connectionDetails(selected)}}</small>
      </div>
      <div>
        <div class="bars" ref="bars" role="group" aria-label="连接耗时，按左右键切换检测记录">
          <button v-for="(sample,index) in history" :key="sample.at"
            :aria-label="when(sample.at)+'，'+routes[sample.route]+'，'+sampleResult(sample)"
            :title="when(sample.at)+' · '+sampleResult(sample)" :aria-pressed="sample===selected"
            :tabindex="sample===selected?0:-1" :class="sample.status"
            @click="selectSample(sample)" @focus="selectSample(sample)" @keydown="focusSample($event,index)">
            <i :style="{height:Math.max(sample.status==='ok'?9:18,sample.total_ms/scale*100)+'%'}"/>
          </button>
        </div>
        <small>最近 {{history.length}} 次 · 左早右晚 · <span :class="{danger:failures}">{{failures}} 次未连通</span><template v-if="skipped"> · 跳过 {{skipped}} 次</template></small>
      </div>
    </div>
    <p v-else role="status">{{running?'正在检测连接…':loading?'正在读取网络记录…':'暂无记录，可立即检测。'}}</p>
  </section>
</template>

<style scoped>
.network{padding:16px 21px;container-type:inline-size;font-variant-numeric:tabular-nums}
header,.readout,.bars{display:flex;align-items:center}
header{gap:16px}
h2{flex:none}
h2 svg,strong:not(.danger){color:var(--primary)}
header small{margin:0}
header button{margin-left:auto}
.samples{display:grid;grid-template-columns:1fr minmax(0,42%);gap:16px;align-items:center;margin-top:12px}
.readout{flex-wrap:wrap;gap:4px 11px;font-size:12px;color:var(--soft)}
strong{font-size:20px}
.link{min-height:24px}
p{font-size:13px;margin-top:8px}
.bars{height:34px;align-items:stretch;justify-content:flex-end;gap:1px;border-bottom:1px solid var(--border)}
.bars button{flex:1;max-width:22px;display:flex;align-items:flex-end;border-radius:3px 3px 0 0}
.bars i{width:100%;border-radius:3px 3px 0 0;background:#75c3b0}
.bars button:hover,.bars button[aria-pressed=true]{background:#edf5f4}
.bars button[aria-pressed=true] i{background:var(--primary)}
.bars button.failed i,.bars button.timeout i{background:var(--red)}
.bars button.unsupported i{background:var(--muted)}
.bars+small{text-align:right}
@container(max-width:770px) {
  header{flex-wrap:wrap;gap:6px}
  header small{order:1;width:100%}
  .samples{grid-template-columns:1fr;gap:9px}
  .bars{height:29px}
}
@container(max-width:310px) {
  h2{font-size:15px}
  header .btn{padding-inline:7px}
  header .btn svg{display:none}
}
</style>
