// 剪贴板：优先 navigator.clipboard（需要安全上下文），否则回退到隐藏 textarea + execCommand。
export async function copyText(text: string): Promise<boolean> {
  if (!text) return false
  const nav = typeof navigator !== 'undefined' ? navigator : undefined
  if (nav?.clipboard?.writeText) {
    try {
      await nav.clipboard.writeText(text)
      return true
    } catch {
      // 降级到 execCommand
    }
  }
  try {
    const el = document.createElement('textarea')
    el.value = text
    el.setAttribute('readonly', 'readonly')
    el.style.position = 'fixed'
    el.style.top = '-1000px'
    el.style.opacity = '0'
    document.body.appendChild(el)
    el.select()
    const ok = document.execCommand('copy')
    document.body.removeChild(el)
    return ok
  } catch {
    return false
  }
}
