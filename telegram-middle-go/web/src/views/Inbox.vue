<script setup lang="ts">
// 实时消息页：入站消息和处理回复立刻出现，并显示 Telegram 发送时间戳。
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ElMessage, ElMessageBox } from 'element-plus'
import * as adminApi from '@/api/admin'
import type { LiveMessage, LogRow } from '@/types/admin'
import { formatLogTime, formatTime } from '@/utils/format'
import { usePolling } from '@/composables/usePolling'
import { useAdminLive, type AdminLiveEvent } from '@/composables/useAdminLive'
import PageHeader from '@/components/PageHeader.vue'

interface ChatItem {
  chat_id: number
  title: string
}

interface FeedItem {
  key: string
  chat_id: number
  account_id: string
  title: string
  msg_id: number
  sender: string
  sender_kind: string
  from_bot: boolean
  text: string
  msg_ts_ms: number
  received_at_ms: number
  media_keys: string[]
  keyboard: string[]
  keyboard_buttons: Array<{ text: string; type: string }>
  related_msg_ids: number[]
  reply_to_msg_id: number
  reply_to_text: string
  judge_reason: string
  judge_command: string
  judge_status: string
}

const route = useRoute()
const router = useRouter()

const kInboxChat = 'opsbot.inbox.chat'

const chats = ref<ChatItem[]>([])
const selectedChatId = ref<number | null>(null)
const liveItems = ref<LiveMessage[]>([])
const logItems = ref<LogRow[]>([])
const loading = ref(false)
const lastUpdated = ref<Date | null>(null)
const listEl = ref<HTMLElement | null>(null)
const chatsEl = ref<HTMLElement | null>(null)
const stickToTop = ref(true)
const clickingKey = ref('')
let feedSeq = 0

const chatTitle = computed(() => {
  const map = new Map<number, string>()
  for (const chat of chats.value) map.set(chat.chat_id, chat.title)
  return map
})

function mergedAwayKeys(rows: LiveMessage[]): Set<string> {
  const hide = new Set<string>()
  for (const row of rows) {
    const ids = row.related_msg_ids ?? []
    if (ids.length < 2) continue
    for (const id of ids) {
      if (id !== row.msg_id) hide.add(`${row.chat_id}:${id}`)
    }
  }
  return hide
}

function judgeOf(chatId: number, msgId: number): { reason: string; command: string; status: string } {
  const rows = logItems.value
    .filter((row) => row.chat_id === chatId && row.anchor_msg_id === msgId)
    .sort((a, b) => a.id - b.id)
  const reasons: string[] = []
  let command = ''
  let status = ''
  for (const row of rows) {
    if (row.reason && !reasons.includes(row.reason)) reasons.push(row.reason)
    if (row.command_sent) command = row.command_sent
    if (row.status) status = row.status
  }
  return { reason: reasons.join(' → '), command, status }
}

const feed = computed((): FeedItem[] => {
  const byKey = new Map<string, FeedItem>()
  const hidden = mergedAwayKeys(liveItems.value)
  for (const row of logItems.value) {
    const key = `${row.chat_id}:${row.anchor_msg_id}`
    if (hidden.has(key)) continue
    const judge = judgeOf(row.chat_id, row.anchor_msg_id)
    byKey.set(key, {
      key,
      chat_id: row.chat_id,
      account_id: row.account_id || '',
      title: chatLabel(row.chat_id, chatTitle.value.get(row.chat_id)),
      msg_id: row.anchor_msg_id,
      sender: row.user_id ? String(row.user_id) : row.account_id || '—',
      sender_kind: row.from_bot ? 'bot' : 'user',
      from_bot: row.from_bot,
      text: row.user_text || '',
      msg_ts_ms: row.msg_ts_ms,
      received_at_ms: Date.parse(row.created_at) || 0,
      media_keys: row.media_keys ?? [],
      keyboard: [],
      keyboard_buttons: [],
      related_msg_ids: [],
      reply_to_msg_id: row.reply_to_msg_id || 0,
      reply_to_text: row.reply_to_text || '',
      judge_reason: judge.reason,
      judge_command: judge.command,
      judge_status: judge.status,
    })
  }
  for (const row of liveItems.value) {
    const key = row.sender_kind === 'reply' ? `${row.chat_id}:reply:${row.msg_id}` : `${row.chat_id}:${row.msg_id}`
    if (hidden.has(key)) continue
    const prev = byKey.get(key)
    byKey.set(key, {
      key,
      chat_id: row.chat_id,
      account_id: row.account_id || prev?.account_id || '',
      title: chatLabel(row.chat_id, row.chat_title || chatTitle.value.get(row.chat_id) || prev?.title),
      msg_id: row.msg_id,
      sender: row.sender_name || row.sender_username || (row.user_id ? String(row.user_id) : prev?.sender || '—'),
      sender_kind: row.sender_kind || (row.from_bot ? 'bot' : prev?.sender_kind || 'user'),
      from_bot: Boolean(row.from_bot || row.sender_kind === 'bot' || prev?.from_bot),
      text: row.text || prev?.text || '',
      msg_ts_ms: row.msg_ts_ms || prev?.msg_ts_ms || 0,
      received_at_ms: row.received_at_ms || prev?.received_at_ms || 0,
      media_keys: row.media_keys?.length ? row.media_keys : prev?.media_keys ?? [],
      keyboard: row.keyboard?.length ? row.keyboard : prev?.keyboard ?? [],
      keyboard_buttons: keyboardButtonsOf(row, prev),
      related_msg_ids: row.related_msg_ids?.length ? row.related_msg_ids : prev?.related_msg_ids ?? [],
      reply_to_msg_id: row.reply_to_msg_id || prev?.reply_to_msg_id || 0,
      reply_to_text: row.reply_to_text || prev?.reply_to_text || '',
      judge_reason: prev?.judge_reason || '',
      judge_command: prev?.judge_command || '',
      judge_status: prev?.judge_status || '',
    })
  }
  for (const row of logItems.value) {
    const text = (row.final_reply || '').trim()
    if (!text) continue
    const exists = Array.from(byKey.values()).some(
      (item) =>
        item.sender_kind === 'reply' &&
        item.chat_id === row.chat_id &&
        item.reply_to_msg_id === row.anchor_msg_id &&
        item.text === text,
    )
    if (exists) continue
    const key = `${row.chat_id}:logreply:${row.id}`
    byKey.set(key, {
      key,
      chat_id: row.chat_id,
      account_id: row.account_id || '',
      title: chatLabel(row.chat_id, chatTitle.value.get(row.chat_id)),
      msg_id: -row.id,
      sender: '处理回复',
      sender_kind: 'reply',
      from_bot: false,
      text,
      msg_ts_ms: Date.parse(row.created_at) || row.msg_ts_ms,
      received_at_ms: Date.parse(row.created_at) || 0,
      media_keys: [],
      keyboard: [],
      keyboard_buttons: [],
      related_msg_ids: [],
      reply_to_msg_id: row.anchor_msg_id || 0,
      reply_to_text: row.user_text || '',
      judge_reason: '',
      judge_command: '',
      judge_status: '',
    })
  }
  const items = Array.from(byKey.values())
  const chatId = selectedChatId.value
  const filtered = chatId === null ? items : items.filter((item) => Number(item.chat_id) === chatId)
  filtered.sort((a, b) => {
    const at = a.msg_ts_ms || a.received_at_ms
    const bt = b.msg_ts_ms || b.received_at_ms
    if (at !== bt) return bt - at
    return b.msg_id - a.msg_id
  })
  return filtered
})

function mediaUrl(key: string): string {
  return `/v1/admin/media/${encodeURIComponent(key)}`
}

function keyboardButtonsOf(
  row: LiveMessage,
  prev?: FeedItem,
): Array<{ text: string; type: string }> {
  if (row.keyboard_buttons?.length) {
    return row.keyboard_buttons
      .filter((button) => button.text)
      .map((button) => ({ text: button.text, type: button.type || '' }))
  }
  if (row.keyboard?.length) {
    return row.keyboard.map((text) => ({ text, type: '' }))
  }
  return prev?.keyboard_buttons ?? []
}

function buttonTypeLabel(type: string): string {
  switch (type) {
    case 'callback':
      return '回调'
    case 'callback_with_password':
      return '回调(密码)'
    case 'url':
      return '链接'
    case 'copy_text':
      return '复制'
    case 'web_view':
    case 'simple_web_view':
      return '网页'
    case 'switch_inline':
    case 'switch_inline_same':
      return '内联'
    case 'game':
      return '游戏'
    case 'buy':
      return '支付'
    case 'auth':
      return '登录'
    case 'user_profile':
      return '资料'
    case 'request_phone':
      return '手机号'
    case 'request_location':
      return '位置'
    case 'request_poll':
      return '投票'
    case 'request_peer':
      return '选人'
    case 'disabled':
      return '不可用'
    case 'default':
      return '普通'
    case 'suggest_accept':
      return '建议接受'
    case 'suggest_decline':
      return '建议拒绝'
    case 'suggest_change':
      return '建议修改'
    case 'create_bot':
      return '创建机器人'
    default:
      return type ? type : '未知'
  }
}

function canClickButton(type: string): boolean {
  return type === '' || type === 'callback' || type === 'callback_with_password'
}

function senderTypeLabel(item: FeedItem): string {
  if (item.sender_kind === 'reply') return '处理回复'
  if (item.from_bot || item.sender_kind === 'bot') return '机器人'
  if (item.sender_kind === 'self_out') return '本号'
  if (item.sender_kind === 'channel') return '频道'
  if (item.sender_kind === 'support') return '客服'
  return '用户'
}

function messageBody(item: FeedItem): string {
  if (item.text) return item.text
  if (item.media_keys.length) return '（图片）'
  if (item.keyboard.length) return ''
  return '（空）'
}

function reasonLabel(reason: string): string {
  const map: Record<string, string> = {
    group_disabled: '群未勾选，不处理',
    slash_command: '斜杠命令，跳过',
    chitchat: '闲聊，不发 /trx',
    no_rule_matched: '像业务消息，但没抽出可查的号',
    support_speech: '运营客服发言，不查单',
    support_already_handled: '客服已处理或已引用，跳过',
    self_echo: '本号刚发出的命令回声，跳过',
    self_or_channel: '本号或频道消息，跳过',
    other_bot: '其他机器人消息，跳过',
    no_waiting_task: '机器人回包，但没有等待中的查单',
    message_too_old: '消息过旧，跳过',
    human_takeover: '人工接管，跳过',
    debouncing: '抖动合并中',
    'text_query:BankFlow': '文字抽出 E 流水，发出 /trx',
    'text_query_shadow:BankFlow': '文字抽出 E 流水，影子模式未发送',
    'L1_cmd:trx': '图片 OCR 抽出 E 凭据，发出 /trx',
    credential_not_found: '纯图片未识别出凭据，不发 /trx，也不回消息',
    credential_conflict: '纯图片识别出多个不同凭据，不发 /trx，也不回消息',
    'L2_VISION_cmd:trx': '视觉识别抽出 E 流水，发出 /trx',
    'L2_TEXT_cmd:query': '文字理解成查订单号，发出 /query',
    text_not_trx: '文字不是在查凭据，不发 /trx',
    serial_read: '文字是在要流水号，已读图。不是 TRX 凭据流程，不回消息',
    serial_not_found: '文字是在要流水号，但图上没有读到可回复的流水号',
    serial_unreadable: '文字是在要流水号，但图上的流水号看不清',
    text_unclear: '看不出文字要做什么，转人工',
    bot_reply_timeout_abnormal_reply: '等待机器人超时，已回异常话术',
    bot_reply_timeout: '等待机器人超时',
  }
  if (map[reason]) return map[reason]
  if (reason.startsWith('rule:')) return `回包裁决 ${reason.slice(5)}`
  if (reason.startsWith('feature_off:')) return `功能已关闭 ${reason.slice(12)}`
  return reason
}

function judgeText(item: FeedItem): string {
  if (item.sender_kind === 'reply') return ''
  const parts: string[] = []
  if (item.judge_reason) {
    parts.push(item.judge_reason.split(' → ').map(reasonLabel).join(' → '))
  }
  if (item.judge_command) parts.push(`发出 ${item.judge_command}`)
  if (item.judge_status) parts.push(item.judge_status)
  return parts.join(' · ')
}

async function clickButton(item: FeedItem, button: string): Promise<void> {
  if (!item.account_id || clickingKey.value) return
  try {
    await ElMessageBox.confirm(`确认点击「${button}」？`, '点击按钮', {
      type: 'warning',
      confirmButtonText: '点击',
      cancelButtonText: '取消',
    })
  } catch {
    return
  }
  const key = `${item.key}:${button}`
  clickingKey.value = key
  try {
    await adminApi.clickLiveButton({ chat_id: item.chat_id, msg_id: item.msg_id, button })
    ElMessage.success(`已下发点击「${button}」`)
  } finally {
    clickingKey.value = ''
  }
}

function chatLabel(chatId: number, title?: string): string {
  const name = (title || '').trim()
  return name && name !== String(chatId) ? name : String(chatId)
}

function asChatId(value: unknown): number | null {
  if (value === null || value === undefined || value === '') return null
  const n = Number(value)
  return Number.isSafeInteger(n) && n !== 0 ? n : null
}

function readSavedChat(): number | null {
  return asChatId(sessionStorage.getItem(kInboxChat))
}

function saveSelected(chatId: number | null): void {
  if (chatId === null) sessionStorage.removeItem(kInboxChat)
  else sessionStorage.setItem(kInboxChat, String(chatId))
}

async function withFeedAnchor(mutate: () => void): Promise<void> {
  const el = listEl.value
  const stick = !el || el.scrollTop < 24
  const prevHeight = el?.scrollHeight ?? 0
  const prevTop = el?.scrollTop ?? 0
  mutate()
  await nextTick()
  const next = listEl.value
  if (!next) return
  if (stick) next.scrollTop = 0
  else next.scrollTop = prevTop + (next.scrollHeight - prevHeight)
}

async function keepChatScroll(mutate: () => void): Promise<void> {
  const top = chatsEl.value?.scrollTop ?? 0
  mutate()
  await nextTick()
  if (chatsEl.value) chatsEl.value.scrollTop = top
}

function upsertLive(msg: LiveMessage): void {
  const chatId = asChatId(msg.chat_id)
  const msgId = Number(msg.msg_id)
  const next = liveItems.value.filter((item) => !(Number(item.chat_id) === chatId && Number(item.msg_id) === msgId))
  next.unshift(msg)
  if (next.length > 500) next.length = 500
  liveItems.value = next
  rememberChat(msg.chat_id, msg.chat_title)
}

function rememberChat(chatId: number, title?: string): void {
  const id = asChatId(chatId)
  if (id === null) return
  const nextTitle = chatLabel(id, title)
  const existing = chats.value.find((chat) => Number(chat.chat_id) === id)
  if (!existing) {
    void keepChatScroll(() => {
      chats.value = [...chats.value, { chat_id: id, title: nextTitle }].sort((a, b) =>
        a.title.localeCompare(b.title, 'zh-CN'),
      )
    })
    return
  }
  if (nextTitle === String(id) || existing.title === nextTitle) return
  void keepChatScroll(() => {
    chats.value = chats.value
      .map((chat) => (Number(chat.chat_id) === id ? { ...chat, title: nextTitle } : chat))
      .sort((a, b) => a.title.localeCompare(b.title, 'zh-CN'))
  })
}

function rememberLiveTitles(rows: LiveMessage[]): void {
  for (const row of rows) rememberChat(row.chat_id, row.chat_title)
}

async function loadChats(): Promise<void> {
  const [groupRes, logRes, liveRes, watchedRes] = await Promise.all([
    adminApi.listGroups({ page: 1, page_size: 200 }),
    adminApi.listLogs({ page: 1, page_size: 200 }),
    adminApi.listLiveMessages({ limit: 200 }),
    adminApi.listWatchedGroups(),
  ])
  const byId = new Map<number, ChatItem>()
  for (const g of groupRes.items ?? []) {
    byId.set(g.chat_id, { chat_id: g.chat_id, title: chatLabel(g.chat_id, g.title) })
  }
  for (const g of watchedRes.items ?? []) {
    const title = chatLabel(g.chat_id, g.title)
    const current = byId.get(g.chat_id)
    if (!current) {
      byId.set(g.chat_id, { chat_id: g.chat_id, title })
    } else if (title !== String(g.chat_id)) {
      current.title = title
    }
  }
  for (const row of logRes.items ?? []) {
    if (!byId.has(row.chat_id)) byId.set(row.chat_id, { chat_id: row.chat_id, title: String(row.chat_id) })
  }
  for (const row of [...(liveRes.items ?? []), ...liveItems.value]) {
    const current = byId.get(row.chat_id)
    const title = chatLabel(row.chat_id, row.chat_title)
    if (!current) {
      byId.set(row.chat_id, { chat_id: row.chat_id, title })
    } else if (title !== String(row.chat_id)) {
      current.title = title
    }
  }
  await keepChatScroll(() => {
    chats.value = Array.from(byId.values()).sort((a, b) => a.title.localeCompare(b.title, 'zh-CN'))
  })
}

async function loadFeed(): Promise<void> {
  const seq = ++feedSeq
  const chatId = selectedChatId.value
  loading.value = feed.value.length === 0
  try {
    const [liveRes, logRes] = await Promise.all([
      adminApi.listLiveMessages(chatId === null ? { limit: 200 } : { chat_id: chatId, limit: 200 }),
      adminApi.listLogs(chatId === null ? { page: 1, page_size: 200 } : { chat_id: chatId, page: 1, page_size: 200 }),
    ])
    if (seq !== feedSeq || selectedChatId.value !== chatId) return
    await withFeedAnchor(() => {
      liveItems.value = liveRes.items ?? []
      logItems.value = logRes.items ?? []
      rememberLiveTitles(liveItems.value)
      lastUpdated.value = new Date()
    })
  } finally {
    if (seq === feedSeq) loading.value = false
  }
}

async function refreshAll(): Promise<void> {
  await Promise.all([loadChats(), loadFeed()])
}

function onLiveEvent(ev: AdminLiveEvent): void {
  if (ev.type === 'message' && ev.message) {
    const selected = selectedChatId.value
    const chatId = asChatId(ev.message.chat_id)
    if (selected === null || selected === chatId) {
      void withFeedAnchor(() => {
        upsertLive(ev.message as LiveMessage)
        lastUpdated.value = new Date()
      })
    } else {
      rememberChat(ev.message.chat_id, ev.message.chat_title)
    }
    return
  }
  if (ev.type === 'invalidate' && ev.kind === 'log') {
    const chatId = asChatId(ev.chat_id)
    if (selectedChatId.value !== null && chatId !== null && selectedChatId.value !== chatId) return
    void loadFeed()
  }
}

const live = useAdminLive(onLiveEvent)
const liveConnected = live.connected
const poller = usePolling(loadFeed, 15_000, false)

function parseChatIdQuery(): number | null {
  const raw = route.query.chat_id
  if (typeof raw !== 'string' || raw.trim() === '') return null
  return asChatId(raw.trim())
}

function syncQuery(chatId: number | null): void {
  const current = typeof route.query.chat_id === 'string' ? route.query.chat_id : ''
  const next = chatId === null ? '' : String(chatId)
  if (current === next) return
  void router.replace({
    path: '/inbox',
    query: chatId === null ? {} : { chat_id: String(chatId) },
  })
}

function selectChat(chatId: number | null): void {
  selectedChatId.value = chatId
  saveSelected(chatId)
  stickToTop.value = true
  syncQuery(chatId)
  void loadFeed()
}

function onListScroll(): void {
  if (!listEl.value) return
  stickToTop.value = listEl.value.scrollTop < 24
}

watch(
  () => route.query.chat_id,
  () => {
    if (route.path !== '/inbox') return
    const fromQuery = parseChatIdQuery()
    if (fromQuery !== null) {
      if (selectedChatId.value === fromQuery) return
      selectedChatId.value = fromQuery
      saveSelected(fromQuery)
      void loadFeed()
      return
    }
    if (selectedChatId.value !== null) syncQuery(selectedChatId.value)
  },
)

onMounted(async () => {
  selectedChatId.value = parseChatIdQuery() ?? readSavedChat()
  saveSelected(selectedChatId.value)
  if (selectedChatId.value !== null) syncQuery(selectedChatId.value)
  await refreshAll()
  live.start()
  poller.start()
})

onBeforeUnmount(() => {
  live.stop()
  poller.stop()
})
</script>

<template>
  <div class="page live-page">
    <PageHeader title="实时消息" subtitle="入站消息和处理回复到达后立即出现，时间取 Telegram 发送时间">
      <template #actions>
        <el-tag size="small" :type="liveConnected ? 'success' : 'info'" effect="plain">
          {{ liveConnected ? '实时已连接' : '实时重连中' }}
        </el-tag>
        <span v-if="lastUpdated" class="muted mono">更新于 {{ formatTime(lastUpdated) }}</span>
        <el-button :loading="loading" @click="refreshAll">刷新</el-button>
      </template>
    </PageHeader>

    <div class="live">
      <aside ref="chatsEl" class="live__chats page-card">
        <button
          type="button"
          class="chat-item"
          :class="{ 'is-active': selectedChatId === null }"
          @click="selectChat(null)"
        >
          <div class="chat-item__title">全部消息</div>
          <div class="chat-item__meta muted">所有群</div>
        </button>
        <button
          v-for="chat in chats"
          :key="chat.chat_id"
          type="button"
          class="chat-item"
          :class="{ 'is-active': Number(chat.chat_id) === selectedChatId }"
          @click="selectChat(chat.chat_id)"
        >
          <div class="chat-item__title">{{ chat.title }}</div>
          <div class="chat-item__meta mono">{{ chat.chat_id }}</div>
        </button>
      </aside>

      <section class="live__feed page-card">
        <div ref="listEl" v-loading="loading" class="feed-body" @scroll="onListScroll">
          <div v-if="feed.length === 0 && !loading" class="empty muted">还没有收到消息</div>
          <article v-for="item in feed" :key="item.key" class="msg" :class="{ 'msg--bot': item.from_bot, 'msg--reply': item.sender_kind === 'reply' }">
            <div class="msg__time">
              <strong class="mono">{{ formatLogTime(item.msg_ts_ms, item.received_at_ms ? new Date(item.received_at_ms).toISOString() : '') }}</strong>
              <span class="muted">发送时间</span>
            </div>
            <div class="msg__meta">
              <span>{{ item.title }}</span>
              <span class="mono muted">{{ item.chat_id }}</span>
              <span v-if="item.sender_kind !== 'reply'" class="muted">msg {{ item.msg_id }}</span>
              <span class="muted">发送者 {{ item.sender }}</span>
              <span class="msg__type" :class="{ 'msg__type--bot': item.from_bot, 'msg__type--reply': item.sender_kind === 'reply' }">{{ senderTypeLabel(item) }}</span>
              <span v-if="item.received_at_ms" class="muted mono">收到 {{ formatTime(item.received_at_ms) }}</span>
            </div>
            <div v-if="item.reply_to_msg_id || item.reply_to_text" class="msg__quote">
              引用 #{{ item.reply_to_msg_id || '—' }} {{ item.reply_to_text || '' }}
            </div>
            <div v-if="item.media_keys.length" class="msg__media">
              <a
                v-for="key in item.media_keys"
                :key="key"
                :href="mediaUrl(key)"
                target="_blank"
                rel="noopener"
              >
                <img :src="mediaUrl(key)" :alt="key" loading="lazy" />
              </a>
            </div>
            <div v-if="messageBody(item)" class="msg__text">{{ messageBody(item) }}</div>
            <div v-if="judgeText(item)" class="msg__judge">判定 {{ judgeText(item) }}</div>
            <div v-if="item.keyboard_buttons.length" class="msg__keyboard">
              <span class="muted">按钮</span>
              <button
                v-for="(button, index) in item.keyboard_buttons"
                :key="`${item.key}:${index}`"
                type="button"
                class="msg__key"
                :disabled="!item.account_id || !canClickButton(button.type) || clickingKey === `${item.key}:${button.text}`"
                @click="clickButton(item, button.text)"
              >
                {{ button.text }}
                <span class="msg__key-type">{{ buttonTypeLabel(button.type) }}</span>
              </button>
            </div>
          </article>
        </div>
      </section>
    </div>
  </div>
</template>

<style scoped>
.live-page {
  height: calc(100vh - 52px);
  display: flex;
  flex-direction: column;
  min-height: 0;
}

.live {
  flex: 1;
  min-height: 0;
  display: grid;
  grid-template-columns: 280px minmax(0, 1fr);
  gap: 14px;
}

.live__chats,
.live__feed {
  min-height: 0;
  display: flex;
  flex-direction: column;
  padding: 12px;
}

.live__chats {
  overflow: auto;
}

.chat-item {
  display: block;
  width: 100%;
  text-align: left;
  border: 1px solid transparent;
  background: transparent;
  border-radius: 6px;
  padding: 10px;
  cursor: pointer;
  margin-bottom: 4px;
}

.chat-item:hover {
  background: #f5f7fa;
}

.chat-item.is-active {
  background: #ecf5ff;
  border-color: #d9ecff;
}

.chat-item__title {
  font-size: 13px;
  font-weight: 600;
  color: #303133;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.chat-item__meta {
  margin-top: 2px;
  font-size: 12px;
}

.feed-body {
  flex: 1;
  min-height: 0;
  overflow: auto;
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.msg {
  border: 1px solid #ebeef5;
  border-left: 3px solid var(--el-color-success);
  border-radius: 8px;
  padding: 10px 12px;
  background: #fff;
}

.msg--bot {
  border-left-color: #e6a23c;
  background: #fdf6ec;
}

.msg--reply {
  border-left-color: #409eff;
  background: #ecf5ff;
}

.msg__time {
  display: flex;
  align-items: baseline;
  gap: 8px;
  margin-bottom: 6px;
}

.msg__time strong {
  font-size: 15px;
  color: #303133;
}

.msg__meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  margin-bottom: 6px;
  font-size: 12px;
}

.msg__type {
  display: inline-flex;
  align-items: center;
  padding: 1px 8px;
  border-radius: 999px;
  background: #f0f2f5;
  color: #606266;
  font-size: 12px;
  font-weight: 700;
  line-height: 20px;
}

.msg__type--bot {
  background: #e6a23c;
  color: #fff;
}

.msg__type--reply {
  background: #409eff;
  color: #fff;
}

.msg__text {
  font-size: 14px;
  line-height: 1.55;
  white-space: pre-wrap;
  word-break: break-word;
}

.msg__judge {
  margin-top: 6px;
  color: #606266;
  font-size: 12px;
  line-height: 1.5;
}

.msg__keyboard {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
  margin-top: 8px;
}

.msg__key {
  display: inline-block;
  padding: 4px 10px;
  border: 1px solid #dcdfe6;
  border-radius: 6px;
  background: #f5f7fa;
  font-size: 12px;
  color: #303133;
  cursor: pointer;
}

.msg__key:hover:not(:disabled) {
  border-color: #409eff;
  color: #409eff;
}

.msg__key:disabled {
  cursor: default;
  opacity: 0.7;
}

.msg__key-type {
  margin-left: 6px;
  color: #909399;
  font-size: 11px;
}

.msg__quote {
  margin-bottom: 8px;
  padding: 8px 10px;
  border-left: 3px solid #c0c4cc;
  background: #f5f7fa;
  font-size: 12px;
  color: #606266;
}

.msg__media {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  margin-bottom: 8px;
}

.msg__media img {
  max-width: 220px;
  max-height: 220px;
  border-radius: 6px;
  border: 1px solid #ebeef5;
  object-fit: contain;
}

.empty {
  padding: 28px 8px;
  text-align: center;
}
</style>
