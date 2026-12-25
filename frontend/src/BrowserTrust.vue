<script setup lang="ts">
import { computed, shallowRef, watch } from 'vue'
import { Copy, Download } from 'lucide-vue-next'
import { copy, settings } from './api'
import { browserCertificate, browserTrustSource } from './browserTrust'

const props=defineProps<{page:string}>()
const source=computed(()=>browserTrustSource(settings.value,props.page))
const filename=computed(()=>'YW-Gateway-'+source.value?.ip+'.cer')
const cert=shallowRef<Awaited<ReturnType<typeof browserCertificate>>>()

watch(source,async (current,_,onCleanup)=>{
  cert.value=undefined
  if (!current) return
  let cancelled=false
  onCleanup(()=>{cancelled=true})
  const result=await browserCertificate(current.pem)
  if (!cancelled) cert.value=result
},{immediate:true})

function download() {
  if (!cert.value || !source.value) return
  const link=document.createElement('a')
  link.href=URL.createObjectURL(cert.value.file)
  link.download=filename.value
  link.click()
  window.setTimeout(()=>URL.revokeObjectURL(link.href),30000)
}
</script>

<template>
  <details v-if="source" class="trust">
    <summary>Windows 浏览器首次访问 · 下载并核验根证书</summary>
    <p v-if="settings?.usage_cert?.legacy" role="alert">旧版证书可能被 Windows 拒绝。请管理员先按部署说明轮换证书，再向员工分发。</p>
    <template v-else-if="cert">
      <p>此根证书用于上方 HTTPS 地址。Codex 配置包不会修改浏览器信任。请通过可信渠道交付证书，用另一条可信渠道核对指纹。</p>
      <div class="actions">
        <button type="button" class="btn small" @click="download"><Download/>下载公开根证书 .cer</button>
        <button type="button" class="link" @click="copy(cert.sha256)"><Copy/>复制 SHA-256</button>
      </div>
      <code class="fingerprint">{{ cert.sha256 }}</code>
      <ol>
        <li>员工在下载目录打开 PowerShell，运行 <code>Get-FileHash .\{{ filename }} -Algorithm SHA256</code>。结果不一致时停止安装。</li>
        <li>经 IT 批准后双击文件，选择「安装证书 → 当前用户 → 将所有的证书都放入下列存储 → 受信任的根证书颁发机构」。这会影响当前用户下使用 Windows 证书库的应用。</li>
        <li>完全退出并重开浏览器，访问上方授权链接。确认地址正确且没有证书警告后再登录。</li>
      </ol>
      <p>撤销时，打开 <code>certmgr.msc</code> 的「受信任的根证书颁发机构 → 证书」，将目标证书导出为 DER，核对上述 SHA-256 后仅删除本次导入的证书。</p>
    </template>
    <p v-else-if="cert===null" role="alert">无法核验公开证书。请在网关本机用支持 Web Crypto 的浏览器刷新管理后台，仍失败请检查网关证书。</p>
    <p v-else>正在计算证书指纹…</p>
  </details>
</template>

<style scoped>
.trust{font-size:13px;line-height:1.65;margin-top:8px;overflow-wrap:anywhere}
summary{color:var(--primary);cursor:pointer}
p,ol,.actions{margin:8px 0}
ol{padding-left:20px}
li+li{margin-top:5px}
.actions{display:flex;align-items:center;gap:12px;flex-wrap:wrap}
.fingerprint{display:block;user-select:all;background:#f4f7f8;padding:7px;border-radius:6px}
</style>
