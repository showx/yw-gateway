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
const warning = computed(() => modelError(model.value))
const config = computed(() => {
  if (warning.value) return ''
  const alias = model.value || 'MODEL_ID'
  return codexConfig({ name:'OpenAI 兼容', url:props.target.base, models:[alias] }, alias, props.usageUrl) ?? ''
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
            <p>在<a href="#config">接入配置</a>中填写模型名并复制配置。前两行放在文件顶部，其他设置合并到 <code>[model_providers.custom]</code>，同名字段只保留一份。若未设置密钥，去掉末行的 <code>#</code>，把引号内的提示换成自己的员工 Key 并保存。</p>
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
        <p v-if="warning" class="invalid" role="alert">{{ warning }}</p>
        <GuideCopy class="btn primary" :value="config" :label="model && !warning?'复制 Codex 配置':'复制配置模板'"/>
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
