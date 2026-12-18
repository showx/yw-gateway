import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
export default defineConfig({
  plugins: [vue()],
  build: { chunkSizeWarningLimit: 850 },
  server: {
    host: '127.0.0.1',
    proxy: { '/admin/api': 'http://127.0.0.1:27831' },
  },
})
