<script setup lang="ts">
import { computed } from 'vue'
import { Timer } from 'lucide-vue-next'
import { when } from './api'
import { timeoutLabel } from './activeRequests'
import { connectionDetails, endDetails, routes, sampleResult, stages, timingSegments, type RequestTiming } from './requestTiming'
import { measuredSeconds } from './duration'

const props = defineProps<{timing:RequestTiming; status:number; chatgpt:boolean}>()
const end = computed(() => endDetails(props.status, props.timing))
const segments = computed(() => timingSegments(props.timing))
const probe = computed(() => props.timing.probe)
const attempts = computed(() => props.timing.attempts ?? [])
const skipped = computed(() => Math.max(0, (props.timing.attempt_count ?? 0) - attempts.value.length))
</script>

<template>
  <section class="timing" aria-label="分阶段耗时">
    <header>
      <strong class="inline"><Timer :size="16"/>分阶段耗时</strong>
      <b>合计 {{measuredSeconds(timing.total_ms)}}</b>
    </header>
    <small>从网关接收请求到转发结束，含鉴权和路由，不含结算。日志耗时从额度预留时起算。</small>
    <div class="line" v-if="timeoutLabel(timing)">
      <span>本次超时策略 <b>{{timeoutLabel(timing)}}</b></span>
      <span v-if="timing.end_reason==='upstream_timeout'" class="danger">上游超时</span>
    </div>
    <div v-if="end.responseStatus" class="line">
      <span>网关写出的响应头 <b>HTTP {{end.responseStatus}}</b></span>
      <span>最终记录 <b>{{status}}</b></span>
    </div>
    <small v-if="end.responseStatus">写出响应头后，请求仍可能中断。</small>
    <div class="strip" aria-hidden="true">
      <i v-for="part in segments" :key="part.name" :style="{background:part.color,flexGrow:part.ms}"/>
    </div>
    <div class="legend">
      <div v-for="part in segments" :key="part.name">
        <span><i :style="{background:part.color}"/>{{part.name}}</span>
        <b>{{measuredSeconds(part.ms)}}</b>
      </div>
    </div>
    <div class="line" v-if="timing.first_output_ms != null">
      <span>首次输出 <b>{{measuredSeconds(timing.first_output_ms)}}</b></span>
      <span v-if="timing.max_gap_ms != null">最长输出间隔 <b>{{measuredSeconds(timing.max_gap_ms)}}</b></span>
      <span v-if="end.afterOutput != null">末次输出至结束 <b>{{measuredSeconds(end.afterOutput)}}</b></span>
    </div>
    <small v-if="timing.first_output_ms != null">首次输出从接收请求算到网关观察到模型内容或工具调用。客户端是否收到无法据此确认。</small>
    <div class="line">
      <span>鉴权 {{measuredSeconds(timing.auth_ms)}}</span><span>读取与解析 {{measuredSeconds(timing.body_ms)}}</span>
      <span>路由 {{measuredSeconds(timing.route_ms)}}</span><span>额度预留 {{measuredSeconds(timing.reserve_ms)}}</span>
    </div>

    <template v-if="chatgpt">
      <div class="line" v-if="timing.codex_open_ms != null || timing.codex_start_ms != null">
        <span v-if="timing.codex_open_ms != null">Codex 启动 {{measuredSeconds(timing.codex_open_ms)}}</span>
        <span v-if="timing.codex_start_ms != null">{{ timing.codex_open_ms == null ? '渠道授权至收到响应头' : '发起回合' }} {{measuredSeconds(timing.codex_start_ms)}}</span>
      </div>
      <div class="network">
        <strong>同期网络参考</strong>
        <template v-if="probe">
          <div class="line">
            <span>{{routes[probe.route]}}</span>
            <b :class="{danger:probe.status!=='ok'}">{{sampleResult(probe)}}</b>
            <span v-if="probe.status==='failed' || probe.status==='timeout'">已用 {{measuredSeconds(probe.total_ms)}}</span>
            <span>{{when(probe.at)}}</span>
          </div>
          <div class="line" v-if="connectionDetails(probe)">{{connectionDetails(probe)}}</div>
          <small>前后 75 秒内独立检测到 chatgpt.com 的连接。检测耗时不计入本次调用，无法单独推断代理延迟。</small>
        </template>
        <small v-else>本次调用附近暂无已完成的网络检测。可在数据看板手动检测。</small>
      </div>
    </template>

    <div v-else-if="attempts.length" class="network">
      <strong>上游连接</strong>
      <small v-if="skipped">共 {{timing.attempt_count}} 次尝试，显示最后 {{attempts.length}} 次。</small>
      <div v-for="(attempt,index) in attempts" :key="index" class="attempt">
        <div class="line">
          <b>第 {{index+skipped+1}} 次 · 渠道 #{{attempt.channel_id}}</b>
          <span :class="{danger:!!attempt.stage || !attempt.status || attempt.status>=400}">
            {{attempt.status ? 'HTTP '+attempt.status : '无响应'}}
            <template v-if="attempt.stage"> · {{stages[attempt.stage] || '连接'}}异常</template>
          </span>
          <span>耗时 {{measuredSeconds(attempt.elapsed_ms)}}</span>
        </div>
        <div class="line" v-if="attempt.conn_ms != null || connectionDetails(attempt)">
          <span v-if="attempt.conn_ms != null">{{attempt.reused?'复用连接':'获取连接'}} {{measuredSeconds(attempt.conn_ms)}}</span>
          <span v-if="!attempt.reused">{{connectionDetails(attempt)}}</span>
        </div>
        <div class="line" v-if="attempt.write_ms != null || attempt.wait_ms != null || attempt.first_byte_ms != null">
          <span v-if="attempt.write_ms != null">发送 {{measuredSeconds(attempt.write_ms)}}</span>
          <span v-if="attempt.wait_ms != null">等待首字节 {{measuredSeconds(attempt.wait_ms)}}</span>
          <span v-if="attempt.first_byte_ms != null">发起至首字节 <b>{{measuredSeconds(attempt.first_byte_ms)}}</b></span>
        </div>
      </div>
      <small>等待首字节从请求发送完成算起，包含网络传输和上游处理。收到响应头时模型可能还未输出内容。</small>
    </div>
  </section>
</template>

<style scoped>
.timing{margin-top:18px;border:1px solid var(--border);border-radius:10px;padding:14px 16px;font-variant-numeric:tabular-nums;container-type:inline-size}
header,.line,.legend,.legend span{display:flex;align-items:center;gap:6px;flex-wrap:wrap}
header,.legend{justify-content:space-between}
header svg{color:var(--primary)}
b,strong{color:var(--ink);font-weight:600}
b.danger{color:var(--red)}
.strip{display:flex;height:8px;overflow:hidden;border-radius:4px;background:#edf2f5;margin:14px 0 9px}
.legend{font-size:12px}
.legend i{width:7px;height:7px;border-radius:50%}
.legend b{display:block;font-size:14px;margin:4px 0 0 13px}
.line{font-size:13px;margin-top:8px;gap:4px 14px;line-height:1.55}
.legend+.line{margin-top:14px}
.network{margin-top:12px;border-top:1px solid var(--border);padding-top:12px}
.network small{margin-top:7px}
.attempt+.attempt{margin-top:10px;padding-top:3px;border-top:1px dashed var(--border)}
.attempt .line+.line{margin-top:3px}
@container(max-width:360px) {
  .legend{display:grid}
  .legend>div{display:flex;gap:10px;justify-content:space-between}
  .legend b{margin:0;font-size:13px}
}
</style>
