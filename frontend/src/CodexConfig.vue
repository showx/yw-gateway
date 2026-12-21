<script setup lang="ts">
import { computed, ref } from 'vue'
import { Copy } from 'lucide-vue-next'
import { copy, settings } from './api'
import type { employeeConnection } from './employeeChannels'
import { codexConfig, codexModel, codexTarget } from './usageAccess'
import UsageCertificate from './UsageCertificate.vue'

const props = defineProps<{client:ReturnType<typeof employeeConnection>['codex'];secret?:string}>()
const selected = ref('')
const model = computed({
  get:()=>codexModel(props.client,selected.value),
  set:(value:string)=>{selected.value=value},
})
const url = computed(()=>settings.value?.codex_usage_url)
const target = computed(()=>props.client && codexTarget(props.client.url,url.value))
const template = computed(()=>codexConfig(props.client,model.value,url.value))

function copyComplete() {
  if (!props.secret) return
  const config = codexConfig(props.client,model.value,url.value,props.secret)
  if (config) return copy(config)
}
</script>

<template>
  <section v-if="client && target && template" class="codex" aria-label="Codex 接入配置">
    <div class="switch-row">
      <strong>Codex 配置 · custom</strong>
      <span class="scope">{{ target.local ? '仅网关本机' : '局域网' }} · {{ target.usage ? '含月度余量地址' : '仅对话' }}</span>
    </div>
    <div class="inline">
      <select aria-label="Codex 默认模型" v-model="model">
        <option v-for="name in client.models" :key="name" :value="name">{{ name }}</option>
      </select>
      <button type="button" class="btn small" @click="copy(template)"><Copy/>复制 Codex 配置</button>
      <button v-if="secret" type="button" class="btn small primary" @click="copyComplete"><Copy/>复制完整配置（含密钥）</button>
    </div>
    <small>普通配置不含密钥。使用 CC Switch 时，请在服务商的 API Key 栏填写原员工 Key。</small>
    <small v-if="secret">完整配置含明文密钥，仅通过私密渠道交给员工本人。</small>
    <small v-if="target.insecure" class="warning">对话走 HTTP，会明文传输密钥，仅限可信内网。</small>
    <small v-if="!target.usage" class="warning">未启用可用的 HTTPS 余量接口，可通过个人查询页查看用量。</small>
    <UsageCertificate v-else-if="target.insecure && settings?.codex_usage_bundle"/>
    <details>
      <summary>预览配置与使用说明</summary>
      <pre>{{ template }}</pre>
      <small>直接使用 Codex 时，先备份 <code>~/.codex/config.toml</code>。将前两行放在文件顶部，合并同名字段及 <code>[model_providers.custom]</code> 段，保留其他设置。</small>
      <small>普通配置请保留原有员工密钥，或去掉最后一行开头的 # 并填入员工 Key。完整配置已填好密钥。保存后重启 Codex。</small>
      <small v-if="target.usage">支持服务商用量的客户端可读取月度额度。日、周和累计余量请在个人查询页查看。</small>
    </details>
  </section>
</template>

<style scoped>
.codex{background:#f4f8f8;border:1px solid var(--border);border-radius:10px;padding:13px 14px;min-width:0}
.codex strong{color:var(--ink)}
.switch-row,.inline{flex-wrap:wrap}
.scope{font-size:12px;color:var(--primary)}
.inline{margin:10px 0 7px}
select{flex:1 1 155px;height:34px;font-size:13px;text-overflow:ellipsis}
.warning{color:#91600f}
details{margin-top:8px;font-size:13px}
summary{cursor:pointer;color:var(--primary)}
pre{background:white;border-radius:7px;padding:10px 12px;white-space:pre-wrap;overflow-wrap:anywhere;user-select:all;font:12px/1.6 Consolas,monospace}
@media(max-width:520px){select{flex-basis:100%}.inline button{flex:auto}}
</style>
