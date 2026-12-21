import { describe, expect, it } from 'vitest'
import { AxiosError, AxiosHeaders, type AxiosResponse } from 'axios'
import { ApiError, cleanParams, extractErrorMessage, toApiError } from '@/api/http'

function makeAxiosError(status: number, data: unknown, code?: string): AxiosError {
  const response = {
    data,
    status,
    statusText: '',
    headers: {},
    config: { headers: new AxiosHeaders() },
  } as AxiosResponse
  return new AxiosError(`Request failed with status code ${status}`, code, undefined, undefined, response)
}

describe('extractErrorMessage', () => {
  it('优先使用后端 message', () => {
    expect(extractErrorMessage(makeAxiosError(400, { error: 'validation', message: '字段非法' }))).toBe('字段非法')
  })

  it('没有 message 时降级为 error 码', () => {
    expect(extractErrorMessage(makeAxiosError(409, { error: 'conflict' }))).toBe('conflict')
  })

  it('响应体是字符串时直接使用', () => {
    expect(extractErrorMessage(makeAxiosError(500, 'boom'))).toBe('boom')
  })

  it('无响应（网络错误）给出可读提示', () => {
    const err = new AxiosError('Network Error', 'ERR_NETWORK')
    expect(extractErrorMessage(err)).toBe('无法连接服务端，请检查网络或代理')
  })

  it('超时给出可读提示', () => {
    const err = new AxiosError('timeout of 30000ms exceeded', 'ECONNABORTED')
    expect(extractErrorMessage(err)).toBe('请求超时，请稍后重试')
  })

  it('有状态码但无 message 时带状态码', () => {
    expect(extractErrorMessage(makeAxiosError(502, undefined))).toBe('请求失败（HTTP 502）')
  })

  it('ApiError 原样返回 message', () => {
    expect(extractErrorMessage(new ApiError('boom', 400, 'validation'))).toBe('boom')
  })

  it('普通 Error 使用其 message，未知值给出兜底', () => {
    expect(extractErrorMessage(new Error('oops'))).toBe('oops')
    expect(extractErrorMessage(42)).toBe('未知错误')
  })
})

describe('toApiError', () => {
  it('携带状态码与后端 error 码', () => {
    const err = toApiError(makeAxiosError(409, { error: 'invalid_state', message: '状态不允许' }))
    expect(err).toBeInstanceOf(ApiError)
    expect(err.status).toBe(409)
    expect(err.code).toBe('invalid_state')
    expect(err.message).toBe('状态不允许')
  })

  it('网络错误 status=0', () => {
    const err = toApiError(new AxiosError('Network Error', 'ERR_NETWORK'))
    expect(err.status).toBe(0)
    expect(err.code).toBe('')
  })

  it('幂等：ApiError 原样返回', () => {
    const original = new ApiError('x', 401, 'unauthorized')
    expect(toApiError(original)).toBe(original)
  })
})

describe('cleanParams', () => {
  it('去掉空串 / null / undefined，保留 0 与 false', () => {
    expect(cleanParams({ a: '', b: null, c: undefined, d: 0, e: false, f: 'x' })).toEqual({
      d: 0,
      e: false,
      f: 'x',
    })
  })

  it('空参数返回空对象', () => {
    expect(cleanParams()).toEqual({})
  })
})
