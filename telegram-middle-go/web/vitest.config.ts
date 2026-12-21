import { fileURLToPath, URL } from 'node:url'
import { defineConfig } from 'vitest/config'
import vue from '@vitejs/plugin-vue'

export default defineConfig({
  plugins: [vue()],
  resolve: {
    alias: {
      '@': fileURLToPath(new URL('./src', import.meta.url)),
    },
  },
  test: {
    environment: 'jsdom',
    include: ['tests/**/*.test.ts'],
    clearMocks: true,
    // element-plus 需要经 Vite 转换（其 style/css 入口会 import .css，Node 原生 ESM 无法直接加载）
    server: {
      deps: {
        inline: ['element-plus'],
      },
    },
  },
})
