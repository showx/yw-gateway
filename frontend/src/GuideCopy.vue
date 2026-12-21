<script setup lang="ts">
import { ref, onBeforeUnmount, nextTick, watch } from 'vue'
import { Check, Copy, Link2 } from 'lucide-vue-next'

defineOptions({ inheritAttrs: false })
const props = defineProps<{ value: string; label: string; share?: boolean; compact?: boolean }>()
const copied = ref(false)
const failed = ref(false)
const manual = ref<HTMLDialogElement>()
let timer: number | undefined
watch(() => props.value, () => { copied.value = false })
onBeforeUnmount(() => window.clearTimeout(timer))

async function copy() {
  const value = props.value
  failed.value = false
  try {
    await navigator.clipboard.writeText(value)
    copied.value = true
  } catch {
    // Plain HTTP on the LAN does not expose the asynchronous clipboard API.
    const box = document.createElement('textarea')
    box.value = value
    box.readOnly = true
    box.style.cssText = 'position:fixed;top:0;left:0;opacity:0'
    const focused = document.activeElement
    document.body.append(box)
    box.select()
    try {
      copied.value = document.execCommand('copy')
    } catch {
      copied.value = false
    } finally {
      box.remove()
      if (focused instanceof HTMLElement) focused.focus({preventScroll:true})
    }
    failed.value = !copied.value
    if (failed.value) {
      await nextTick()
      manual.value?.showModal()
    }
  }
  window.clearTimeout(timer)
  timer = window.setTimeout(() => { copied.value = false }, 2000)
}
</script>

<template>
  <button v-bind="$attrs" type="button" :disabled="!value" :aria-label="label" :title="label" @click="copy">
    <Check v-if="copied"/><Link2 v-else-if="share"/><Copy v-else/>
    <span :class="{sr:compact}" role="status">{{ copied ? '已复制' : label }}</span>
  </button>
  <dialog v-if="failed" ref="manual" aria-label="手动复制" @close="failed=false">
    <strong>请手动复制{{ label.replace(/^复制/, '') }}</strong>
    <textarea readonly aria-label="手动复制内容" :value="value" autofocus @focus="($event.target as HTMLTextAreaElement).select()"></textarea>
    <button class="btn" @click="manual?.close()">关闭</button>
  </dialog>
</template>
