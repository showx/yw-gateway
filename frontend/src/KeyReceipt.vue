<script setup lang="ts">
import { ElDialog } from 'element-plus'
import { Copy } from 'lucide-vue-next'
import { copy, when } from './api'
import type { employeeConnection, EmployeeAccess } from './employeeChannels'
import CodexConfig from './CodexConfig.vue'
import UsageAccess from './UsageAccess.vue'

const props = defineProps<{
  secret:string
  recipient:string
  enabled:boolean
  expiresAt:string|null
  access:EmployeeAccess
  connection:ReturnType<typeof employeeConnection>
  handover:string
}>()
defineEmits<{ done:[] }>()

function copyConnection() {
  const {clients,lan,hasLocal} = props.connection
  const lines = [
    'YW Gateway · '+(lan?'局域网':'仅网关本机'),
    'API Key  '+props.secret,
    props.expiresAt ? '有效至 '+when(props.expiresAt)+'（上海时间）' : '长期有效',
    ...clients.flatMap(c=>['',c.name+' Base URL  '+c.url, '模型别名 '+c.models.join('、')]),
    !lan && hasLocal ? 'ChatGPT 授权仅限授权者本人在网关电脑使用。' : '请妥善保管密钥，勿转发给他人。',
  ]
  return copy(lines.join('\n'))
}
</script>
<template>
  <ElDialog :model-value="true" title="已生成员工密钥" width="550px" :show-close="false" :close-on-press-escape="false" :close-on-click-modal="false">
    <div class="stack">
      <div class="notice">
        密钥仅显示一次，关闭后无法找回。请立即安全保存。
        <template v-if="!enabled">请先妥善保管，暂勿分发。</template>
        <template v-else-if="!connection.clients.length">请通过安全渠道单独交给 {{ recipient }}，可用于管理专属绑定和查询余量。</template>
        <template v-else-if="connection.localOnly">仅限 ChatGPT 授权者本人使用，请勿分发。</template>
        <template v-else-if="connection.lan">请通过安全渠道单独交给 {{ recipient }}。</template>
        <template v-else>当前地址仅网关电脑可用。其他设备接入前需开启局域网访问。</template>
      </div>
      <div class="field">
        <div class="switch-row"><strong>{{ recipient }} · API Key</strong>
          <button class="link" @click="copy(secret)"><Copy/>复制密钥</button>
        </div>
        <code class="secret">{{ secret }}</code>
        <small>{{ expiresAt ? '有效至 '+when(expiresAt)+'（上海时间）' : '长期有效' }}</small>
        <small v-if="handover">{{ handover }}</small>
      </div>
      <p v-if="!enabled" class="danger">员工已停用，启用后才能调用。</p>
      <p v-else-if="access.channel_ids?.length===0 && !access.team_channel_ids?.length" class="danger">尚未分配渠道，暂时无法调用模型。可在「分组与权限」分配 ChatGPT 账号，也可直接为员工选择个人渠道。</p>
      <p v-else-if="!connection.clients.length" class="danger">暂无可用模型，请检查员工权限并启用相应的渠道和模型。</p>
      <template v-else>
        <div class="field" v-for="client in connection.clients" :key="client.name">
          <span>{{ client.name }} Base URL · {{ connection.lan ? '局域网' : '仅本机' }}</span>
          <div class="inline">
            <input :aria-label="client.name+' Base URL'" readonly :value="client.url"/>
            <button class="btn" @click="copy(client.url)"><Copy/>复制</button>
          </div>
          <small v-if="client.name==='Anthropic'">适用于自动添加 /v1/messages 的客户端。</small>
          <small class="aliases">模型别名 · {{ client.models.join('、') }}</small>
        </div>
        <small v-if="connection.hasLocal && !connection.localOnly">
          ChatGPT 授权仅限授权者本人在网关电脑使用。{{ connection.lan ? '上方仅列出团队可用模型。' : '' }}
        </small>
      </template>
      <CodexConfig v-if="enabled" :client="connection.codex" :secret="secret"/>
      <UsageAccess v-if="enabled" compact :local-only="connection.localOnly"/>
      <div class="footer">
        <button v-if="enabled && connection.clients.length && connection.clients.every(c=>c.url)" class="btn" @click="copyConnection">
          <Copy/>复制接入信息（含密钥）
        </button>
        <button class="btn primary" @click="$emit('done')">已保存，关闭</button>
      </div>
    </div>
  </ElDialog>
</template>
<style scoped>
.stack{gap:14px;overflow-wrap:anywhere}
.secret{display:block;user-select:all;line-height:1.7;background:#f3f7f8;border-radius:8px;padding:13px}
.aliases{max-height:84px;overflow:auto}
.footer{flex-wrap:wrap}
@media(max-width:500px){.footer button{flex:1 0 100%}}
</style>
