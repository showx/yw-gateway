<script setup lang="ts">
import { defineAsyncComponent, onBeforeUnmount, ref } from 'vue'
import { ArrowRight, BookOpen, PanelsTopLeft } from 'lucide-vue-next'
import illustration from './guide-hub.webp'

// Existing bookmarks point at /#dashboard, /#employees, etc. Only mount the
// console and its session checks when a console route has been selected.
const Console = defineAsyncComponent(() => import('./App.vue'))
const consoleOpen = ref(!!location.hash)
function navigate() {
  consoleOpen.value = !!location.hash
  if (!consoleOpen.value) document.title = 'YW Gateway · 团队模型网关'
}
window.addEventListener('hashchange', navigate)
onBeforeUnmount(() => window.removeEventListener('hashchange', navigate))
</script>

<template>
  <Suspense v-if="consoleOpen">
    <Console/>
    <template #fallback><div class="full-center">正在进入后台…</div></template>
  </Suspense>
  <main v-else class="gateway-home">
    <div class="entrance">
      <div class="art">
        <img :src="illustration" alt="" width="1536" height="1024" fetchpriority="high" />
      </div>
      <h1>YW Gateway</h1>
      <p>团队模型网关</p>
      <nav aria-label="选择入口">
        <a class="docs" href="/guide/">
          <span class="symbol"><BookOpen/></span>
          <div><strong>进入文档说明</strong><small>工具下载、接入教程与常见问题</small></div>
          <ArrowRight class="arrow"/>
        </a>
        <a class="admin" href="#dashboard">
          <span class="symbol"><PanelsTopLeft/></span>
          <div><strong>进入后台</strong><small>管理员工、模型与用量</small></div>
          <ArrowRight class="arrow"/>
        </a>
      </nav>
    </div>
  </main>
</template>

<style scoped>
.gateway-home {
  position:relative;
  isolation:isolate;
  display:grid;
  place-items:center;
  min-height:100dvh;
  max-width:none;
  text-align:center;
  padding:40px 24px 9vh;
  color:#14362f;
  background:radial-gradient(ellipse at 50% 36%,#d9f6e9 0%,#effaf6 42%,#f8fbfa 78%);
}
.gateway-home::before {
  content:'';
  position:absolute;
  inset:0;
  z-index:-1;
  background:radial-gradient(#13886026 .9px,transparent 1.2px) center / 18px 18px;
  mask-image:radial-gradient(ellipse at 50% 28%,black 10%,transparent 68%);
}
.entrance { width:min(100%,820px) }
.art { width:min(375px,70vw,54vh); margin:auto; position:relative }
.art::before {
  position:absolute;
  content:'';
  background:radial-gradient(ellipse,#097a512e,transparent 70%);
  inset:85% 19% -4%;
  filter:blur(6px)
}
.art img { display:block; position:relative; width:100%; height:auto; filter:drop-shadow(0 14px 13px #17624112) }
h1 { font-size:clamp(40px,5vw,56px); font-weight:750; letter-spacing:-2px; line-height:1.2; margin:20px 0 9px }
p { font-size:17px; letter-spacing:4px; color:#54736a }
nav { display:grid; grid-template-columns:1fr 1fr; gap:22px; margin-top:clamp(32px,6vh,54px) }
a {
  display:flex;
  align-items:center;
  gap:19px;
  text-align:left;
  padding:30px 28px;
  border-radius:20px;
  background:white;
  border:1px solid #dbe8e3;
  box-shadow:0 5px 16px #153d3007,0 2px 4px #153d3004;
  transition:transform .2s,box-shadow .2s,border-color .2s;
}
.docs {
  background:linear-gradient(110deg,#078569,#00765f);
  color:white;
  border-color:#047961;
  box-shadow:0 8px 22px #006e4f1c;
}
.symbol { width:56px; height:56px; flex:none; display:grid; place-items:center; border-radius:16px; background:#e6f6f0; color:#03775f }
.docs .symbol { color:white; background:#ffffff23; box-shadow:inset 0 0 0 1px #ffffff2b }
.symbol svg { width:28px; height:28px; stroke-width:1.75 }
.arrow { margin-left:auto; width:22px; height:22px }
strong { font-size:22px; font-weight:650 }
small { color:#61766e; font-size:14px; margin-top:5px }
.docs small { color:#ddfaf0 }
a:hover { border-color:#72b6a0; box-shadow:0 12px 28px #15433417 }
@media (prefers-reduced-motion:no-preference) {
  a:hover { transform:translateY(-3px) }
}
@media (max-width:840px) {
  nav { gap:14px }
  a { gap:14px; padding:24px 19px }
  .symbol { width:46px; height:46px; border-radius:13px }
  strong { font-size:20px }
  small { font-size:13px }
}
@media (max-width:720px) {
  .entrance { max-width:400px }
  nav { grid-template-columns:100% }
  .gateway-home { padding-inline:18px }
  .art { width:min(72vw,285px) }
  a { padding:21px 20px; border-radius:16px }
  h1 { margin-top:18px }
  p { font-size:15px }
}
@media (max-width:380px) {
  a { padding:19px 14px; gap:10px }
  small { font-size:12px }
  .arrow { width:18px }
}
</style>
