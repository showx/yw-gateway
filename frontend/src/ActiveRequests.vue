<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { Activity, ChevronDown, Copy } from 'lucide-vue-next'
import { api, copy, int, reload, when } from './api'
import { duration, phaseLabel, progressThresholds, requestActivity, timeoutLabel, type ActiveSnapshot } from './activeRequests'

const limit = 4
const snapshot = ref<ActiveSnapshot>()
const updated = ref('')
const failed = ref(false)
const expanded = ref(false)
const activity = computed(() => requestActivity(snapshot.value))
const shown = computed(() => expanded.value ? activity.value.rows : activity.value.rows.slice(0, limit))
let timer:number | undefined
let current:AbortController | undefined
function stop() {
  window.clearTimeout(timer)
  current?.abort()
  current = undefined
}
async function load() {
  if (document.hidden) return stop()
  if (current) return
  window.clearTimeout(timer)
  const controller = new AbortController()
  current = controller
  try {
    const result = await api<ActiveSnapshot>('/active-requests','GET',undefined,controller.signal,'inline')
    if (current !== controller) return
    if (!result || !Array.isArray(result.requests)) throw new Error()
    snapshot.value = result
    if (result.requests.length <= limit) expanded.value = false
    failed.value = false
    updated.value = when(new Date().toISOString()).slice(-8)
  } catch {
    if (current === controller) {
      snapshot.value = undefined
      failed.value = true
    }
  } finally {
    if (current === controller) {
      current = undefined
      timer = window.setTimeout(load,5000)
    }
  }
}
watch(reload,load,{immediate:true})
document.addEventListener('visibilitychange',load)
onBeforeUnmount(() => {
  stop()
  document.removeEventListener('visibilitychange',load)
})
</script>

<template>
  <section class="panel live" aria-labelledby="activity-title">
    <header>
      <h2 class="inline" id="activity-title"><Activity :size="17"/>全局活动请求</h2>
      <div v-if="failed" class="inline danger" role="status">
        暂时无法更新，正在重连<button type="button" class="link" @click="load">重新读取</button>
      </div>
      <span v-else-if="!snapshot">正在读取…</span>
      <span v-else-if="!activity.rows.length">暂无活动请求</span>
      <div v-else class="inline counts" role="status">
        <b>{{int(activity.rows.length)}} 条</b>
        <span v-if="activity.stalled" class="tag bad">告警 {{int(activity.stalled)}}</span>
        <span v-if="activity.slow" class="tag slow">预警 {{int(activity.slow)}}</span>
      </div>
      <span v-if="snapshot" class="stamp">不受下方筛选影响 · 每 5 秒更新 · {{updated}}</span>
    </header>
    <template v-if="snapshot && activity.rows.length">
      <div class="rows">
        <article v-for="r in shown" :key="r.request_id">
          <div class="identity">
            <strong>{{r.employee || '未记录员工'}}</strong> · {{r.model || '未记录模型'}}
            <div class="inline">
              <a :href="'#logs?request_id='+encodeURIComponent(r.request_id)" :title="'按请求 ID 查询日志 · '+r.request_id">{{r.request_id}}</a>
              <button class="icon-btn" :aria-label="'复制请求 ID '+r.request_id" @click="copy(r.request_id)"><Copy/></button>
            </div>
          </div>
          <div><small>最近进展</small>{{phaseLabel(r.phase)}}</div>
          <div><small>已用时间</small>{{duration(r.elapsed_ms)}}</div>
          <div><small>超时策略</small>{{timeoutLabel(r) || '未记录'}}</div>
          <div :class="r.warning">
            <small>连续无进展</small>
            <b>{{duration(r.quiet_ms)}}<template v-if="r.warning==='stalled'"> · 告警</template><template v-else-if="r.warning==='slow'"> · 预警</template></b>
          </div>
        </article>
      </div>
      <div class="notes">
        <p>{{progressThresholds(snapshot)}}。阶段仅反映网关最近观察到的事件。非流式请求可能没有中间事件，暂时无输出不能判定请求卡住。</p>
        <button v-if="activity.rows.length>limit" class="link" :aria-expanded="expanded" @click="expanded=!expanded">
          {{expanded?'收起':'展开全部 '+int(activity.rows.length)+' 条'}}<ChevronDown/>
        </button>
      </div>
    </template>
  </section>
</template>

<style scoped>
.live{container-type:inline-size;font-size:13px;color:var(--soft);font-variant-numeric:tabular-nums}
header,.notes{display:flex;align-items:center;flex-wrap:wrap;gap:8px 14px;padding:14px 20px}
h2{font-size:15px;color:var(--ink)}
h2 svg,.identity a{color:var(--primary)}
.counts{flex-wrap:wrap}
.stamp{margin-left:auto;color:var(--muted);font-size:12px}
.rows{max-height:50dvh;overflow-y:auto}
article{display:grid;grid-template-columns:minmax(175px,2fr) 1fr 1fr 1.3fr 1.2fr;gap:12px}
article,.notes{border-top:1px solid var(--border);padding:10px 20px}
article small{margin:0 0 3px}
.identity{min-width:0;overflow-wrap:anywhere;color:var(--ink)}
.identity .inline{margin-top:3px}
.identity a{overflow:hidden;text-overflow:ellipsis;white-space:nowrap;font:12px/1.5 Consolas,monospace}
.identity a:hover{text-decoration:underline}
.identity button{width:22px;height:22px}
.identity svg{width:14px;height:14px}
.stalled{color:var(--red)}
.slow{color:#915511}
.tag.slow{background:#fff1db}
.notes p{font-size:12px;flex:1 1 380px}
.notes button{margin-left:auto}
.notes button[aria-expanded=true] svg{transform:rotate(180deg)}
@container(max-width:740px){
  article{grid-template-columns:1fr 1fr}
  .identity{grid-column:1/-1}
  .stamp{margin:0;flex-basis:100%}
  article,header,.notes{padding:12px 15px}
}
</style>
