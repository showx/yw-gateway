<script setup lang="ts">
import { computed, ref } from 'vue'
import { ElDialog } from 'element-plus'
import { Copy, Download, ExternalLink, Gauge, ShieldCheck } from 'lucide-vue-next'
import { copy, endpoint, session, settings } from './api'
import { authorizationAccess, usageAccess } from './usageAccess'
import BrowserTrust from './BrowserTrust.vue'
import UsageCertificate from './UsageCertificate.vue'

const props = defineProps<{compact?:boolean; localOnly?:boolean; authorization?:boolean}>()
const show = ref(false)
const showAuthorization = ref(false)
const auth = computed(()=>authorizationAccess(endpoint(),settings.value?.codex_usage_url,
  settings.value?.api_base || session.value?.api_base))
const access = computed(()=>{
  const s = settings.value
  const base = props.localOnly ? s?.api_base || session.value?.api_base || '' : endpoint()
  return usageAccess(base,s?.codex_usage_url,s?.codex_usage_bundle)
})
</script>

<template>
  <button v-if="authorization" type="button" class="btn" @click="showAuthorization=true"><ShieldCheck/>员工自助授权</button>
  <div v-else-if="compact" class="quick">
    <div class="inline">
      <button type="button" class="link" @click="showAuthorization=true"><ShieldCheck/>员工自助授权</button>
      <button type="button" class="link" :disabled="!access" @click="access && copy(access.page)"><Copy/>复制个人余量查询链接</button>
      <button type="button" class="link" @click="show=true">Codex 配置说明</button>
    </div>
    <small v-if="access?.insecure">HTTP 明文传输，仅限可信内网。</small>
  </div>
  <button v-else type="button" class="btn small" @click="show=true"><Gauge/>员工自查</button>
  <ElDialog v-model="showAuthorization" append-to-body destroy-on-close width="540px" title="员工自助授权">
    <div v-if="auth" class="stack guide">
      <section>
        <div class="switch-row">
          <strong>ChatGPT 授权页 · {{auth.local?'仅网关本机':'局域网 HTTPS'}}</strong>
          <a class="link" :href="auth.page" target="_blank" rel="noopener noreferrer">打开授权页<ExternalLink/></a>
        </div>
        <div class="inline">
          <input aria-label="员工自助授权链接" readonly :value="auth.page"/>
          <button type="button" class="btn primary" @click="copy(auth.page)"><Copy/>复制授权链接</button>
        </div>
        <small v-if="auth.local">此地址仅限网关电脑使用。员工需要在其他设备上授权时，请先配置可信的局域网 HTTPS。</small>
        <template v-else>
          <small>浏览器出现证书警告或 Windows 提示名称不匹配时，请联系管理员，勿跳过校验。</small>
          <BrowserTrust :page="auth.page"/>
        </template>
      </section>
      <section>
        <strong>如何接入员工账号</strong>
        <ol>
          <li>请员工打开上方链接，点「使用 ChatGPT 授权」并在官方页面登录。多人授权时请依次操作。</li>
          <li>网关电脑会自动回调。在其他电脑上，请员工将地址栏中的完整回调地址粘贴到原页，点「提交回调」。核对账号后点「确认授权」。</li>
          <li>每次确认都会新建一个停用的渠道。在<a class="link" href="#audit?action=device_login">自助授权记录</a>查看确认时间，点击渠道编号核对邮箱和套餐。</li>
          <li>核对后添加模型，在「员工管理」分配渠道，再启用渠道。网关不会自动匹配员工。</li>
        </ol>
      </section>
      <div class="billing">更换或解除原专属绑定时，请员工在授权页选择「管理已有专属绑定」，用本人 Key 验证。请勿向员工索取密码、回调地址或授权码。</div>
    </div>
    <p v-else role="alert">暂时无法生成授权链接，请刷新页面并检查网关地址。</p>
  </ElDialog>
  <ElDialog v-model="show" append-to-body destroy-on-close width="570px" title="员工自查余量">
    <div v-if="access" class="stack guide">
      <section>
        <div class="switch-row">
          <strong>个人查询页 · {{access.local?'仅本机':'局域网'}}</strong>
          <a class="link" :href="access.page" target="_blank" rel="noopener noreferrer">打开查询页<ExternalLink/></a>
        </div>
        <div class="inline">
          <input aria-label="个人余量查询链接" readonly :value="access.page"/>
          <button type="button" class="btn" @click="copy(access.page)"><Copy/>复制链接</button>
        </div>
        <p class="hint">员工在查询页手动输入自己的员工 Key，只能查看本人今日、本周、本月和累计用量。链接和配置都不含密钥。</p>
        <small v-if="access.local">此地址仅在网关电脑上可用。</small>
        <small v-else-if="access.insecure">HTTP 会明文传输员工 Key，请仅在可信内网使用。</small>
      </section>
      <p v-if="!compact" class="hint">需要完整 Codex 配置时，请到「员工管理 → 管理密钥」选择该员工可用的模型并复制配置。</p>
      <section v-if="access.bundle">
        <div class="switch-row download">
          <strong>在 Codex 中查看月度余量</strong>
          <button v-if="access.certificateConfig" type="button" class="link" @click="copy(access.certificateConfig)"><Copy/>复制余量配置行</button>
        </div>
        <code class="line">{{access.certificateConfig}}</code>
        <p class="hint">在当前服务商的配置段（如 <code>[model_providers.custom]</code>）添加或更新上面一行。{{ access.insecure ? 'HTTP 聊天仍可使用 HTTPS 查询余量。' : '聊天和余量查询使用同一张 HTTPS 证书。' }}</p>
        <UsageCertificate/>
      </section>
      <section v-if="access.bundle">
        <div class="switch-row download">
          <strong>也可使用 Windows 配置助手</strong>
          <a href="/admin/api/usage-package" download class="btn primary small"><Download/>下载员工配置包</a>
        </div>
        <p class="hint">请管理员在本机下载 ZIP 并交给员工，包内含公开证书、配置脚本和说明，不含员工密钥。</p>
        <ol>
          <li>请员工完全退出 Codex，解压配置包。</li>
          <li v-if="!access.insecure">此包适用于 HTTPS 聊天地址。若选择改用 HTTPS，请先核对服务商的 <code>base_url</code>、已有的 <code>usage_url</code> 和生图 MCP 地址，使用 CC Switch 时请同步更新其中的配置。</li>
          <li>运行 <code>配置余量.cmd</code>，核对网关地址后确认。脚本会为当前服务商补充缺少的 <code>usage_url</code>，并为当前用户的 Codex 指定随附证书。</li>
          <li>重新启动支持余量查询的 Codex。只复制配置行无法完成证书配置。</li>
        </ol>
      </section>
      <section v-else>
        <div class="switch-row">
          <strong>在 Codex 中查看月度余量</strong>
          <button v-if="access.config" type="button" class="link" @click="copy(access.config)"><Copy/>复制配置行</button>
        </div>
        <template v-if="access.config">
          <code class="line">{{access.config}}</code>
          <small v-if="access.configLocal">该配置仅适用于网关电脑上的 Codex。</small>
          <p class="hint">在员工的 <code>config.toml</code> 中找到当前服务商对应的配置段。服务商 ID 为 <code>custom</code> 时，该段是 <code>[model_providers.custom]</code>。</p>
          <p class="hint">在该段添加上面一行。已有 <code>usage_url</code> 时只更新其值，保留其他配置。保存后重启 Codex，仅支持此配置的版本生效。</p>
        </template>
        <p v-else class="hint">Codex 仅接受 HTTPS 或本机回环 HTTP 地址。请管理员为网关配置员工设备信任的 HTTPS，生效后再复制配置行。当前可通过上方网页查询。</p>
      </section>
      <div class="billing">员工在网关的月度账单与上游 ChatGPT 账号余量分开计算。月额度为 0 表示不限。模型的输入、缓存读写和输出单价均为 0 时，仍统计 Token，不扣减额度。</div>
    </div>
    <p v-else role="alert">未获取到网关 API 地址，请刷新页面后重试。</p>
  </ElDialog>
</template>

<style scoped>
.quick .inline{flex-wrap:wrap;gap:2px 18px}
.guide{overflow-wrap:anywhere}
.guide strong{color:var(--ink)}
.guide .inline,.line{margin:7px 0 9px}
.guide section+section{padding-top:14px;border-top:1px solid var(--border)}
.download{flex-wrap:wrap;margin-bottom:8px}
.guide ol{padding-left:21px;margin:9px 0 0;font-size:13px;line-height:1.65}
.guide li+li{margin-top:4px}
.guide li::marker{color:var(--primary);font-weight:600}
.guide code{color:var(--soft)}
.line,.billing{display:block;padding:10px 13px;border-radius:8px;background:#f4f7f8}
.line{user-select:all}
.billing{font-size:13px;line-height:1.65}
small{color:#91600f}
@media(max-width:440px){
  .guide .switch-row,.guide .inline{flex-wrap:wrap;gap:4px}
  .guide .inline .btn{width:100%;margin-top:4px}
}
</style>
