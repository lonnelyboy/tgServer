// 轮询 composable（docs/05 §4 约定）：
//   - 只在 document.visibilityState === 'visible' 时发请求（页面隐藏时跳过，重新可见时立即补一次）
//   - 组件卸载 / scope 销毁时自动清理定时器与事件监听
//   - 防重入：上一次请求未结束时跳过本轮
import { onScopeDispose, ref, type Ref } from 'vue'

export interface PollingHandle {
  /** 是否正在轮询 */
  active: Ref<boolean>
  /** 立即执行一次（不改变轮询状态） */
  runNow: () => Promise<void>
  start: () => void
  stop: () => void
}

export function usePolling(fn: () => Promise<unknown> | unknown, intervalMs: number, immediate = true): PollingHandle {
  const active = ref(false)
  let timer: ReturnType<typeof setInterval> | null = null
  let running = false
  let disposed = false

  const isVisible = (): boolean => {
    if (typeof document === 'undefined') return true
    return document.visibilityState !== 'hidden'
  }

  async function tick(): Promise<void> {
    if (disposed || running) return
    if (!isVisible()) return
    running = true
    try {
      await fn()
    } catch {
      // 错误提示由请求层统一处理；轮询继续
    } finally {
      running = false
    }
  }

  async function runNow(): Promise<void> {
    await tick()
  }

  function onVisibility(): void {
    if (active.value && isVisible()) {
      void tick()
    }
  }

  function start(): void {
    if (disposed || timer !== null) return
    active.value = true
    document.addEventListener('visibilitychange', onVisibility)
    if (immediate) {
      void tick()
    }
    timer = setInterval(() => {
      void tick()
    }, intervalMs)
  }

  function stop(): void {
    active.value = false
    if (timer !== null) {
      clearInterval(timer)
      timer = null
    }
    if (typeof document !== 'undefined') {
      document.removeEventListener('visibilitychange', onVisibility)
    }
  }

  onScopeDispose(() => {
    disposed = true
    stop()
  })

  return { active, runNow, start, stop }
}
