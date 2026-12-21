<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref } from 'vue'
import {
  ArrowUp, ArrowUpRight, ArrowRightLeft, BookOpen, ChevronDown, Download,
  Globe, Search, Terminal, X,
} from 'lucide-vue-next'
import GuideCopy from './GuideCopy.vue'
import GuideSteps from './GuideSteps.vue'
import { authorizationAccess, codexTarget } from './usageAccess'
import { fileSize, searchQuestions, tools, type GuideInfo } from './guide'
import illustration from './guide-hub.webp'

const info = ref<GuideInfo>()
const failed = ref(false)
const local = ['127.0.0.1', 'localhost', '[::1]'].includes(location.hostname)
const network = ref<'checking' | 'online' | 'offline'>('checking')
const target = computed(() => info.value && codexTarget(info.value.base, info.value.usageURL))
const home = computed(() => target.value?.base.replace(/v1$/, '') ?? '/')
const auth = computed(() => info.value && authorizationAccess(info.value.base, info.value.usageURL))
const links = computed(() => ({
  health: { title:'检查网关连接', url: home.value + 'health' },
  usage: { title:'个人用量', url: home.value + 'usage/' },
  authorize: { title:'员工自助授权', url: auth.value?.page },
}))
const navigation = computed(() => [
  { id: 'start', label: '快速接入' },
  ...(downloads.value.length ? [{ id: 'downloads', label: '工具下载' }] : []),
  { id: 'tutorial', label: '使用教程' },
  { id: 'faq', label: '常见问题' },
])
const active = ref('start')
const downloads = computed(() => tools.filter(tool => info.value?.files[tool.file]))
const keyword = ref('')
const filtered = computed(() => searchQuestions(keyword.value))
const query = ref<HTMLInputElement>()

async function load() {
  failed.value = false
  try {
    const response = await fetch('/guide/info', { cache: 'no-store', signal: AbortSignal.timeout(8000) })
    if (!response.ok) throw new Error()
    const data: GuideInfo = await response.json()
    if (!data.files || !data.base || !codexTarget(data.base, data.usageURL)) throw new Error()
    info.value = data
  } catch {
    failed.value = true
  }
  await nextTick()
  const section = [...navigation.value, { id: 'config' }].find(item => '#' + item.id === location.hash)
  if (section) document.getElementById(section.id)?.scrollIntoView({behavior:'instant'})
  trackSection()
}

async function checkHealth() {
  network.value = 'checking'
  try {
    const response = await fetch('/health', { cache:'no-store', signal:AbortSignal.timeout(5000) })
    const data = await response.json()
    network.value = response.ok && data.service === 'yw-gateway' && data.status === 'ok' ? 'online' : 'offline'
  } catch {
    network.value = 'offline'
  }
}

function trackSection() {
  const offset = (document.querySelector('header')?.offsetHeight ?? 0) + 70
  const section = [...navigation.value].reverse().find(item => {
    const element = document.getElementById(item.id)
    return element && element.getBoundingClientRect().top <= offset
  })
  const end = window.scrollY + innerHeight >= document.documentElement.scrollHeight - 2
  active.value = end && window.scrollY > 0 ? 'faq' : section?.id ?? 'start'
}

onMounted(() => {
  load()
  checkHealth()
  window.addEventListener('scroll', trackSection, {passive:true})
  window.addEventListener('resize', trackSection)
})
onBeforeUnmount(() => {
  window.removeEventListener('scroll', trackSection)
  window.removeEventListener('resize', trackSection)
})
</script>

<template>
  <header>
    <div class="wrap bar">
      <a class="brand" :href="local ? '/' : '#start'"><img :src="'/guide/mark.svg'" width="36" height="36" alt="">YW Gateway</a>
      <nav aria-label="站内导航">
        <a v-for="section in navigation" :key="section.id" :href="'#' + section.id"
           :aria-current="active === section.id ? 'location' : undefined">{{ section.label }}</a>
      </nav>
      <a v-if="local" class="btn account" href="/">返回首页<ArrowUpRight/></a>
      <a v-else class="btn account" :href="links.usage.url" target="_blank" rel="noopener noreferrer">个人用量<ArrowUpRight/></a>
    </div>
  </header>

  <main class="wrap">
    <section id="start" class="hero" aria-labelledby="welcome">
      <div class="intro">
        <div class="meta">
          <span><svg viewBox="0 0 24 24" fill="currentColor" stroke="none" aria-hidden="true"><path d="M2 2h9v9H2zm11 0h9v9h-9zM2 13h9v9H2zm11 0h9v9h-9z"/></svg>Windows x64</span>
          <button type="button" class="network" :class="network" title="重新检查网关连接" @click="checkHealth" :disabled="network==='checking'">
            <i></i>{{ network === 'online' ? '网关在线' : network === 'checking' ? '检查连接中' : '连接异常，重试' }}
          </button>
        </div>
        <h1 id="welcome">YW Gateway <span>快速接入</span></h1>
        <p>使用管理员发放的密钥和模型名，将 Codex 接入团队网关。</p>
        <div class="actions">
          <a v-if="downloads.length" class="btn primary" href="#downloads"><Download/>选择工具下载</a>
          <a class="btn" :class="{primary:!downloads.length}" href="#tutorial"><BookOpen/>查看教程</a>
        </div>
      </div>
      <div class="art"><img :src="illustration" alt="" fetchpriority="high" width="1536" height="1024"></div>
    </section>

    <div v-if="failed" class="error" role="alert">
      暂时无法读取网关地址和下载列表。请检查内网连接。
      <button @click="load">重新加载</button>
    </div>

    <section v-if="downloads.length && info" id="downloads">
      <div class="heading">
        <h2>工具下载</h2>
        <span class="download-note">按需下载，已安装的工具可跳过</span>
      </div>
      <div class="cards">
        <article v-for="item in downloads" :key="item.file">
          <div class="app">
            <span class="tool-icon" :class="item.icon">
              <svg v-if="item.icon==='codex'" viewBox="0 0 32 32" aria-hidden="true">
                <path fill="white" d="M8.3 25a6.4 6.4 0 0 1-3-12A9.6 9.6 0 0 1 23 9.5a7.8 7.8 0 0 1 0 15.5z"/>
                <path d="m11 13.5 3.5 3-3.5 3m6 0h4" fill="none" stroke="#327cf4" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round"/>
              </svg>
              <ArrowRightLeft v-else-if="item.icon==='switch'"/>
              <Globe v-else-if="item.icon==='proxy'"/>
              <Terminal v-else/>
            </span>
            <div>
              <h3>{{ item.name }}</h3>
              <div class="version">{{ item.version }}<span v-if="item.optional">可选</span></div>
            </div>
          </div>
          <p>{{ item.description }}</p>
          <div class="card-bottom">
            <span>{{ item.format }}<b>·</b>{{ fileSize(info.files[item.file]) }}</span>
            <a class="btn" :href="'/guide/files/'+item.file" download :aria-label="'下载 '+item.name"><Download/>下载</a>
          </div>
        </article>
      </div>
    </section>

    <section id="tutorial">
      <div class="heading">
        <h2>使用教程</h2>
        <GuideCopy v-if="target && !target.local" :value="home" label="复制接入页链接" share/>
      </div>
      <GuideSteps v-if="target" :target="target" :usage-url="info?.usageURL" :has-downloads="!!downloads.length" />
      <p v-else-if="failed">请向管理员领取员工密钥和配置。网关连接恢复后可在此复制配置。</p>
      <p v-else>正在获取网关配置…</p>
    </section>

    <section id="faq" :class="{filtering:keyword}">
      <div class="heading">
        <h2>常见问题</h2>
        <div class="search">
          <Search/>
          <input type="search" v-model="keyword" ref="query" aria-label="搜索常见问题" placeholder="搜索问题或错误码">
          <button v-if="keyword" aria-label="清空搜索" @click="keyword='';query?.focus()"><X/></button>
        </div>
      </div>
      <div class="questions">
        <details v-for="item in filtered" :key="item.q">
          <summary>{{ item.q }}<ChevronDown/></summary>
          <p>{{ item.a }}
            <a v-if="item.link && links[item.link].url" :href="links[item.link].url" target="_blank" rel="noopener noreferrer">{{ links[item.link].title }}<ArrowUpRight/></a>
          </p>
        </details>
        <p v-if="!filtered.length" role="status">未找到相关问题。请试试「密钥」「安装」或「429」。<button @click="keyword=''">显示全部问题</button></p>
      </div>
    </section>
  </main>
  <footer>
    <div class="wrap">
      <span>YW Gateway <b>/</b> 仅限公司内网</span>
      <a :href="home+'team/'" target="_blank" rel="noopener noreferrer">团队工作台<ArrowUpRight/></a>
      <a href="#start">返回顶部<ArrowUp/></a>
    </div>
  </footer>
</template>
