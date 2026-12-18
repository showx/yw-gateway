import {onBeforeUnmount,ref,watch} from 'vue'
import {api, reload, type Operations} from './api'

export function useOperations() {
  const state=ref<Operations>()
  const failed=ref(false)
  let busy=false
  let disposed=false
  async function refresh() {
    if(busy || disposed) return
    busy=true
    try {
      const result=await api<Operations>('/operations')
      if(!disposed) {state.value=result;failed.value=false}
    } catch { failed.value=true }
    finally {busy=false}
  }
  watch(reload,refresh,{immediate:true})
  const tick=()=>{if(document.visibilityState==='visible') void refresh()}
  const timer=window.setInterval(tick,30000)
  document.addEventListener('visibilitychange',tick)
  onBeforeUnmount(()=>{
    disposed=true
    window.clearInterval(timer)
    document.removeEventListener('visibilitychange',tick)
  })
  return {state,failed}
}
