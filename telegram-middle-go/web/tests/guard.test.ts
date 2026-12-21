import { describe, expect, it, vi } from 'vitest'
import { createAuthGuard, sanitizeRedirect, type AuthLike } from '@/router/guard'
import type { RouteLocationNormalized } from 'vue-router'

function route(partial: Partial<RouteLocationNormalized> & { path: string }): RouteLocationNormalized {
  return {
    name: undefined,
    params: {},
    query: {},
    hash: '',
    fullPath: partial.path,
    matched: [],
    meta: {},
    redirectedFrom: undefined,
    ...partial,
  } as RouteLocationNormalized
}

function authOf(result: boolean): AuthLike & { verify: ReturnType<typeof vi.fn> } {
  return { verify: vi.fn().mockResolvedValue(result) }
}

describe('sanitizeRedirect', () => {
  it('接受站内路径', () => {
    expect(sanitizeRedirect('/logs?chat_id=1')).toBe('/logs?chat_id=1')
  })

  it('拒绝外部 / 协议相对 / 登录页 / 非字符串', () => {
    expect(sanitizeRedirect('https://evil.example')).toBe('/dashboard')
    expect(sanitizeRedirect('//evil.example')).toBe('/dashboard')
    expect(sanitizeRedirect('/login?redirect=/x')).toBe('/dashboard')
    expect(sanitizeRedirect(undefined)).toBe('/dashboard')
    expect(sanitizeRedirect(['/a', '/b'])).toBe('/dashboard')
  })
})

describe('createAuthGuard', () => {
  it('未登录访问受保护页面 → /login?redirect=当前路径', async () => {
    const auth = authOf(false)
    const guard = createAuthGuard(auth)
    const result = await guard(route({ path: '/accounts', fullPath: '/accounts?q=1' }), route({ path: '/' }))
    expect(auth.verify).toHaveBeenCalledTimes(1)
    expect(result).toEqual({ path: '/login', query: { redirect: '/accounts?q=1' } })
  })

  it('已登录访问受保护页面 → 放行', async () => {
    const guard = createAuthGuard(authOf(true))
    await expect(guard(route({ path: '/dashboard' }), route({ path: '/' }))).resolves.toBe(true)
  })

  it('未登录访问 /login → 放行（只探测一次登录态）', async () => {
    const auth = authOf(false)
    const guard = createAuthGuard(auth)
    const result = await guard(route({ path: '/login', meta: { public: true } }), route({ path: '/' }))
    expect(result).toBe(true)
    expect(auth.verify).toHaveBeenCalledTimes(1)
  })

  it('已登录访问 /login → 跳 redirect 或 /dashboard', async () => {
    const guard = createAuthGuard(authOf(true))
    const withRedirect = await guard(
      route({ path: '/login', meta: { public: true }, query: { redirect: '/logs' } }),
      route({ path: '/' }),
    )
    expect(withRedirect).toBe('/logs')

    const withoutRedirect = await guard(
      route({ path: '/login', meta: { public: true } }),
      route({ path: '/' }),
    )
    expect(withoutRedirect).toBe('/dashboard')
  })

  it('未登录访问 /login → 停留在登录页', async () => {
    const guard = createAuthGuard(authOf(false))
    const result = await guard(route({ path: '/login', meta: { public: true } }), route({ path: '/' }))
    expect(result).toBe(true)
  })

  it('根路径未登录时不带空 redirect 参数', async () => {
    const guard = createAuthGuard(authOf(false))
    const result = await guard(route({ path: '/', fullPath: '/' }), route({ path: '/' }))
    expect(result).toEqual({ path: '/login', query: undefined })
  })
})
