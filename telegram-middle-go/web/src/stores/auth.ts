// 鉴权状态（docs/05 §4）：me() 判断登录（GET /v1/admin/me），login(token)，logout()。
// cookie 会话由浏览器/服务端管理，前端不存 token。
import { defineStore } from 'pinia'
import { ref } from 'vue'
import * as adminApi from '@/api/admin'
import type { MeResponse } from '@/types/admin'

export const useAuthStore = defineStore('auth', () => {
  /** 已登录用户信息；null 表示未登录 */
  const me = ref<MeResponse | null>(null)
  /** 是否已成功探测过一次 /admin/me（避免守卫重复请求） */
  const checked = ref(false)
  /** 是否正在探测（并发去重） */
  let pending: Promise<boolean> | null = null

  /** 探测当前登录态：GET /v1/admin/me。200 → true；其它 → false（网络错误也视为未登录） */
  async function fetchMe(): Promise<boolean> {
    try {
      const res = await adminApi.getMe()
      if (res && res.ok) {
        me.value = res
        checked.value = true
        return true
      }
    } catch {
      // 401 或网络错误：视为未登录
    }
    me.value = null
    checked.value = true
    return false
  }

  /** 带并发去重的 me()；force=true 时强制重新请求 */
  function verify(force = false): Promise<boolean> {
    if (!force && checked.value) return Promise.resolve(me.value !== null)
    if (!pending) {
      pending = fetchMe().finally(() => {
        pending = null
      })
    }
    return pending
  }

  /** 登录成功后拉取一次 me（服务端已 Set-Cookie） */
  async function login(token: string): Promise<void> {
    await adminApi.login({ token })
    await fetchMe()
  }

  /** 退出：POST /admin/logout 清 cookie；无论成功与否都清本地状态 */
  async function logout(): Promise<void> {
    try {
      await adminApi.logout()
    } catch {
      // 忽略退出接口错误（会话已失效等）
    }
    me.value = null
    checked.value = true
  }

  /** 401 时强制清空本地登录态（cookie 过期） */
  function clear(): void {
    me.value = null
    checked.value = false
  }

  return { me, checked, verify, login, logout, clear, fetchMe }
})
