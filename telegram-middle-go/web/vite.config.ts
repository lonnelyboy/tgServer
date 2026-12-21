import { fileURLToPath, URL } from 'node:url'
import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import AutoImport from 'unplugin-auto-import/vite'
import Components from 'unplugin-vue-components/vite'
import { ElementPlusResolver } from 'unplugin-vue-components/resolvers'

// 管理后台前端（docs/05 §4/§6）：
// - base '/admin/'：Go 侧把 internal/web/dist 挂在 /admin/ 下
// - 构建产物输出到 ../internal/web/dist（Go embed.FS 内嵌）
// - dev 时 /v1 代理到本机 api（含 WS）
export default defineConfig({
  base: '/admin/',
  plugins: [
    vue(),
    AutoImport({
      imports: ['vue', 'vue-router', 'pinia'],
      resolvers: [ElementPlusResolver()],
      dts: 'src/auto-imports.d.ts',
    }),
    Components({
      resolvers: [ElementPlusResolver()],
      dts: 'src/components.d.ts',
    }),
  ],
  resolve: {
    alias: {
      '@': fileURLToPath(new URL('./src', import.meta.url)),
    },
  },
  server: {
    port: 5173,
    proxy: {
      '/v1': {
        target: 'http://127.0.0.1:8080',
        ws: true,
      },
    },
  },
  build: {
    outDir: '../internal/web/dist',
    // outDir 在项目根之外，Vite 默认不清理；这里显式开启并允许清空（docs/05 §6）
    emptyOutDir: true,
    chunkSizeWarningLimit: 1200,
  },
})
