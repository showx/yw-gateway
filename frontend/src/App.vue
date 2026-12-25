<script setup lang="ts">
import { computed, onMounted, ref, watch, onBeforeUnmount } from 'vue'
import { Activity, Boxes, ChartNoAxesCombined, ChevronRight, Copy, History, LayoutDashboard, LogOut, Menu, Network, RefreshCw, ScrollText, Settings2, Users, X } from 'lucide-vue-next'
import { ElConfigProvider } from 'element-plus'
import { UsersRound } from 'lucide-vue-next'
import TeamAdmin from './TeamAdmin.vue'
import zhCn from 'element-plus/es/locale/lang/zh-cn'
import { api, clearSession, copy, endpoint, reload, session, settings, type Settings, type Session } from './api'
import Auth from './Auth.vue'
import { teamApi, type TeamSession } from './teamPortal'
import Dashboard from './Dashboard.vue'
import Employees from './Employees.vue'
import EmployeeTraffic from './EmployeeTraffic.vue'
import Routes from './Routes.vue'
import Logs from './Logs.vue'
import SettingsPage from './Settings.vue'
import AuditLog from './AuditLog.vue'
import Attention from './Attention.vue'
import {provideOperations} from './useOperations'

// Returning to the console from the homepage should re-check the session
// before rendering any protected view, including on browser Back/Forward.
session.value = undefined
settings.value = undefined
provideOperations()
const nav = [
  { id: 'dashboard', title: '数据看板', icon: LayoutDashboard, component: Dashboard },
  { id: 'employees', title: '员工管理', icon: Users, component: Employees },
  { id: 'teams', title: '分组与权限', icon: UsersRound, component: TeamAdmin },
  { id: 'traffic', title: '员工流量管理', icon: ChartNoAxesCombined, component: EmployeeTraffic },
  { id: 'channels', title: '上游渠道', icon: Network, component: Routes },
  { id: 'models', title: '模型管理', icon: Boxes, component: Routes },
  { id: 'logs', title: '调用日志', icon: ScrollText, component: Logs },
  { id: 'audit', title: '操作审计', icon: History, component: AuditLog },
  { id: 'settings', title: '系统设置', icon: Settings2, component: SettingsPage },
]
const drawer = ref(false)
const hash = ref(location.hash.slice(1))
const failed = ref(false)
const refreshing = ref(false)
const active = computed(() => nav.find(n => n.id === hash.value.split('?')[0]) ?? nav[0])
const view = ref(0)
const setHash = () => {
  hash.value = location.hash.slice(1)
  view.value++
  drawer.value = false
  window.scrollTo(0,0)
}
watch([active, session], () => {
  document.title = (session.value?.authenticated ? active.value.title : '登录后台') + ' · YW Gateway'
})
let disposed = false
async function initialize() {
  failed.value = false
  try {
    const current = await api<Session>('/session')
    if (disposed) return
    // Both cookies stay confined to their original API paths.
    if (!current.setup && !current.authenticated) {
      const team = await teamApi<TeamSession>('session')
      if (disposed) return
      if (team.authenticated) {
        location.replace('/team/')
        return
      }
    }
    session.value = current
  } catch { failed.value = true }
}
async function loadSettings() {
  try {
    const data = await api<Settings>('/settings')
    if (session.value?.authenticated) settings.value = data
  } catch { /* api reports errors */ }
}
watch(() => session.value?.authenticated, (ok) => { if (ok) loadSettings() })
async function refresh() {
  if (refreshing.value) return
  refreshing.value = true
  reload.value++
  await loadSettings()
  window.setTimeout(() => refreshing.value = false, 450)
}
async function logout() {
  try { await api('/logout', 'POST'); clearSession(); drawer.value = false; location.hash = '' } catch { /* api reports errors */ }
}
onMounted(() => { initialize(); window.addEventListener('hashchange', setHash) })
onBeforeUnmount(() => { disposed = true; window.removeEventListener('hashchange', setHash) })
</script>
<template>
  <ElConfigProvider :locale="zhCn">
    <div v-if="!session" class="full-center">
      <p>{{ failed ? '无法连接管理服务，请检查网络和网关运行状态。' : '正在连接网关…' }}</p>
      <button v-if="failed" class="btn" @click="initialize"><RefreshCw />重新连接</button>
    </div>
    <Auth v-else-if="!session.authenticated" />
    <div v-else class="shell">
      <button class="scrim" v-if="drawer" aria-label="关闭菜单" @click="drawer = false"></button>
      <aside class="sidebar" :class="{ open:drawer }">
        <div class="brand"><img src="/mark.svg" alt="" />YW Gateway <button class="mobile icon-btn" aria-label="关闭导航" @click="drawer=false"><X/></button></div>
        <nav>
          <template v-for="item in nav" :key="item.id">
            <div class="nav-label" v-if="item.id === 'dashboard'">控制台</div>
            <div class="nav-label" v-if="item.id === 'channels'">网关配置</div>
            <div class="nav-label" v-if="item.id === 'logs'">运维</div>
            <a :href="'#'+item.id" :class="{selected:active.id===item.id}" :aria-current="active.id===item.id?'page':undefined" @click="drawer=false">
              <component :is="item.icon" />{{ item.title }}
            </a>
          </template>
        </nav>
        <div class="profile">
          <span class="avatar">A</span>
          <div><strong>admin</strong><small>超级管理员</small></div>
          <button class="icon-btn" title="退出登录" aria-label="退出登录" @click="logout"><LogOut/></button>
        </div>
      </aside>
      <div class="workspace">
        <header class="topbar">
          <button class="mobile icon-btn" aria-label="打开导航" @click="drawer=true"><Menu/></button>
          <span class="desktop">工作台</span><ChevronRight class="desktop" :size="14"/><strong>{{ active.title }}</strong>
          <div class="toolbar">
            <a class="link" href="/">返回首页</a>
            <button class="btn small desktop" v-if="endpoint()" :title="endpoint()" @click="copy(endpoint())">
              <Activity/>复制{{ settings?.lan_enabled && settings?.lan_base ? '局域网' : '本机' }} API 地址<Copy/>
            </button>
            <Attention/>
            <button class="icon-btn" title="刷新当前页面数据" aria-label="刷新当前页面数据" @click="refresh"><RefreshCw :class="{spin:refreshing}" /></button>
          </div>
        </header>
        <main><component :is="active.component" :key="view" :section="active.id" /></main>
      </div>
    </div>
  </ElConfigProvider>
</template>
