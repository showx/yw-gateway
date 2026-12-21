import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
export default defineConfig(({mode}) => {
  const portal = ['team', 'usage', 'authorize', 'guide'].includes(mode)
  return {
  root: portal ? mode : '.',
  base: portal ? '/'+mode+'/' : '/',
  publicDir: portal ? false : 'public',
  plugins: [vue()],
  build: { chunkSizeWarningLimit: 850, ...(portal && {outDir:'../dist/'+mode,emptyOutDir:true}) },
  server: {
    host: '127.0.0.1',
    proxy: Object.fromEntries(
      ['/admin/api', '/team/api', '/v1/usage/', '/guide/info', '/guide/files/', '/health']
        .map(path => [path, 'http://127.0.0.1:27831'])
    ),
  },
  }
})
