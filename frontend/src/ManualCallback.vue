<script setup lang="ts">
import {nextTick,onBeforeUnmount,ref} from 'vue'
import {ChevronDown,ClipboardCheck,LoaderCircle} from 'lucide-vue-next'
import {callbackError} from './chatgpt'

const props=defineProps<{loginUrl:string; busy:boolean; submit:(callback:string)=>void}>()
const expanded=ref(false)
const field=ref<HTMLInputElement>()
const hasValue=ref(false)
const error=ref('')

// Keep the one-use input out of form submission, Vue state and browser storage.
function clear(){
  if(field.value) field.value.value=''
  hasValue.value=false
  error.value=''
}
async function toggle(){
  if(props.busy) return
  clear()
  expanded.value=!expanded.value
  if(expanded.value){
    await nextTick()
    field.value?.focus()
  }
}
function send(){
  if(props.busy || !field.value) return
  const callback=field.value.value.trim()
  const problem=callbackError(callback,props.loginUrl)
  clear()
  if(problem){
    error.value=problem
    field.value.focus()
    return
  }
  props.submit(callback)
}
onBeforeUnmount(clear)
</script>
<template>
  <div class="manual">
    <button type="button" class="toggle" :aria-expanded="expanded" :disabled="busy" @click="toggle">
      <ClipboardCheck :size="16"/>手动填写回调 <span>回调地址 / Code</span><ChevronDown :size="15"/>
    </button>
    <div class="manual-body" v-if="expanded">
      <p>登录后未自动返回时，请复制浏览器地址栏中的完整回调地址，即使该页无法打开也可以复制。</p>
      <input ref="field" type="password" autocomplete="one-time-code" autocapitalize="off"
        :spellcheck="false" aria-label="回调地址或授权码 Code" :aria-invalid="!!error"
        placeholder="粘贴完整回调地址、参数或 Code" :disabled="busy"
        @input="error='';hasValue=!!field?.value.trim()" @keydown.enter.stop.prevent="send"/>
      <small>支持 code 与 state 参数，也可只粘贴本人本次登录的 Code。请勿填写密码、Cookie 或令牌。</small>
      <p role="alert" class="danger" v-if="error">{{error}}</p>
      <div class="actions">
        <button type="button" class="link" :disabled="busy || !hasValue" @click="clear();field?.focus()">清空</button>
        <button type="button" class="btn small primary" :disabled="busy || !hasValue" @click="send">
          <LoaderCircle class="spin" v-if="busy"/>{{busy?'正在提交…':'提交回调'}}
        </button>
      </div>
    </div>
  </div>
</template>
<style scoped>
.manual{margin-top:10px;background:#f1f8f6;border:1px solid #d5eae4;border-radius:9px}
.toggle{color:var(--primary);display:flex;align-items:center;gap:7px;padding:10px 12px;font-size:13px;font-weight:600;width:100%}
.toggle span{font-size:12px;color:var(--muted);font-weight:400}
.toggle svg:last-child{margin-left:auto}
.toggle[aria-expanded=true] svg:last-child{transform:rotate(180deg)}
.manual-body{padding:0 12px 12px}
p,small{font-size:12px;line-height:1.55;overflow-wrap:anywhere}
input{font-size:13px;margin:9px 0 4px}
.actions,.danger{margin-top:8px}
@media(max-width:420px){.toggle span{display:none}}
</style>
