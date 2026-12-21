// 路由守卫（docs/05 §1、§8）：未登录访问任意页面 → 跳 /login?redirect=...；
// 已登录访问 /login → 跳 redirect 或 /dashboard。
// 刻意导出为普通函数类型（而非 NavigationGuardWithThis），便于单测直接调用。
import type { RouteLocationNormalized, RouteLocationRaw } from 'vue-router'

export interface AuthLike {
  verify(force?: boolean): Promise<boolean>
}

export type GuardResult = RouteLocationRaw | boolean
export type AppGuard = (to: RouteLocationNormalized, from: RouteLocationNormalized) => Promise<GuardResult>

/** 只允许站内路径作为 redirect（防止开放重定向） */
export function sanitizeRedirect(raw: unknown): string {
  if (typeof raw !== 'string') return '/dashboard'
  const value = raw.trim()
  if (!value.startsWith('/') || value.startsWith('//') || value.startsWith('/login')) return '/dashboard'
  return value
}

/** 创建鉴权守卫；依赖注入 auth store，便于单测 */
export function createAuthGuard(auth: AuthLike): AppGuard {
  return async (to: RouteLocationNormalized): Promise<GuardResult> => {
    const isPublic = to.meta.public === true
    if (isPublic) {
      // 已登录再访问登录页 → 直接进后台
      if (to.path === '/login') {
        const ok = await auth.verify()
        if (ok) {
          return sanitizeRedirect(to.query.redirect)
        }
      }
      return true
    }
    const ok = await auth.verify()
    if (!ok) {
      return {
        path: '/login',
        query: to.fullPath && to.fullPath !== '/' ? { redirect: to.fullPath } : undefined,
      }
    }
    return true
  }
}
