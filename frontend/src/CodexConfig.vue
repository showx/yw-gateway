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
const target = computed(()=>props.client && codexTarget(props.client.url,url.value,settings.value?.codex_usage_bundle))
const images = ref<'remote'|'local'>('remote')
const template = computed(()=>codexConfig(props.client,model.value,url.value,undefined,images.value))
const tools = computed(()=>props.client?.toolModels.includes(model.value))

function copyComplete() {
  if (!props.secret) return
  const config = codexConfig(props.client,model.value,url.value,props.secret,images.value)
  if (config) return copy(config)
}
</script>

<template>
  <section v-if="client && target && template" class="codex" aria-label="Codex 接入配置">
    <div class="switch-row">
      <strong>Codex 配置 · custom</strong>
      <span class="scope">{{ target.local ? '仅网关本机' : '局域网' }} · {{ target.usage ? '含月度余量地址' : '不含余量地址' }}</span>
    </div>
    <div class="inline">
      <select aria-label="Codex 默认模型" v-model="model">
        <option v-for="name in client.models" :key="name" :value="name">{{ name }}</option>
      </select>
      <select v-if="tools" aria-label="生图方式" v-model="images">
        <option value="remote">远程生图 MCP</option>
        <option value="local">自动保存原图到本机（Windows）</option>
      </select>
      <button type="button" class="btn small" @click="copy(template)"><Copy/>复制 Codex 配置</button>
      <button v-if="secret" type="button" class="btn small primary" @click="copyComplete"><Copy/>复制完整配置（含密钥）</button>
    </div>
    <small>普通配置不含密钥。使用 CC Switch 时，请在服务商的 API Key 栏填写原员工 Key。</small>
    <template v-if="tools">
      <template v-if="images==='local'">
        <small>Codex 会在员工电脑上运行配置中的 Windows PowerShell，将原图保存到 <code>%USERPROFILE%\Pictures\YW-Gateway</code> 并在对话中展示。路径可能包含用户名，会随工具结果发给模型。</small>
        <small>已有生图配置时请整段替换 <code>[mcp_servers.yw_gateway]</code>。普通配置需取消 <code>env.YW_GATEWAY_KEY</code> 行的注释并填入同一员工 Key，换模型或密钥后需同步更新。</small>
      </template>
      <small v-else>普通配置需取消 <code>http_headers</code> 行的注释，保留 <code>Bearer</code> 和空格，填入同一员工 Key。换模型或密钥时请同步更新。</small>
      <small class="warning">模板启用搜索，并自动允许 <code>imagegen</code> 生成和编辑图片。调用会消耗账号额度。</small>
    </template>
    <small v-else>当前别名优先走 API Key 渠道。搜索和生图取决于上游支持，模板不自动启用网关工具。</small>
    <small v-if="secret">完整配置含明文密钥，仅通过私密渠道交给员工本人。</small>
    <small v-if="target.insecure" class="warning">HTTP 会明文传输密钥，仅限可信内网。</small>
    <small v-if="!target.usage" class="warning">未启用可用的 HTTPS 余量接口，可通过个人查询页查看用量。</small>
    <UsageCertificate v-else-if="target.bundle"/>
    <details>
      <summary>预览配置与使用说明</summary>
      <pre>{{ template }}</pre>
      <small>直接使用 Codex 时，先备份 <code>~/.codex/config.toml</code>。将前两行放在文件顶部，按段合并设置，同名字段只保留一份。</small>
      <small>普通配置可保留现有对话密钥，或取消 <code>experimental_bearer_token</code> 行的注释并填入员工 Key。完整配置已填好密钥。保存后重启 Codex。</small>
      <small v-if="tools">生图使用 <code>[mcp_servers.yw_gateway]</code>，切换到其他服务商后仍可能生效。若不再使用，请移除该段。</small>
      <small v-if="tools">也可将员工 Key 设为用户环境变量 <code>YW_GATEWAY_KEY</code>。用 <code>env_key = "YW_GATEWAY_KEY"</code> 替换对话密钥行，用 <code>{{ images==='local' ? 'env_vars = ["YW_GATEWAY_KEY"]' : 'bearer_token_env_var = "YW_GATEWAY_KEY"' }}</code> 替换生图密钥行，重启客户端。</small>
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
pre{background:white;border-radius:7px;padding:10px 12px;white-space:pre-wrap;overflow-wrap:anywhere;user-select:all;font:12px/1.6 Consolas,monospace;max-height:340px;overflow:auto}
@media(max-width:520px){select{flex-basis:100%}.inline button{flex:auto}}
</style>
