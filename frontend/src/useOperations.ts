import {inject,onBeforeUnmount,provide,ref,watch,type InjectionKey} from 'vue'
import {api, attentionRefresh, reload, session, type Operations} from './api'

const source:InjectionKey<ReturnType<typeof createOperations>>=Symbol('gateway operations')
export function provideOperations() {provide(source,createOperations())}
export function useOperations() {return inject(source)!}

// Share a single poll across the toolbar, channel list and runtime panel.
function createOperations() {
  const state=ref<Operations>()
  const failed=ref(false)
  let sequence=0
  let disposed=false
  async function refresh() {
    if(disposed || !session.value?.authenticated) return
    const id=++sequence
    try {
      const result=await api<Operations>('/operations')
      if(!disposed && id===sequence) {state.value=result;failed.value=false}
    } catch { if(id===sequence) failed.value=true }
  }
  watch([reload,attentionRefresh,()=>session.value?.authenticated],()=>{
    if(session.value?.authenticated) void refresh()
    else {++sequence;state.value=undefined;failed.value=false}
  },{immediate:true})
  const tick=()=>{if(document.visibilityState==='visible') void refresh()}
  const timer=window.setInterval(tick,30000)
  document.addEventListener('visibilitychange',tick)
  onBeforeUnmount(()=>{
    disposed=true
    window.clearInterval(timer)
    document.removeEventListener('visibilitychange',tick)
  })
  return {state,failed,refresh}
}
