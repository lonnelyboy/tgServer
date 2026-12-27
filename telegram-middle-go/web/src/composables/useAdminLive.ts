// 管理端实时推送：连接 /v1/admin/ws（cookie 同源自动带上），收到 invalidate 回调。
import { onScopeDispose, ref, type Ref } from 'vue'

export interface AdminLiveEvent {
  type: string
  kind?: string
  chat_id?: number
  message?: {
    chat_id: number
    chat_title?: string
    msg_id: number
    user_id: number
    account_id: string
    sender_name: string
    sender_username: string
    sender_kind?: string
    from_bot?: boolean
    msg_type: string
    text: string
    reply_to_msg_id: number
    reply_to_text: string
    media_keys: string[]
    keyboard?: string[]
    keyboard_buttons?: Array<{ text: string; type?: string }>
    related_msg_ids?: number[]
    msg_ts_ms: number
    received_at_ms: number
  }
}

export interface AdminLiveHandle {
  connected: Ref<boolean>
  start: () => void
  stop: () => void
}

export function useAdminLive(
  onEvent: (ev: AdminLiveEvent) => void,
  options?: { reconnectMinMs?: number; reconnectMaxMs?: number },
): AdminLiveHandle {
  const connected = ref(false)
  const reconnectMinMs = options?.reconnectMinMs ?? 1000
  const reconnectMaxMs = options?.reconnectMaxMs ?? 15_000

  let socket: WebSocket | null = null
  let stopped = false
  let disposed = false
  let reconnectDelay = reconnectMinMs
  let reconnectTimer: ReturnType<typeof setTimeout> | null = null

  function clearReconnect(): void {
    if (reconnectTimer !== null) {
      clearTimeout(reconnectTimer)
      reconnectTimer = null
    }
  }

  function wsUrl(): string {
    const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:'
    return `${proto}//${window.location.host}/v1/admin/ws`
  }

  function scheduleReconnect(): void {
    if (stopped || disposed || reconnectTimer !== null) return
    const delay = reconnectDelay
    reconnectDelay = Math.min(reconnectDelay * 2, reconnectMaxMs)
    reconnectTimer = setTimeout(() => {
      reconnectTimer = null
      connect()
    }, delay)
  }

  function connect(): void {
    if (stopped || disposed) return
    clearReconnect()
    if (socket) {
      socket.onopen = null
      socket.onmessage = null
      socket.onclose = null
      socket.onerror = null
      socket.close()
      socket = null
    }
    const ws = new WebSocket(wsUrl())
    socket = ws
    ws.onopen = () => {
      if (socket !== ws) return
      connected.value = true
      reconnectDelay = reconnectMinMs
    }
    ws.onmessage = (msg) => {
      if (socket !== ws) return
      try {
        const data = JSON.parse(String(msg.data)) as AdminLiveEvent
        if (data && typeof data.type === 'string') {
          onEvent(data)
        }
      } catch {
        // ignore malformed
      }
    }
    ws.onclose = () => {
      if (socket !== ws) return
      connected.value = false
      socket = null
      scheduleReconnect()
    }
    ws.onerror = () => {
      // onclose 会跟进
    }
  }

  function start(): void {
    if (disposed) return
    stopped = false
    connect()
  }

  function stop(): void {
    stopped = true
    clearReconnect()
    connected.value = false
    if (socket) {
      socket.onopen = null
      socket.onmessage = null
      socket.onclose = null
      socket.onerror = null
      socket.close()
      socket = null
    }
  }

  onScopeDispose(() => {
    disposed = true
    stop()
  })

  return { connected, start, stop }
}
