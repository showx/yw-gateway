import { createApp, h } from 'vue'
import { ElConfigProvider } from 'element-plus'
import zhCn from 'element-plus/es/locale/lang/zh-cn'
import 'element-plus/dist/index.css'
import './theme.css'
import TeamPortal from './TeamPortal.vue'

createApp({render: () => h(ElConfigProvider, {locale: zhCn}, () => h(TeamPortal))}).mount('#app')
