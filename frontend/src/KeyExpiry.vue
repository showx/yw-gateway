<script setup lang="ts">
import { ref } from 'vue'
import { when } from './api'

defineProps<{ label:string }>()
// null means permanent. An incomplete custom date must never become a permanent key.
const expiry = defineModel<string|null|undefined>({ required:true })
const original = expiry.value
const mode = ref(original ? 'keep' : 'never')
const custom = ref(original ? when(original).replace(' ', 'T') : '')

function update() {
  if (mode.value === 'never') expiry.value = null
  else if (mode.value === 'keep') expiry.value = original
  else if (mode.value === 'custom') {
    const time = Date.parse(custom.value + '+08:00')
    expiry.value = Number.isFinite(time) ? new Date(time).toISOString() : undefined
  } else {
    expiry.value = new Date(Date.now() + Number(mode.value)*86400000).toISOString()
  }
}
</script>
<template>
  <div class="field">
    <span>{{ label }}</span>
    <div class="duration">
      <select :aria-label="label" v-model="mode" @change="update">
        <option v-if="original" value="keep">沿用原到期时间</option>
        <option value="never">长期有效</option>
        <option v-for="days in [7,30,90]" :key="days" :value="String(days)">{{ days }} 天</option>
        <option value="custom">自定义时间</option>
      </select>
      <input v-if="mode==='custom'" aria-label="到期时间（上海时间）" type="datetime-local" v-model="custom" @input="update" required step="1" max="9999-12-31T23:59:59"/>
    </div>
    <small v-if="expiry !== null">{{ expiry ? when(expiry)+' 到期' : '请选择到期时间' }} · 上海时间</small>
  </div>
</template>
<style scoped>
.duration{display:flex;gap:8px;flex-wrap:wrap}
.duration select{flex:1 1 150px}
.duration input{flex:2 1 230px}
</style>
