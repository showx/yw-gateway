<script setup lang="ts">
import { computed, reactive } from 'vue'
import { Clock3 } from 'lucide-vue-next'
import { when, type UsageWindow } from './api'
import { resetLabel, usageLabel, windowStatus, windowTimestamp } from './windowTime'

const props = defineProps<{ source?: UsageWindow; now: number; compact?: boolean }>()
const expanded = reactive({ five: false, seven: false })
const rows = computed(() => (['five', 'seven'] as const).map(period => {
  const sample = props.source?.[period]
  const status = windowStatus(props.source, period, props.now)
  const current = status !== 'stale' && status !== 'unknown'
  const reset = sample?.reset_at
  const timed = Number.isFinite(windowTimestamp(reset))
  return {
    period, status,
    title: period === 'five' ? '5 小时' : '7 天',
    tag: period === 'five' ? '5h' : '7d',
    used: usageLabel(sample?.percent),
    remaining: usageLabel(sample?.percent, true),
    value: current && sample ? 100 - sample.percent : undefined,
    reset: timed ? reset : undefined,
    exact: timed ? '上海时间 ' + when(reset) + ' 重置' : undefined,
    countdown: timed || sample ? resetLabel(reset, props.now) : '—'
  }
}))
</script>

<template>
  <div class="windows" :class="{ compact }">
    <div v-for="row in rows" :key="row.period" class="window-row"
      :class="[row.period, row.status]" role="group" :aria-label="row.title + '用量窗口'">
      <span class="time-tag" aria-hidden="true">{{ row.tag }}</span>
      <span class="remaining">{{ row.status === 'stale' ? '上次剩余' : '剩余' }} {{ row.remaining }}</span>
      <span class="used" v-if="row.status !== 'unknown'">已用 {{ row.used }}</span>
      <span class="used" v-else>{{source?.updated_at ? '上游未提供' : '暂无数据'}}</span>
      <button v-if="row.reset" type="button" class="countdown" :title="row.exact"
        :aria-label="row.title + '窗口，' + row.countdown + '，' + row.exact"
        :aria-expanded="expanded[row.period]" @click="expanded[row.period] = !expanded[row.period]">
        <Clock3 :size="12" aria-hidden="true"/>{{ row.countdown }}
      </button>
      <span v-else-if="row.status !== 'unknown'" class="countdown">{{ row.countdown }}</span>
      <div v-if="row.value != null" class="track" role="meter"
        :aria-label="row.title + '剩余额度'" :aria-valuenow="row.value"
        :aria-valuetext="'剩余 ' + row.remaining" aria-valuemin="0" aria-valuemax="100">
        <div class="fill" :style="{ width: row.value + '%', minWidth: row.value ? '2px' : '0' }"></div>
      </div>
      <div v-else class="track placeholder" aria-hidden="true"></div>
      <time v-if="row.reset && expanded[row.period]" :datetime="row.reset">{{ row.exact }}</time>
    </div>
  </div>
</template>

<style scoped>
.windows{display:grid;gap:10px;width:100%;max-width:375px;container-type:inline-size;font-size:12px;
  line-height:16px;font-variant-numeric:tabular-nums;white-space:nowrap;color:var(--soft)}
.compact{max-width:340px;gap:8px}
.window-row{display:grid;grid-template-columns:28px auto 1fr auto;gap:4px 6px;align-items:center;
  grid-template-areas:"tag left used reset" "tag track track track"}
.time-tag{grid-area:tag;border-radius:5px;text-align:center;padding:2px 0;font-weight:600}
.five .time-tag{color:#4b55b9;background:#edf0ff}
.seven .time-tag{color:#137454;background:#ddf6e9}
.remaining{grid-area:left;font-weight:600;color:var(--ink)}
.used{grid-area:used}
.countdown{grid-area:reset;justify-self:end;display:inline-flex;gap:4px;align-items:center;color:inherit}
button.countdown{min-height:22px;border-radius:4px}
button.countdown:hover,button.countdown[aria-expanded=true]{color:var(--primary);text-decoration:underline;text-underline-offset:3px}
time{grid-column:2/-1;justify-self:end;white-space:normal}
.track{grid-area:track;height:5px;border-radius:4px;background:#e8edf2;overflow:hidden}
.placeholder{background:repeating-linear-gradient(115deg,#e8edf2,#e8edf2 4px,#f6f7fa 4px,#f6f7fa 8px)}
.fill{background:#626bc9;height:100%;border-radius:inherit}
.seven .fill{background:#1a9478}
.low .fill{background:#ce8011}
.low .remaining{color:#925406}
.exhausted .track{background:#f9d5d5}
.exhausted .remaining{color:#b62727}
.stale .remaining,.unknown .remaining{color:var(--soft);font-weight:500}
@container (max-width:306px){
  .window-row{grid-template-columns:28px 1fr auto;gap:1px 6px;
    grid-template-areas:"tag left reset" "tag track used"}
  .used{justify-self:end}
}
@container (max-width:235px){
  .window-row{grid-template-columns:28px 1fr auto;grid-template-areas:"tag left left" "track track track" "used used reset"}
  .used{justify-self:start}
  time{grid-column:1/-1}
}
</style>
