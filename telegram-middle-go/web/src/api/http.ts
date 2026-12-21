// axios 实例 + 拦截器（docs/05 §1、§5.2、§7）：
//   - baseURL '/v1'、withCredentials（cookie 会话）
//   - 默认带 X-Requested-With: XMLHttpRequest（cookie 鉴权的写请求 CSRF 校验要求）
//   - 错误响应 {error, message} → 统一提取；401 → 跳转登录（由注册的 handler 执行，避免循环依赖）
//   - 统一 ElMessage.error（可通过请求配置 silent: true 关闭）
import axios, { AxiosError, AxiosHeaders, type AxiosRequestConfig, type InternalAxiosRequestConfig } from 'axios'
import { ElMessage } from 'element-plus'
import 'element-plus/es/components/message/style/css'

export interface ApiErrorPayload {
  error?: string
  message?: string
}

/** 统一错误对象：携带 HTTP 状态码与后端 error 码 */
export class ApiError extends Error {
  readonly status: number
  readonly code: string

  constructor(message: string, status: number, code: string) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.code = code
  }
}

declare module 'axios' {
  export interface AxiosRequestConfig {
    /** 不弹出错误提示（由调用方自行处理） */
    silent?: boolean
    /** 401 时不触发全局跳转登录（用于 /admin/me、/admin/login 等） */
    skipUnauthorizedHandler?: boolean
  }
}

type UnauthorizedHandler = () => void

let unauthorizedHandler: UnauthorizedHandler | null = null

/** 注册 401 处理器（路由跳转 /login），由 main.ts 在装配 router 后调用 */
export function setUnauthorizedHandler(handler: UnauthorizedHandler | null): void {
  unauthorizedHandler = handler
}

/**
 * 从任意错误中提取可读信息：优先后端 {error, message}，其次 axios 自带 message。
 */
export function extractErrorMessage(err: unknown): string {
  if (err instanceof ApiError) return err.message
  if (axios.isAxiosError(err)) {
    const data = err.response?.data as ApiErrorPayload | string | undefined
    if (data && typeof data === 'object') {
      if (typeof data.message === 'string' && data.message.trim() !== '') return data.message
      if (typeof data.error === 'string' && data.error.trim() !== '') return data.error
    }
    if (typeof data === 'string' && data.trim() !== '') return data
    if (err.code === 'ECONNABORTED') return '请求超时，请稍后重试'
    if (!err.response) return '无法连接服务端，请检查网络或代理'
    return `请求失败（HTTP ${err.response.status}）`
  }
  if (err instanceof Error && err.message) return err.message
  return '未知错误'
}

/** 把 axios 原始错误规整为 ApiError（供页面 catch 使用） */
export function toApiError(err: unknown): ApiError {
  if (err instanceof ApiError) return err
  const status = axios.isAxiosError(err) ? (err.response?.status ?? 0) : 0
  const data = axios.isAxiosError(err) ? (err.response?.data as ApiErrorPayload | undefined) : undefined
  const code = data && typeof data === 'object' && typeof data.error === 'string' ? data.error : ''
  return new ApiError(extractErrorMessage(err), status, code)
}

/** 去掉 query 中的空串 / null / undefined，避免后端把 "" 当作过滤条件或报非法值 */
export function cleanParams(params?: Record<string, unknown>): Record<string, unknown> {
  const out: Record<string, unknown> = {}
  if (!params) return out
  for (const [k, v] of Object.entries(params)) {
    if (v === undefined || v === null || v === '') continue
    out[k] = v
  }
  return out
}

/** 创建 axios 实例（独立导出便于单测注入 adapter） */
export function createHttpClient() {
  const client = axios.create({
    baseURL: '/v1',
    withCredentials: true,
    timeout: 30000,
    headers: {
      'X-Requested-With': 'XMLHttpRequest',
    },
  })

  // 每个请求都确保带上 X-Requested-With（防止实例默认头被覆盖）
  client.interceptors.request.use((config: InternalAxiosRequestConfig) => {
    const headers = AxiosHeaders.from(config.headers)
    headers.set('X-Requested-With', 'XMLHttpRequest')
    config.headers = headers
    return config
  })

  // 成功时直接返回响应体
  client.interceptors.response.use(
    (response) => response.data,
    (error: AxiosError<ApiErrorPayload>) => {
      const apiError = toApiError(error)
      const config = error.config as AxiosRequestConfig | undefined
      if (apiError.status === 401 && !config?.skipUnauthorizedHandler) {
        unauthorizedHandler?.()
      }
      if (!config?.silent) {
        ElMessage.error(apiError.message)
      }
      return Promise.reject(apiError)
    },
  )

  return client
}

export const http = createHttpClient()

/** 类型化请求助手：T 为响应体类型（拦截器已解包 data，故此处断言） */
export function request<T>(config: AxiosRequestConfig): Promise<T> {
  return http.request(config) as unknown as Promise<T>
}

export function get<T>(url: string, params?: Record<string, unknown>, config?: AxiosRequestConfig): Promise<T> {
  return request<T>({
    ...config,
    method: 'GET',
    url,
    params: cleanParams(params),
  })
}

export function post<T>(url: string, data?: unknown, config?: AxiosRequestConfig): Promise<T> {
  return request<T>({ ...config, method: 'POST', url, data })
}

export function put<T>(url: string, data?: unknown, config?: AxiosRequestConfig): Promise<T> {
  return request<T>({ ...config, method: 'PUT', url, data })
}

export function patch<T>(url: string, data?: unknown, config?: AxiosRequestConfig): Promise<T> {
  return request<T>({ ...config, method: 'PATCH', url, data })
}

export function del<T>(url: string, params?: Record<string, unknown>, config?: AxiosRequestConfig): Promise<T> {
  return request<T>({ ...config, method: 'DELETE', url, params: cleanParams(params) })
}
