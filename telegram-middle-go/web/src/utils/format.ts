// 格式化工具：时间（本地时区）、数字、截断、随机 token。

function pad2(n: number): string {
  return n < 10 ? `0${n}` : String(n)
}

function parseDate(value: string | number | Date | null | undefined): Date | null {
  if (value === null || value === undefined || value === '') return null
  const d = value instanceof Date ? value : new Date(value)
  if (Number.isNaN(d.getTime())) return null
  return d
}

/** 消息日志时间：优先 Telegram 原发送时间 msg_ts_ms，旧数据回落到入库时间 created_at */
export function formatLogTime(
  msgTsMs: number | null | undefined,
  createdAt: string | null | undefined,
  fallback = '—',
): string {
  if (typeof msgTsMs === 'number' && msgTsMs > 0) return formatTime(msgTsMs, fallback)
  return formatTime(createdAt, fallback)
}

/** ISO 时间 → 本地时区 `YYYY-MM-DD HH:mm:ss`；空/非法 → 占位符 */
export function formatTime(value: string | number | Date | null | undefined, fallback = '—'): string {
  const d = parseDate(value)
  if (!d) return fallback
  return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())} ${pad2(d.getHours())}:${pad2(
    d.getMinutes(),
  )}:${pad2(d.getSeconds())}`
}

/** 相对时间：x 秒前 / x 分钟前 / x 小时前 / x 天前；超过 30 天回落到绝对时间 */
export function formatRelative(
  value: string | number | Date | null | undefined,
  now: number = Date.now(),
  fallback = '—',
): string {
  const d = parseDate(value)
  if (!d) return fallback
  const diffSec = Math.floor((now - d.getTime()) / 1000)
  if (diffSec < 0) return formatTime(d)
  if (diffSec < 60) return `${diffSec} 秒前`
  if (diffSec < 3600) return `${Math.floor(diffSec / 60)} 分钟前`
  if (diffSec < 86400) return `${Math.floor(diffSec / 3600)} 小时前`
  if (diffSec < 86400 * 30) return `${Math.floor(diffSec / 86400)} 天前`
  return formatTime(d)
}

/** 截断到 max 个字符（按码点计），超出加省略号 */
export function truncate(text: string | null | undefined, max: number): string {
  if (!text) return ''
  const chars = Array.from(text)
  if (chars.length <= max) return text
  return `${chars.slice(0, max).join('')}…`
}

/** 固定小数位数字；非法值回落 fallback */
export function formatNumber(value: number | null | undefined, digits = 0, fallback = '—'): string {
  if (value === null || value === undefined || Number.isNaN(value)) return fallback
  return value.toFixed(digits)
}

/** 数字千分位 */
export function formatInt(value: number | null | undefined, fallback = '—'): string {
  if (value === null || value === undefined || Number.isNaN(value)) return fallback
  return value.toLocaleString('zh-CN')
}

/** 秒 → 可读时长（用于 remaining） */
export function formatSeconds(totalSec: number): string {
  if (!Number.isFinite(totalSec) || totalSec <= 0) return '0 秒'
  const sec = Math.floor(totalSec)
  if (sec < 60) return `${sec} 秒`
  const min = Math.floor(sec / 60)
  if (min < 60) return `${min} 分 ${sec % 60} 秒`
  const h = Math.floor(min / 60)
  return `${h} 小时 ${min % 60} 分`
}

/**
 * 生成 32 位 hex 随机 token（crypto.getRandomValues，16 字节 → 32 字符）。
 * 仅用于「随机生成」按钮的初值，最终 token 仍由用户确认后提交。
 */
export function randomHexToken(bytes = 16): string {
  const buf = new Uint8Array(bytes)
  if (typeof crypto !== 'undefined' && typeof crypto.getRandomValues === 'function') {
    crypto.getRandomValues(buf)
  } else {
    // 极旧环境兜底（非安全场景，仅避免页面报错）
    for (let i = 0; i < buf.length; i++) buf[i] = Math.floor(Math.random() * 256)
  }
  return Array.from(buf, (b) => b.toString(16).padStart(2, '0')).join('')
}

/** 判断是否合法的十进制整数（可带负号） */
export function isIntString(s: string): boolean {
  return /^-?\d+$/.test(s.trim())
}

/** 把字符串转为数字（BIGINT 在 2^53 内安全；非法返回 NaN） */
export function toNumber(s: string | number | null | undefined): number {
  if (typeof s === 'number') return s
  if (s === null || s === undefined) return NaN
  const t = s.trim()
  if (t === '') return NaN
  return Number(t)
}

/** JSON 美化（非法 JSON 原样返回） */
export function prettyJson(value: unknown): string {
  if (value === null || value === undefined) return ''
  if (typeof value === 'string') {
    const s = value.trim()
    if (s === '') return ''
    try {
      return JSON.stringify(JSON.parse(s), null, 2)
    } catch {
      return value
    }
  }
  try {
    return JSON.stringify(value, null, 2)
  } catch {
    return String(value)
  }
}

/** 解析逗号/换行/空白分隔的 chat_id 列表 → 去重后的整数数组；返回非法项 */
export function parseChatIds(raw: string): { ids: number[]; invalid: string[] } {
  const tokens = raw
    .split(/[\s,，;；]+/)
    .map((t) => t.trim())
    .filter((t) => t !== '')
  const ids: number[] = []
  const invalid: string[] = []
  const seen = new Set<number>()
  for (const t of tokens) {
    if (!/^-?\d+$/.test(t)) {
      invalid.push(t)
      continue
    }
    const n = Number(t)
    if (!Number.isSafeInteger(n)) {
      invalid.push(t)
      continue
    }
    if (!seen.has(n)) {
      seen.add(n)
      ids.push(n)
    }
  }
  return { ids, invalid }
}
