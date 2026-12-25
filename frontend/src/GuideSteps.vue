<script setup lang="ts">
import { computed, ref } from 'vue'
import { ArrowUpRight, ChevronDown, Settings2, ShieldCheck } from 'lucide-vue-next'
import { codexConfig, type codexTarget } from './usageAccess'
import { modelError } from './guide'
import GuideCopy from './GuideCopy.vue'

const props = defineProps<{target: NonNullable<ReturnType<typeof codexTarget>>; usageUrl?: string; hasDownloads: boolean}>()
const methods = ['CC Switch', '手动配置 Codex', '其他客户端']
const selected = ref(0)
const model = ref('')
const images = ref<'default'|'remote'|'local'>('default')
const tools = computed(() => images.value !== 'default')
const warning = computed(() => modelError(model.value) || (tools.value && !model.value ? '启用工具前，请先填写模型名。' : ''))
const config = computed(() => {
  if (warning.value) return ''
  const alias = model.value || 'MODEL_ID'
  return codexConfig({ name:'OpenAI 兼容', url:props.target.base, models:[alias], toolModels:tools.value ? [alias] : [] },
    alias, props.usageUrl, undefined, images.value==='local'?'local':'remote') ?? ''
})
const imageSection = computed(() => {
  const start = config.value.indexOf('[mcp_servers.yw_gateway]\n')
  return start < 0 ? '' : config.value.slice(start)
})
const addresses = computed(() => [
  { title: selected.value === 2 ? 'OpenAI 兼容 · Base URL' : '接口地址 · Base URL', url:props.target.base },
  ...(selected.value === 2 ? [{ title:'Anthropic · 自动附加 /v1/messages', url:props.target.base.slice(0,-3) }] : []),
])
</script>

<template>
  <div class="tutorial">
    <div class="instructions">
      <div class="tabs" role="group" aria-label="接入方式">
        <button v-for="(method,i) in methods" :key="method" @click="selected=i"
                :aria-pressed="selected===i" aria-controls="steps">{{ method }}</button>
      </div>
      <ol id="steps">
        <li>
          <h3>领取员工密钥和模型名</h3>
          <p>连接公司内网，请管理员私下发给你本人的 API Key 和可用模型名。无需注册网关账号。</p>
          <p v-if="!target.local && !target.insecure">如遇 HTTPS 证书警告，请向管理员核对证书，勿跳过校验。使用本机自动存图时，Windows 也需信任该证书。</p>
          <p v-if="!target.local && !target.insecure && selected!==2">若选择改用 HTTPS，可保留原员工 Key，更新服务商的 <code>base_url</code> 和 <code>usage_url</code>。已有生图工具请同步更新 <code>url</code> 或 <code>env.YW_GATEWAY_MCP_URL</code>。使用 CC Switch 时请在其中保存修改。</p>
        </li>
        <template v-if="selected===0">
          <li>
            <h3>安装并添加供应商</h3>
            <p><template v-if="hasDownloads">在<a href="#downloads">工具下载</a>中分别下载</template><template v-else>联系 IT 获取</template>并安装 ChatGPT 桌面版和 CC Switch。退出 Codex，在 CC Switch 的「Codex → 直连」中添加自定义供应商，名称填 <strong>YW Gateway</strong>。</p>
          </li>
          <li>
            <h3>复制配置并切换</h3>
            <p>在<a href="#config">接入配置</a>中填写模型名，复制配置到供应商的配置区。将员工密钥单独粘贴到 API Key 栏。保存并切换，确认 YW Gateway 显示「使用中」。</p>
          </li>
        </template>
        <template v-else-if="selected===1">
          <li>
            <h3>退出 Codex，备份配置文件</h3>
            <p>按 Win + R 打开 <code>%USERPROFILE%\.codex</code>，备份并编辑 <code>config.toml</code>。如果目录或文件不存在，请先新建。</p>
          </li>
          <li>
            <h3>合并配置，填入个人密钥</h3>
            <p>在<a href="#config">接入配置</a>中填写模型名并复制配置。前两行放在文件顶部，按段合并其他设置，同名字段只保留一份。若未设置对话密钥，取消 <code>experimental_bearer_token</code> 行的注释，填入员工 Key。</p>
          </li>
        </template>
        <template v-else>
          <li>
            <h3>选择协议并填写地址</h3>
            <p>选择与分配模型匹配的协议。在<a href="#config">接入配置</a>中复制地址。OpenAI 兼容客户端通常需要带 <code>/v1</code>。若 Anthropic 客户端自动附加 <code>/v1/messages</code>，只填根地址。</p>
          </li>
          <li>
            <h3>设置密钥和模型</h3>
            <p>在 API Key 栏粘贴员工密钥，模型栏填写管理员给出的完整模型名。支持刷新模型列表的客户端也可从列表选择。确认后保存。</p>
          </li>
        </template>
        <li v-if="selected!==2 && tools">
          <h3>{{ images==='local' ? '开启本机自动存图' : '配置独立生图 MCP' }}</h3>
          <p>已有配置时，只需添加或整段替换 <code>[mcp_servers.yw_gateway]</code>。
            <template v-if="images==='local'">去掉 <code>env.YW_GATEWAY_KEY</code> 行开头的 <code>#</code>，在引号内填入同一员工 Key。</template>
            <template v-else>去掉 <code>http_headers</code> 行开头的 <code>#</code>，保留 <code>Bearer</code> 和空格，填入同一员工 Key。</template>
            换密钥或模型时需同步更新。切换到其他服务商后，工具仍可能生效。</p>
          <p v-if="images==='local'">生图或改图后，按 Win + R 输入 <code>%USERPROFILE%\Pictures\YW-Gateway</code> 即可查看原图。</p>
        </li>
        <li>
          <h3>重启{{ selected===2 ? '客户端' : ' Codex' }}，验证连接</h3>
          <p>新建对话并发送「请只回复 OK」。收到回复后，打开<a :href="target.page" target="_blank" rel="noopener noreferrer">个人用量<ArrowUpRight/></a>，核对请求数是否增加。</p>
        </li>
      </ol>
    </div>
    <aside id="config">
      <h3><Settings2/>接入配置</h3>
      <div v-for="address in addresses" :key="address.url" class="field">
        <span>{{ address.title }}</span>
        <div class="address">
          <code>{{ address.url }}</code>
          <GuideCopy :value="address.url" :label="addresses.length===1?'复制接口地址':'复制 '+address.title" compact/>
        </div>
      </div>
      <template v-if="selected!==2">
        <label class="field">
          <span>模型名</span>
          <input v-model.trim="model" placeholder="填写管理员提供的模型名" maxlength="160" autocomplete="off" spellcheck="false" :aria-invalid="!!warning">
        </label>
        <label class="field">
          <span>生图方式 · 仅限 ChatGPT 授权渠道</span>
          <select v-model="images">
            <option value="default">沿用现有配置</option>
            <option value="local">自动保存原图到本机（Windows）</option>
            <option value="remote">使用远程生图 MCP</option>
          </select>
        </label>
        <p v-if="images==='local'" class="description">Codex 将运行配置中的 Windows PowerShell，保存原图并在对话中展示。本机路径可能包含用户名，会随工具结果发给模型。</p>
        <p class="tool-notice"><template v-if="tools">完整配置启用独立搜索。生图 MCP 自动允许 <code>imagegen</code> 生成和编辑图片。</template><template v-else>可直接请求生图，无需个人 OpenAI API Key。</template>生图会消耗账号额度。</p>
        <p v-if="warning" class="invalid" role="alert">{{ warning }}</p>
        <GuideCopy class="btn primary" :value="config" :label="model && !warning?'复制 Codex 配置':'复制配置模板'"/>
        <GuideCopy v-if="tools" class="btn mcp" :value="imageSection" label="仅复制生图配置"/>
        <details>
          <summary>预览 config.toml<ChevronDown/></summary>
          <pre v-if="config">{{ config }}</pre>
          <p v-if="!model">请将 MODEL_ID 替换为管理员提供的模型名。</p>
        </details>
      </template>
      <p v-else class="protocols">完整请求路径<code>/v1/responses</code><code>/v1/chat/completions</code><code>/v1/messages</code></p>
      <div class="notice">
        <ShieldCheck/>
        <p>{{ target.local ? '此地址仅限网关本机使用。' : target.insecure ? 'HTTP 会明文传输密钥，仅限可信内网使用。' : '' }}请勿分享密钥或含密钥的配置截图。</p>
      </div>
    </aside>
  </div>
</template>

<style scoped>
select { width:100%; min-height:42px; padding:0 8px; margin-top:5px; background:white; border:1px solid #d8e5df; border-radius:8px; font:inherit; color:inherit }
.description { margin-bottom:8px; font-size:13px }
aside :deep(.btn.mcp) { width:100%; margin-top:8px; height:40px; border-radius:8px }
pre { max-height:340px; overflow:auto }
.tool-notice { margin-bottom:14px; font-size:13px; color:#91600f }
</style>
