<script setup lang="ts">
// 会话（群中心）：左群列表；右「收」「发」分开，默认只看收。
// 当前群可直接开关启用 / 影子 / 人工（全量 PUT，与群管理页同一接口）。
// WebSocket /v1/admin/ws 即时刷新（30s 兜底轮询）。
import { computed, onMounted, onBeforeUnmount, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ElMessage, ElMessageBox } from 'element-plus'
import * as adminApi from '@/api/admin'
import type { GroupPolicy, GroupPolicyInput, LogRow, OutboundRow } from '@/types/admin'
import { formatTime, truncate } from '@/utils/format'
import { usePolling } from '@/composables/usePolling'
import { useAdminLive, type AdminLiveEvent } from '@/composables/useAdminLive'
import PageHeader from '@/components/PageHeader.vue'
import StatusTag from '@/components/StatusTag.vue'

type Direction = 'in' | 'out'
type TabKey = 'in' | 'out'
type PolicySwitch = 'enabled' | 'test_recognize' | 'human_takeover'

/** 左侧会话列表：优先群策略，没有策略时用近期日志里的 chat_id 兜底 */
interface InboxChat {
  chat_id: number
  title: string
  account_id: string
  enabled?: boolean
  human_takeover?: boolean
  test_recognize?: boolean
  fromLogs?: boolean
}

interface TimelineItem {
  key: string
  direction: Direction
  at: string
  sortMs: number
  text: string
  status: string
  reason: string
  meta: string
  mediaKeys: string[]
  replyToMsgId: number
  replyToText: string
  log?: LogRow
  outbound?: OutboundRow
}

const route = useRoute()
const router = useRouter()

const groups = ref<InboxChat[]>([])
const policies = ref<Record<number, GroupPolicy>>({})
const groupsLoading = ref(false)
const groupQ = ref('')
const selectedChatId = ref<number | null>(null)
const policySaving = ref(false)
const policyCreating = ref(false)
const bulkShadowSaving = ref(false)

const policyCount = computed(() => Object.keys(policies.value).length)
const shadowOnCount = computed(() =>
  Object.values(policies.value).filter((p) => p.test_recognize).length,
)

const tab = ref<TabKey>('in')
const logs = ref<LogRow[]>([])
const outbound = ref<OutboundRow[]>([])
const msgLoading = ref(false)
const lastUpdated = ref<Date | null>(null)

const filteredGroups = computed(() => {
  const q = groupQ.value.trim().toLowerCase()
  if (!q) return groups.value
  return groups.value.filter((g) => {
    const title = (g.title || '').toLowerCase()
    const id = String(g.chat_id)
    return title.includes(q) || id.includes(q)
  })
})

const selectedGroup = computed(() => {
  if (selectedChatId.value === null) return null
  return groups.value.find((g) => g.chat_id === selectedChatId.value) ?? null
})

const selectedPolicy = computed(() => {
  const chatId = selectedChatId.value
  if (chatId === null) return null
  return policies.value[chatId] ?? null
})

function syncChatFlags(policy: GroupPolicy): void {
  const chat = groups.value.find((g) => g.chat_id === policy.chat_id)
  if (!chat) return
  chat.title = policy.title || chat.title
  chat.account_id = policy.account_id || chat.account_id
  chat.enabled = policy.enabled
  chat.human_takeover = policy.human_takeover
  chat.test_recognize = policy.test_recognize
  chat.fromLogs = false
}

function toPolicyInput(policy: GroupPolicy): GroupPolicyInput {
  const { chat_id: _chatId, policy_version: _version, ...rest } = policy
  return { ...rest }
}

async function patchSelectedPolicy(field: PolicySwitch, value: boolean): Promise<void> {
  const policy = selectedPolicy.value
  if (!policy || policySaving.value) return
  const before = { ...policy }
  const next: GroupPolicy = { ...policy, [field]: value }
  policies.value = { ...policies.value, [policy.chat_id]: next }
  syncChatFlags(next)
  policySaving.value = true
  try {
    const res = await adminApi.updateGroup(policy.chat_id, {
      ...toPolicyInput(policy),
      [field]: value,
    })
    if (res.group) {
      policies.value = { ...policies.value, [res.group.chat_id]: res.group }
      syncChatFlags(res.group)
    }
    ElMessage.success(field === 'test_recognize' ? (value ? '已开启影子模式' : '已关闭影子模式') : '已保存')
  } catch {
    policies.value = { ...policies.value, [before.chat_id]: before }
    syncChatFlags(before)
  } finally {
    policySaving.value = false
  }
}

async function createSelectedPolicy(): Promise<void> {
  const chat = selectedGroup.value
  if (!chat || policyCreating.value) return
  if (!chat.account_id) {
    ElMessage.warning('缺少 account_id，无法创建策略')
    return
  }
  policyCreating.value = true
  try {
    const res = await adminApi.createGroup({
      chat_id: chat.chat_id,
      account_id: chat.account_id,
      title: chat.title || String(chat.chat_id),
    })
    if (res.group) {
      policies.value = { ...policies.value, [res.group.chat_id]: res.group }
      syncChatFlags(res.group)
      ElMessage.success('已创建群策略')
    }
  } finally {
    policyCreating.value = false
  }
}

async function bulkSetShadow(on: boolean): Promise<void> {
  if (bulkShadowSaving.value || policyCount.value === 0) return
  const action = on ? '开启' : '关闭'
  try {
    await ElMessageBox.confirm(
      `确认对全部 ${policyCount.value} 个群${action}影子模式？`,
      `${action}全部影子`,
      { type: 'warning', confirmButtonText: action, cancelButtonText: '取消' },
    )
  } catch {
    return
  }
  bulkShadowSaving.value = true
  try {
    const res = await adminApi.bulkGroupFlags({ test_recognize: on })
    await loadGroups()
    ElMessage.success(`${action}影子：更新 ${res.updated} / ${res.total}`)
  } finally {
    bulkShadowSaving.value = false
  }
}

function outboundText(row: OutboundRow): string {
  const p = row.payload ?? {}
  const text = typeof p.text === 'string' ? p.text : ''
  const command = typeof p.command === 'string' ? p.command : ''
  return text || command || row.action_type || ''
}

function toMs(value: string | null | undefined): number {
  if (!value) return 0
  const t = Date.parse(value)
  return Number.isFinite(t) ? t : 0
}

function mediaUrl(key: string): string {
  return `/v1/admin/media/${encodeURIComponent(key)}`
}

const timeline = computed((): TimelineItem[] => {
  const items: TimelineItem[] = []
  if (tab.value === 'in') {
    for (const row of logs.value) {
      items.push({
        key: `in-${row.id}`,
        direction: 'in',
        at: row.created_at,
        sortMs: toMs(row.created_at),
        text: row.user_text || '',
        status: row.status,
        reason: row.reason || '',
        meta: row.tier_used || '',
        mediaKeys: row.media_keys ?? [],
        replyToMsgId: row.reply_to_msg_id || 0,
        replyToText: row.reply_to_text || '',
        log: row,
      })
    }
  } else {
    for (const row of outbound.value) {
      const at = row.updated_at || row.created_at || ''
      items.push({
        key: `out-${row.id}-${row.idempotency_key}`,
        direction: 'out',
        at,
        sortMs: toMs(at),
        text: outboundText(row),
        status: row.state,
        reason: row.last_error || '',
        meta: row.action_type || '',
        mediaKeys: [],
        replyToMsgId: row.reply_to_msg_id || 0,
        replyToText: '',
        outbound: row,
      })
    }
  }
  items.sort((a, b) => {
    if (a.sortMs !== b.sortMs) return b.sortMs - a.sortMs
    return a.key < b.key ? 1 : -1
  })
  return items
})

async function loadGroups(): Promise<void> {
  groupsLoading.value = groups.value.length === 0
  try {
    const [groupRes, logRes] = await Promise.all([
      adminApi.listGroups({ page: 1, page_size: 200 }),
      adminApi.listLogs({ page: 1, page_size: 200 }),
    ])
    const nextPolicies: Record<number, GroupPolicy> = {}
    const byId = new Map<number, InboxChat>()
    for (const g of groupRes.items ?? []) {
      nextPolicies[g.chat_id] = g
      byId.set(g.chat_id, {
        chat_id: g.chat_id,
        title: g.title || String(g.chat_id),
        account_id: g.account_id || '',
        enabled: g.enabled,
        human_takeover: g.human_takeover,
        test_recognize: g.test_recognize,
      })
    }
    // 内存仓重启后群策略常为空；用近期日志补出左侧会话，否则页面一直「没有匹配的群」
    for (const row of logRes.items ?? []) {
      const existing = byId.get(row.chat_id)
      if (existing) continue
      byId.set(row.chat_id, {
        chat_id: row.chat_id,
        title: String(row.chat_id),
        account_id: row.account_id || '',
        fromLogs: true,
      })
    }
    policies.value = nextPolicies
    groups.value = Array.from(byId.values()).sort((a, b) => a.title.localeCompare(b.title, 'zh-CN'))
    if (selectedChatId.value === null && groups.value.length > 0) {
      const fromQuery = parseChatIdQuery()
      if (fromQuery !== null) {
        selectedChatId.value = fromQuery
      } else {
        selectedChatId.value = groups.value[0].chat_id
        syncQuery(selectedChatId.value)
      }
    }
  } finally {
    groupsLoading.value = false
  }
}

async function loadMessages(): Promise<void> {
  const chatId = selectedChatId.value
  if (chatId === null) {
    logs.value = []
    outbound.value = []
    return
  }
  msgLoading.value = logs.value.length === 0 && outbound.value.length === 0
  try {
    const [logRes, outRes] = await Promise.all([
      adminApi.listLogs({ chat_id: chatId, page: 1, page_size: 100 }),
      adminApi.listOutbound({ chat_id: chatId, page: 1, page_size: 100 }),
    ])
    logs.value = logRes.items ?? []
    outbound.value = outRes.items ?? []
    lastUpdated.value = new Date()
  } finally {
    msgLoading.value = false
  }
}

async function refreshAll(): Promise<void> {
  await Promise.all([loadGroups(), loadMessages()])
}

let liveTimer: ReturnType<typeof setTimeout> | null = null

function scheduleLiveRefresh(ev: AdminLiveEvent): void {
  if (ev.type !== 'invalidate') return
  const eventChat = typeof ev.chat_id === 'number' ? ev.chat_id : 0
  const selected = selectedChatId.value
  const known = eventChat === 0 || groups.value.some((g) => g.chat_id === eventChat)
  const forSelected = selected !== null && (eventChat === 0 || eventChat === selected)
  if (!forSelected && known) return
  if (liveTimer !== null) return
  liveTimer = setTimeout(() => {
    liveTimer = null
    if (!known) {
      void loadGroups().then(() => {
        if (forSelected || selectedChatId.value === eventChat) void loadMessages()
      })
      return
    }
    if (forSelected) void loadMessages()
  }, 120)
}

const live = useAdminLive(scheduleLiveRefresh)
const liveConnected = live.connected
// WS 断开时的慢兜底，避免完全空窗
const poller = usePolling(loadMessages, 30_000, false)

function parseChatIdQuery(): number | null {
  const raw = route.query.chat_id
  if (typeof raw !== 'string' || raw.trim() === '') return null
  const n = Number(raw.trim())
  return Number.isSafeInteger(n) ? n : null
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

function selectGroup(chatId: number): void {
  if (selectedChatId.value === chatId) return
  selectedChatId.value = chatId
  syncQuery(chatId)
  logs.value = []
  outbound.value = []
  void loadMessages()
}

watch(
  () => route.query.chat_id,
  () => {
    if (route.path !== '/inbox') return
    const fromQuery = parseChatIdQuery()
    if (fromQuery === null) return
    if (selectedChatId.value === fromQuery) return
    selectedChatId.value = fromQuery
    logs.value = []
    outbound.value = []
    void loadMessages()
  },
)

onMounted(async () => {
  const fromQuery = parseChatIdQuery()
  if (fromQuery !== null) selectedChatId.value = fromQuery
  await loadGroups()
  await loadMessages()
  live.start()
  poller.start()
})

onBeforeUnmount(() => {
  if (liveTimer !== null) {
    clearTimeout(liveTimer)
    liveTimer = null
  }
})
</script>

<template>
  <div class="page inbox-page">
    <PageHeader title="会话" subtitle="看消息、开关影子供同一页完成">
      <template #actions>
        <el-tag size="small" :type="liveConnected ? 'success' : 'info'" effect="plain">
          {{ liveConnected ? '实时已连接' : '实时重连中' }}
        </el-tag>
        <span v-if="lastUpdated" class="muted mono">更新于 {{ formatTime(lastUpdated) }}</span>
        <span class="muted">影子 {{ shadowOnCount }}/{{ policyCount }}</span>
        <el-button
          type="primary"
          plain
          :loading="bulkShadowSaving"
          :disabled="policyCount === 0"
          @click="bulkSetShadow(true)"
        >
          全部开影子
        </el-button>
        <el-button
          plain
          :loading="bulkShadowSaving"
          :disabled="policyCount === 0"
          @click="bulkSetShadow(false)"
        >
          全部关影子
        </el-button>
        <el-button :loading="groupsLoading || msgLoading" @click="refreshAll">刷新</el-button>
      </template>
    </PageHeader>

    <div class="inbox">
      <aside class="inbox__groups page-card">
        <el-input v-model="groupQ" placeholder="搜索群名 / chat_id" clearable class="groups-search" />
        <div v-loading="groupsLoading" class="groups-list">
          <button
            v-for="g in filteredGroups"
            :key="g.chat_id"
            type="button"
            class="group-item"
            :class="{ 'is-active': g.chat_id === selectedChatId }"
            @click="selectGroup(g.chat_id)"
          >
            <div class="group-item__title">{{ g.title || '（未命名）' }}</div>
            <div class="group-item__meta mono">
              {{ g.chat_id }}
              <span v-if="g.account_id" class="muted"> · {{ g.account_id }}</span>
            </div>
            <div class="group-item__flags">
              <el-tag v-if="g.fromLogs" size="small" type="warning">无策略</el-tag>
              <el-tag v-else-if="g.enabled === false" size="small" type="info">停用</el-tag>
              <el-tag v-if="g.human_takeover" size="small" type="warning">人工</el-tag>
              <el-tag v-if="g.test_recognize" size="small" type="primary">影子</el-tag>
            </div>
          </button>
          <div v-if="!groupsLoading && filteredGroups.length === 0" class="empty muted">没有匹配的群</div>
        </div>
      </aside>

      <section class="inbox__thread page-card">
        <div class="thread-head">
          <div v-if="selectedGroup || selectedChatId !== null" class="thread-head__title">
            <strong>{{ selectedGroup?.title || '未知群' }}</strong>
            <span class="mono muted">{{ selectedChatId }}</span>
          </div>
          <div v-else class="muted">请选择左侧群</div>
          <el-radio-group v-model="tab" size="small">
            <el-radio-button value="in">收</el-radio-button>
            <el-radio-button value="out">发</el-radio-button>
          </el-radio-group>
        </div>

        <div v-if="selectedChatId !== null" class="thread-policy">
          <template v-if="selectedPolicy">
            <label class="policy-switch">
              <span>启用</span>
              <el-switch
                :model-value="selectedPolicy.enabled"
                :loading="policySaving"
                size="small"
                @update:model-value="(v: string | number | boolean) => patchSelectedPolicy('enabled', Boolean(v))"
              />
            </label>
            <label class="policy-switch">
              <span>影子模式</span>
              <el-switch
                :model-value="selectedPolicy.test_recognize"
                :loading="policySaving"
                size="small"
                @update:model-value="(v: string | number | boolean) => patchSelectedPolicy('test_recognize', Boolean(v))"
              />
            </label>
            <label class="policy-switch">
              <span>人工接管</span>
              <el-switch
                :model-value="selectedPolicy.human_takeover"
                :loading="policySaving"
                size="small"
                @update:model-value="(v: string | number | boolean) => patchSelectedPolicy('human_takeover', Boolean(v))"
              />
            </label>
          </template>
          <template v-else>
            <span class="muted">该群还没有策略</span>
            <el-button size="small" type="primary" :loading="policyCreating" @click="createSelectedPolicy">
              创建策略
            </el-button>
          </template>
        </div>

        <div v-loading="msgLoading" class="thread-body">
          <div v-if="selectedChatId === null" class="empty muted">选择群后查看收发记录</div>
          <div v-else-if="timeline.length === 0 && !msgLoading" class="empty muted">
            {{ tab === 'in' ? '该群暂无收到的消息' : '该群暂无下行任务' }}
          </div>
          <div
            v-for="item in timeline"
            :key="item.key"
            class="msg"
            :class="item.direction === 'in' ? 'msg--in' : 'msg--out'"
          >
            <div class="msg__row">
              <el-tag size="small" :type="item.direction === 'in' ? 'success' : 'primary'" effect="plain">
                {{ item.direction === 'in' ? '收' : '发' }}
              </el-tag>
              <span class="mono muted">{{ formatTime(item.at) }}</span>
              <StatusTag
                v-if="item.direction === 'in'"
                :value="item.status"
                kind="log"
              />
              <StatusTag
                v-else
                :value="item.status"
                kind="outbound"
              />
              <span v-if="item.meta" class="muted mono">{{ item.meta }}</span>
            </div>
            <div v-if="item.replyToMsgId || item.replyToText" class="msg__quote">
              <div class="msg__quote-label muted">引用 #{{ item.replyToMsgId || '—' }}</div>
              <div class="msg__quote-text">{{ item.replyToText || '（无原文）' }}</div>
            </div>
            <div v-if="item.mediaKeys.length" class="msg__media">
              <a
                v-for="key in item.mediaKeys"
                :key="key"
                class="msg__media-link"
                :href="mediaUrl(key)"
                target="_blank"
                rel="noopener"
              >
                <img class="msg__media-img" :src="mediaUrl(key)" :alt="key" loading="lazy" />
              </a>
            </div>
            <div v-if="item.text" class="msg__text">{{ item.text }}</div>
            <div v-else-if="!item.mediaKeys.length" class="msg__text muted">（空）</div>
            <div v-if="item.reason" class="msg__reason muted">
              {{ item.direction === 'in' ? 'reason' : 'last_error' }}：{{ truncate(item.reason, 120) }}
            </div>
          </div>
        </div>
      </section>
    </div>
  </div>
</template>

<style scoped>
.inbox-page {
  height: calc(100vh - 52px);
  display: flex;
  flex-direction: column;
  min-height: 0;
}

.inbox {
  flex: 1;
  min-height: 0;
  display: grid;
  grid-template-columns: 280px minmax(0, 1fr);
  gap: 14px;
}

.inbox__groups,
.inbox__thread {
  min-height: 0;
  display: flex;
  flex-direction: column;
  padding: 12px;
}

.groups-search {
  margin-bottom: 10px;
}

.groups-list {
  flex: 1;
  min-height: 0;
  overflow: auto;
}

.group-item {
  display: block;
  width: 100%;
  text-align: left;
  border: 1px solid transparent;
  background: transparent;
  border-radius: 6px;
  padding: 10px 10px 8px;
  cursor: pointer;
  margin-bottom: 4px;
}

.group-item:hover {
  background: #f5f7fa;
}

.group-item.is-active {
  background: #ecf5ff;
  border-color: #d9ecff;
}

.group-item__title {
  font-size: 13px;
  font-weight: 600;
  color: #303133;
  word-break: break-all;
}

.group-item__meta {
  margin-top: 2px;
  font-size: 12px;
  color: #606266;
}

.group-item__flags {
  margin-top: 6px;
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
}

.thread-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding-bottom: 10px;
}

.thread-policy {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 14px 18px;
  padding: 8px 0 10px;
  border-bottom: 1px solid #ebeef5;
  margin-bottom: 10px;
}

.policy-switch {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  font-size: 13px;
  color: #606266;
  cursor: pointer;
  user-select: none;
}

.thread-head__title {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.thread-head__title strong {
  font-size: 15px;
  word-break: break-all;
}

.thread-body {
  flex: 1;
  min-height: 0;
  overflow: auto;
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.msg {
  border: 1px solid #ebeef5;
  border-radius: 8px;
  padding: 10px 12px;
  background: #fff;
}

.msg--in {
  border-left: 3px solid var(--el-color-success);
}

.msg--out {
  border-left: 3px solid var(--el-color-primary);
  background: #fafcff;
}

.msg__row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  margin-bottom: 6px;
}

.msg__text {
  font-size: 13px;
  line-height: 1.55;
  white-space: pre-wrap;
  word-break: break-word;
}

.msg__quote {
  margin-bottom: 8px;
  padding: 8px 10px;
  border-left: 3px solid #c0c4cc;
  background: #f5f7fa;
  border-radius: 0 6px 6px 0;
}

.msg__quote-label {
  font-size: 11px;
  margin-bottom: 2px;
}

.msg__quote-text {
  font-size: 12px;
  line-height: 1.45;
  white-space: pre-wrap;
  word-break: break-word;
  color: #606266;
}

.msg__media {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  margin-bottom: 8px;
}

.msg__media-link {
  display: block;
  line-height: 0;
}

.msg__media-img {
  max-width: 220px;
  max-height: 220px;
  border-radius: 6px;
  border: 1px solid #ebeef5;
  object-fit: contain;
  background: #fafafa;
}

.msg__reason,
.msg__extra {
  margin-top: 6px;
  font-size: 12px;
  word-break: break-word;
}

.empty {
  padding: 28px 8px;
  text-align: center;
}
</style>
