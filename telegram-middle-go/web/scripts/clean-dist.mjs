// 构建前清理 ../internal/web/dist（Vite 在 outDir 位于项目根之外时会跳过 emptyOutDir，
// 所以这里显式删除，避免上一次构建的旧 hash 资源残留）。
import { rm } from 'node:fs/promises'
import { fileURLToPath } from 'node:url'
import { dirname, resolve } from 'node:path'

const here = dirname(fileURLToPath(import.meta.url))
const distDir = resolve(here, '../../internal/web/dist')

try {
  await rm(distDir, { recursive: true, force: true })
  console.log(`[clean-dist] removed ${distDir}`)
} catch (err) {
  console.error(`[clean-dist] failed to remove ${distDir}:`, err)
  process.exitCode = 1
}
