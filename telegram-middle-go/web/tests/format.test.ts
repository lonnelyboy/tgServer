import { describe, expect, it } from 'vitest'
import {
  formatInt,
  formatLogTime,
  formatSeconds,
  formatTime,
  isIntString,
  parseChatIds,
  prettyJson,
  randomHexToken,
  toNumber,
  truncate,
} from '@/utils/format'

describe('formatTime', () => {
  it('格式化 ISO 时间为本地时间', () => {
    const d = new Date(2026, 0, 2, 3, 4, 5)
    expect(formatTime(d.toISOString())).toBe('2026-01-02 03:04:05')
  })

  it('空值和非法值返回占位符', () => {
    expect(formatTime(null)).toBe('—')
    expect(formatTime('')).toBe('—')
    expect(formatTime('not-a-time')).toBe('—')
  })

  it('支持自定义占位符', () => {
    expect(formatTime(undefined, 'n/a')).toBe('n/a')
  })
})

describe('formatLogTime', () => {
  it('优先使用消息发送时间', () => {
    const d = new Date(2026, 0, 2, 3, 4, 5)
    expect(formatLogTime(d.getTime(), '2026-01-05T12:00:00.000Z')).toBe('2026-01-02 03:04:05')
  })

  it('旧日志没有发送时间时回落入库时间', () => {
    const d = new Date(2026, 0, 5, 12, 0, 0)
    expect(formatLogTime(0, d.toISOString())).toBe(formatTime(d.toISOString()))
  })
})

describe('truncate', () => {
  it('短文本原样返回', () => {
    expect(truncate('hello', 10)).toBe('hello')
  })

  it('超长文本按码点截断并加省略号', () => {
    expect(truncate('abcdef', 3)).toBe('abc…')
  })

  it('按码点而非 UTF-16 单元计数（emoji 不截断成半个）', () => {
    expect(truncate('😀😀😀', 2)).toBe('😀😀…')
  })

  it('空值返回空串', () => {
    expect(truncate(null, 5)).toBe('')
  })
})

describe('数字格式化', () => {
  it('formatInt 千分位', () => {
    expect(formatInt(1234567)).toBe('1,234,567')
    expect(formatInt(null)).toBe('—')
  })

  it('toNumber 处理空串与非法值', () => {
    expect(toNumber('42')).toBe(42)
    expect(toNumber(7)).toBe(7)
    expect(Number.isNaN(toNumber(''))).toBe(true)
    expect(Number.isNaN(toNumber(null))).toBe(true)
  })

  it('formatSeconds', () => {
    expect(formatSeconds(0)).toBe('0 秒')
    expect(formatSeconds(59)).toBe('59 秒')
    expect(formatSeconds(61)).toBe('1 分 1 秒')
    expect(formatSeconds(3661)).toBe('1 小时 1 分')
  })
})

describe('isIntString', () => {
  it('识别整数', () => {
    expect(isIntString('123')).toBe(true)
    expect(isIntString('-100123')).toBe(true)
    expect(isIntString('1.5')).toBe(false)
    expect(isIntString('abc')).toBe(false)
  })
})

describe('prettyJson', () => {
  it('对象美化输出', () => {
    expect(prettyJson({ a: 1 })).toBe('{\n  "a": 1\n}')
  })

  it('JSON 字符串先解析再美化', () => {
    expect(prettyJson('{"a":1}')).toBe('{\n  "a": 1\n}')
  })

  it('非 JSON 字符串原样返回', () => {
    expect(prettyJson('plain text')).toBe('plain text')
  })

  it('null / undefined 返回空串', () => {
    expect(prettyJson(null)).toBe('')
    expect(prettyJson(undefined)).toBe('')
  })
})

describe('randomHexToken', () => {
  it('默认生成 32 位 hex', () => {
    const token = randomHexToken()
    expect(token).toMatch(/^[0-9a-f]{32}$/)
  })

  it('指定字节数', () => {
    expect(randomHexToken(8)).toMatch(/^[0-9a-f]{16}$/)
  })

  it('两次生成不相同', () => {
    expect(randomHexToken()).not.toBe(randomHexToken())
  })
})

describe('parseChatIds', () => {
  it('支持逗号 / 换行 / 中文逗号 / 分号分隔', () => {
    const { ids, invalid } = parseChatIds('-1001, -1002\n-1003，-1004；-1005')
    expect(ids).toEqual([-1001, -1002, -1003, -1004, -1005])
    expect(invalid).toEqual([])
  })

  it('去重并保留首次出现顺序', () => {
    const { ids } = parseChatIds('1 2 1 3')
    expect(ids).toEqual([1, 2, 3])
  })

  it('非法项单独返回', () => {
    const { ids, invalid } = parseChatIds('123 abc 4.5 99999999999999999999')
    expect(ids).toEqual([123])
    expect(invalid).toEqual(['abc', '4.5', '99999999999999999999'])
  })

  it('空输入返回空数组', () => {
    expect(parseChatIds('   ')).toEqual({ ids: [], invalid: [] })
  })
})
