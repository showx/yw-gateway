<script setup lang="ts">
import { computed } from 'vue'
import { Copy } from 'lucide-vue-next'
import { copy, settings } from './api'

const pem = computed(()=>settings.value?.codex_usage_ca ?? '')
</script>

<template>
  <details v-if="pem" class="certificate">
    <summary>首次使用网关 HTTPS 时配置 Codex 证书 · 免下载 ZIP</summary>
    <ol>
      <li>管理员通过可信渠道将下方公开证书交给员工。已配置同一证书可跳过。</li>
      <li>员工将证书全文另存为 <code>%USERPROFILE%\.codex\yw-usage-ca.pem</code>，保留首尾两行。</li>
      <li>在 Windows「编辑账户的环境变量」中新建用户变量 <code>CODEX_CA_CERTIFICATE</code>，值填上一步文件的完整绝对路径，完全退出并重启 Codex。</li>
    </ol>
    <small>此设置会影响当前用户的所有 Codex 连接。若已配置其他证书或 <code>SSL_CERT_FILE</code>，请先联系管理员，勿直接覆盖。</small>
    <button type="button" class="link" @click="copy(pem)"><Copy/>复制公开证书</button>
    <textarea readonly aria-label="网关 HTTPS 公开证书" rows="3" :value="pem" @focus="($event.target as HTMLTextAreaElement).select()"/>
  </details>
</template>

<style scoped>
.certificate{font-size:13px;line-height:1.65;margin-top:9px;overflow-wrap:anywhere}
summary{color:var(--primary);cursor:pointer}
ol{padding-left:20px;margin:8px 0}
li+li{margin-top:4px}
textarea{display:block;width:100%;padding:8px;color:var(--soft);font:12px/1.5 Consolas,monospace;resize:vertical;border:1px solid var(--border);border-radius:8px}
</style>
