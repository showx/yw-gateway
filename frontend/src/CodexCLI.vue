<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { ChevronRight, RefreshCw, Terminal, TriangleAlert } from 'lucide-vue-next'
import { api, reload, when } from './api'

defineProps<{ compact?: boolean }>()
const sources = { path:'PATH', standalone:'独立安装', desktop:'桌面版内置' }
interface CLIStatus {
  checked_at: string
  candidates: { source:keyof typeof sources; version:string; selected:boolean }[]
  guide_version: string
  below_guide: boolean
}
const status = ref<CLIStatus>()
const loading = ref(false)
const selected = computed(() => status.value?.candidates.find(c => c.selected))
const others = computed(() => status.value?.candidates.filter(c => !c.selected))
const label = computed(() => loading.value ? '检测中…' : !status.value ? '读取失败'
  : !selected.value ? '未找到' : selected.value.version || '版本未知')
const warning = computed(() => !loading.value && (!selected.value?.version || status.value?.below_guide))
const controller = new AbortController()

async function load(refresh=false) {
  if (loading.value) return
  loading.value = true
  try {
    status.value = await api<CLIStatus>(refresh ? '/settings/codex-cli/refresh' : '/settings/codex-cli',
      refresh ? 'POST' : 'GET', undefined, controller.signal)
  } catch {
    status.value = undefined
  } finally { loading.value = false }
}
watch(reload, () => load(), {immediate:true})
onBeforeUnmount(() => controller.abort())
</script>

<template>
  <a v-if="compact" href="#settings" class="link cli-link" :class="{warning}" title="在系统设置中查看网关电脑上的 Codex CLI">
    <TriangleAlert v-if="warning"/><Terminal v-else/>
    <span>Codex CLI {{label}}<template v-if="!loading && status?.below_guide"> · 低于参考版本</template></span>
    <ChevronRight/>
  </a>
  <section v-else class="panel pad cli" aria-labelledby="cli-title" :aria-busy="loading">
    <header class="inline">
      <h2 id="cli-title">本机 Codex CLI</h2>
      <small v-if="status">检测于 {{when(status.checked_at)}} · 缓存 5 分钟</small>
      <button type="button" class="btn small" :disabled="loading" @click="load(true)">
        <RefreshCw :class="{spin:loading}"/>重新检测
      </button>
    </header>
    <div role="status">
      <div class="inline versions">
        <strong :class="{warning}">{{label}}</strong>
        <template v-if="!loading && selected">
          <span class="tag">当前使用 · {{sources[selected.source]}}</span>
          <span v-for="(other,i) in others" :key="i">{{sources[other.source]}} {{other.version || '版本未知'}}</span>
        </template>
      </div>
      <div v-if="warning" class="notice">
        <template v-if="!status">无法读取检测结果，请重新检测。</template>
        <template v-else-if="!selected">请在网关电脑上安装支持 App Server 的 Codex CLI 后重新检测。如果修改了 PATH，请重启网关。</template>
        <template v-else-if="!selected.version">无法读取版本，请用运行网关的账号检查所选 CLI 的执行权限，并用 <code>--version</code> 核对版本。</template>
        <template v-else>当前版本低于接入文档的参考版本 {{status.guide_version}}。如遇兼容问题，建议升级后重新检测。</template>
      </div>
    </div>
    <p class="hint">ChatGPT 授权渠道使用网关电脑上的 Codex CLI，优先选用检测到的最高版本。API Key 渠道不依赖 CLI。</p>
  </section>
</template>

<style scoped>
.cli-link,.versions{overflow-wrap:anywhere}
.cli-link{white-space:normal}
.cli{margin-bottom:20px;container-type:inline-size}
header,.versions{flex-wrap:wrap;gap:6px 14px}
header small{margin:0}
header button{margin-left:auto}
.versions{margin:10px 0 8px;color:var(--soft);font-size:13px}
strong{font-size:19px;color:var(--primary-dark)}
.warning{color:#865b18}
@container(max-width:560px){header small{order:1;width:100%}}
</style>
