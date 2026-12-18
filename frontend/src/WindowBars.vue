<script setup lang="ts">
import { computed } from 'vue'
import { when, type UsageWindow } from './api'
import { resetLabel, usageLabel } from './windowTime'

const props = defineProps<{ source?: UsageWindow; now: number; compact?: boolean }>()
const rows = computed(() => (['five', 'seven'] as const).map(period => {
  const sample = props.source?.[period]
  const label = usageLabel(sample?.percent)
  const reset = sample?.reset_at
  const timed = !!reset && !reset.startsWith('0001-') && Number.isFinite(Date.parse(reset))
  return {
    period,
    title: period === 'five' ? '5 小时' : '7 天',
    tag: period === 'five' ? '5h' : '7d',
    value: label === '—' ? undefined : sample?.percent,
    label,
    expired: timed && Date.parse(reset) <= props.now,
    exact: timed ? '重置时间 ' + when(reset) : undefined,
    remaining: timed || label !== '—' ? resetLabel(reset, props.now) : '—'
  }
}))
</script>
<template>
  <div class="windows" :class="{ compact }">
    <div v-for="row in rows" :key="row.period" class="window-row"
      :class="[row.period, { expired:row.expired }]" :title="row.exact">
      <span class="time-tag">{{row.tag}}</span>
      <div class="track" :class="{ unknown:row.value===undefined }"
        :role="row.value===undefined ? undefined : 'meter'"
        :aria-label="row.title + '已用'" :aria-valuenow="row.value" aria-valuemin="0" aria-valuemax="100">
        <div v-if="row.value!==undefined" class="fill"
          :class="{warning:row.value>=80,full:row.value>=100}"
          :style="{width:row.value+'%', minWidth:row.value ? '2px' : '0'}"></div>
      </div>
      <span class="number">{{ row.label }}</span>
      <span class="countdown">{{ row.remaining }}</span>
    </div>
  </div>
</template>
<style scoped>
.windows{display:grid;gap:7px;min-width:247px;max-width:375px;font-size:12px;font-variant-numeric:tabular-nums;white-space:nowrap}
.window-row{display:grid;grid-template-columns:30px minmax(53px,1fr) 49px 94px;align-items:center;gap:7px}
.time-tag{border-radius:5px;text-align:center;padding:2px 0;font-weight:600;line-height:16px}
.five .time-tag{color:#4b55b9;background:#edf0ff}
.seven .time-tag{color:#137454;background:#ddf6e9}
.track{height:6px;border-radius:4px;background:#e8edf2;overflow:hidden}
.unknown{background:repeating-linear-gradient(115deg,#edf0f3,#edf0f3 4px,#f6f7fa 4px,#f6f7fa 8px)}
.fill{background:#626bc9;height:100%;border-radius:inherit;transition:width .25s ease}
.seven .fill{background:#1da382}
.fill.warning{background:#e4a032}
.fill.full{background:var(--red)}
.number{text-align:right;font-weight:600;color:var(--ink)}
.countdown{padding-left:4px;color:#627480}
.expired .fill{background:#b4c0c9}
.expired .number{color:var(--muted)}
.expired .countdown{color:#996120}
.compact{max-width:300px}
@media (max-width:450px){
  .windows{min-width:0;max-width:none}
  .window-row{grid-template-columns:29px minmax(30px,1fr) 48px 83px;gap:5px}
}
</style>
