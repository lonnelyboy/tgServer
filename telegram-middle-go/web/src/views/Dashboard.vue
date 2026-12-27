<script setup lang="ts">
// 总览（docs/05 §3.2）：GET /v1/admin/overview 10s 轮询（页面隐藏暂停）；
// TRX 运维入口 + 4 张统计卡 + 近 1h 处理结果 + 最近失败下行 + 最新未解决工单。
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import * as adminApi from '@/api/admin'
import type { FeatureItem, OutboundRow, OverviewResponse, Ticket } from '@/types/admin'
import { formatInt, formatTime, truncate } from '@/utils/format'
import { usePolling } from '@/composables/usePolling'
import { useStatusStore } from '@/stores/status'
import PageHeader from '@/components/PageHeader.vue'
import StatusTag from '@/components/StatusTag.vue'

const router = useRouter()
const status = useStatusStore()

const overview = ref<OverviewResponse | null>(null)
const loading = ref(false)
const loadError = ref('')
const lastUpdated = ref<Date | null>(null)

const failedOutbound = ref<OutboundRow[]>([])
const openTickets = ref<Ticket[]>([])
const sideLoading = ref(false)

const featureItems = ref<FeatureItem[]>([])
const featuresError = ref('')

async function loadOverview(): Promise<void> {
  loading.value = overview.value === null
  try {
    const res = await adminApi.getOverview()
    overview.value = res
    loadError.value = ''
    lastUpdated.value = new Date()
    status.setKillSwitch(res.kill_switch?.enabled ?? null)
    status.setAccounts(res.accounts.online, res.accounts.total)
  } catch (err) {
    loadError.value = err instanceof Error ? err.message : String(err)
  } finally {
    loading.value = false
  }
}

async function loadFeatures(): Promise<void> {
  try {
    const res = await adminApi.getFeatures()
    featureItems.value = res.items ?? []
    featuresError.value = ''
  } catch (err) {
    featuresError.value = err instanceof Error ? err.message : String(err)
  }
}

async function loadSideLists(): Promise<void> {
  sideLoading.value = true
  // 两张小表并行取；任一失败不阻塞另一张
  const [outboundRes, ticketRes] = await Promise.allSettled([
    adminApi.listOutbound({ state: 'FAILED', page: 1, page_size: 10 }),
    adminApi.listTickets({ resolved: false, page: 1, page_size: 10 }),
  ])
  if (outboundRes.status === 'fulfilled') failedOutbound.value = outboundRes.value.items
  if (ticketRes.status === 'fulfilled') openTickets.value = ticketRes.value.items
  sideLoading.value = false
}

const accounts = computed(() => overview.value?.accounts)
const outbound = computed(() => overview.value?.outbound)
const killSwitchOn = computed(() => overview.value?.kill_switch?.enabled === true)

const logs1hRows = computed(() => overview.value?.logs_1h ?? [])

const logs1hMax = computed(() => {
  const rows = logs1hRows.value
  if (rows.length === 0) return 0
  return rows.reduce((max, row) => (row.count > max ? row.count : max), 0)
})

const trxEnabled = computed(() => featureItems.value.find((i) => i.id === 'trx')?.enabled === true)
const enabledFeatures = computed(() => featureItems.value.filter((i) => i.enabled))

function ratio(count: number): number {
  if (logs1hMax.value <= 0) return 0
  return Math.round((count / logs1hMax.value) * 100)
}

async function loadRuntime(): Promise<void> {
  const res = await adminApi.getRuntime()
  status.setRuntime({
    receivedPerSec: res.received_per_sec,
    processedPerSec: res.processed_per_sec,
    received10s: res.received_10s,
    processed10s: res.processed_10s,
    online: res.accounts.online,
    connected: res.accounts.connected,
    total: res.accounts.total,
    accounts: res.accounts.items ?? [],
    killSwitch: res.kill_switch?.enabled === true,
  })
}

async function refreshAll(): Promise<void> {
  await Promise.all([loadOverview(), loadSideLists(), loadFeatures(), loadRuntime()])
}

const poller = usePolling(loadOverview, 10_000, false)
const runtimePoller = usePolling(loadRuntime, 1000, false)

onMounted(() => {
  void refreshAll()
  poller.start()
  runtimePoller.start()
})

function goInboxByChat(chatId: number): void {
  void router.push({ path: '/inbox', query: { chat_id: String(chatId) } })
}

function goSystem(): void {
  void router.push('/system')
}
</script>

<template>
  <div class="page">
    <PageHeader title="总览" :subtitle="overview ? `场景包 ${overview.pack.id} v${overview.pack.version} · 服务端时间 ${formatTime(overview.server_time)}` : 'TRX 日常运维'">
      <template #actions>
        <span v-if="lastUpdated" class="muted mono">更新于 {{ formatTime(lastUpdated) }}</span>
        <el-button :loading="loading || sideLoading" @click="refreshAll">刷新</el-button>
      </template>
    </PageHeader>

    <el-alert v-if="killSwitchOn" type="error" show-icon :closable="false" class="kill-alert"
      title="紧急开关已开启：所有入站事件将被忽略（只记 IGNORED kill_switch），下行不再发送。">
      <template #default>
        <el-button link type="danger" @click="goSystem">前往系统页关闭 →</el-button>
      </template>
    </el-alert>

    <el-alert v-if="loadError" type="warning" show-icon :closable="false" :title="`总览加载失败：${loadError}`" class="kill-alert" />

    <div class="page-card trx-panel">
      <div class="trx-panel__head">
        <div>
          <strong>TRX 运维链路</strong>
          <p class="muted">群启用 → 图片/文字出 E → 发 /trx → 查询机器人回包 → 裁决回复。用户自己发 /trx 不会触发。</p>
        </div>
        <el-tag v-if="featuresError" type="info" effect="plain" size="small">功能状态未知</el-tag>
        <el-tag v-else-if="trxEnabled" type="success" effect="dark" size="small">TRX 已开启</el-tag>
        <el-tag v-else type="warning" effect="dark" size="small">TRX 已关闭</el-tag>
      </div>
      <div class="trx-panel__actions">
        <el-button type="primary" @click="router.push('/features')">功能开关</el-button>
        <el-button @click="router.push('/logic')">判定逻辑</el-button>
        <el-button @click="router.push('/inbox')">实时消息</el-button>
        <el-button @click="router.push('/accounts')">账号</el-button>
      </div>
      <div v-if="enabledFeatures.length > 0" class="trx-panel__feats">
        <span class="muted">已启用：</span>
        <el-tag v-for="f in enabledFeatures" :key="f.id" size="small" effect="plain" class="feat-chip">
          {{ f.name }}
        </el-tag>
      </div>
    </div>

    <div class="stat-grid runtime-grid">
      <div class="stat-card">
        <div class="label">Telegram 连接</div>
        <div class="value">
          {{ status.accountsConnected === null || status.accountsTotal === null ? '—' : `${formatInt(status.accountsConnected)}/${formatInt(status.accountsTotal)}` }}
        </div>
        <div class="hint">
          在线 {{ status.accountsOnline === null ? '—' : formatInt(status.accountsOnline) }}
          <span v-for="account in status.accountItems" :key="account.account_id">
            · {{ account.account_id }} {{ account.connected ? '已连接' : account.online ? '在线' : '未连接' }}
          </span>
        </div>
      </div>
      <div class="stat-card">
        <div class="label">接收</div>
        <div class="value">{{ status.receivedPerSec === null ? '—' : formatInt(status.receivedPerSec) }}</div>
        <div class="hint">条/秒 · 近 10 秒 {{ status.received10s === null ? '—' : formatInt(status.received10s) }}</div>
      </div>
      <div class="stat-card">
        <div class="label">处理</div>
        <div class="value">{{ status.processedPerSec === null ? '—' : formatInt(status.processedPerSec) }}</div>
        <div class="hint">条/秒 · 近 10 秒 {{ status.processed10s === null ? '—' : formatInt(status.processed10s) }}</div>
      </div>
    </div>

    <div v-loading="loading" class="stat-grid">
      <div class="stat-card">
        <div class="label">在线账号</div>
        <div class="value">
          {{ accounts ? `${formatInt(accounts.online)}/${formatInt(accounts.total)}` : '—' }}
        </div>
        <div class="hint">离线 {{ accounts ? formatInt(accounts.offline) : '—' }}</div>
      </div>
      <div class="stat-card">
        <div class="label">未确认下行</div>
        <div class="value" :class="{ 'is-warn': (outbound?.unacked ?? 0) > 0 }">
          {{ outbound ? formatInt(outbound.unacked) : '—' }}
        </div>
        <div class="hint">
          PENDING {{ outbound ? outbound.pending : '—' }} · RETRY {{ outbound ? outbound.retry : '—' }} ·
          DISPATCHED {{ outbound ? outbound.dispatched : '—' }}
        </div>
      </div>
      <div class="stat-card">
        <div class="label">未解决工单</div>
        <div class="value" :class="{ 'is-danger': (overview?.tickets.open ?? 0) > 0 }">
          {{ overview ? formatInt(overview.tickets.open) : '—' }}
        </div>
        <div class="hint">下行失败 {{ outbound ? outbound.failed : '—' }}</div>
      </div>
      <div class="stat-card">
        <div class="label">近 1h 处理数</div>
        <div class="value">{{ overview ? formatInt(overview.logs_1h_total) : '—' }}</div>
        <div class="hint">处理结果分布见下表</div>
      </div>
    </div>

    <div class="two-col">
      <div class="page-card">
        <div class="card-title">
          <span>近 1h 处理结果</span>
          <span class="muted mono">共 {{ formatInt(overview?.logs_1h_total ?? 0) }} 条</span>
        </div>
        <el-empty v-if="!loading && logs1hRows.length === 0" description="近 1 小时没有处理记录" :image-size="72" />
        <el-table v-else :data="logs1hRows" size="small" :border="false" empty-text="—">
          <el-table-column prop="status" label="状态" min-width="140">
            <template #default="{ row }">
              <StatusTag :value="row.status" kind="log" raw />
            </template>
          </el-table-column>
          <el-table-column prop="count" label="数量" width="90" align="right">
            <template #default="{ row }">{{ formatInt(row.count) }}</template>
          </el-table-column>
          <el-table-column label="占比" min-width="160">
            <template #default="{ row }">
              <el-progress :percentage="ratio(row.count)" :stroke-width="10" :show-text="false" />
            </template>
          </el-table-column>
        </el-table>
      </div>

      <div class="page-card">
        <div class="card-title">
          <span>最近失败的下行</span>
        </div>
        <el-empty v-if="!sideLoading && failedOutbound.length === 0" description="没有失败的下行" :image-size="72" />
        <el-table v-else :data="failedOutbound" size="small" empty-text="—">
          <el-table-column prop="idempotency_key" label="key" min-width="150" show-overflow-tooltip>
            <template #default="{ row }">
              <span class="mono">{{ truncate(row.idempotency_key, 22) }}</span>
            </template>
          </el-table-column>
          <el-table-column prop="chat_id" label="群" width="130">
            <template #default="{ row }">
              <el-button link type="primary" class="mono" @click="goInboxByChat(row.chat_id)">{{ row.chat_id }}</el-button>
            </template>
          </el-table-column>
          <el-table-column label="错误" min-width="200">
            <template #default="{ row }">
              <el-tooltip v-if="row.last_error" :content="row.last_error" placement="top">
                <span class="muted">{{ truncate(row.last_error, 40) }}</span>
              </el-tooltip>
              <span v-else class="muted">—</span>
            </template>
          </el-table-column>
          <el-table-column label="更新时间" width="160">
            <template #default="{ row }">
              <span class="mono">{{ formatTime(row.updated_at) }}</span>
            </template>
          </el-table-column>
        </el-table>
      </div>
    </div>

    <div class="page-card">
      <div class="card-title">
        <span>最新未解决工单</span>
        <el-button link type="primary" @click="router.push('/tickets')">全部 →</el-button>
      </div>
      <el-empty v-if="!sideLoading && openTickets.length === 0" description="没有未解决工单" :image-size="72" />
      <el-table v-else :data="openTickets" size="small" empty-text="—">
        <el-table-column label="创建时间" width="160">
          <template #default="{ row }">
            <span class="mono">{{ formatTime(row.created_at) }}</span>
          </template>
        </el-table-column>
        <el-table-column label="群" min-width="200">
          <template #default="{ row }">
            <el-button link type="primary" @click="goInboxByChat(row.chat_id)">
              {{ row.chat_title || row.chat_id }}
            </el-button>
            <span class="muted mono"> {{ row.chat_id }}</span>
          </template>
        </el-table-column>
        <el-table-column prop="reason" label="原因" min-width="160" show-overflow-tooltip />
        <el-table-column label="单号" min-width="140">
          <template #default="{ row }">
            <span class="mono">{{ row.number || '—' }}</span>
          </template>
        </el-table-column>
        <el-table-column label="发送人" width="130" show-overflow-tooltip>
          <template #default="{ row }">{{ row.sender_name || '—' }}</template>
        </el-table-column>
      </el-table>
    </div>
  </div>
</template>

<style scoped>
.kill-alert {
  margin-bottom: 14px;
}

.runtime-grid {
  margin-bottom: 14px;
}

.trx-panel {
  margin-bottom: 14px;
}

.trx-panel__head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 12px;
}

.trx-panel__head p {
  margin: 4px 0 0;
  font-size: 13px;
}

.trx-panel__actions {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}

.trx-panel__feats {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
  margin-top: 12px;
}

.feat-chip {
  margin: 0;
}

.two-col {
  display: grid;
  grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
  gap: 14px;
  margin-top: 14px;
}

.two-col > .page-card {
  margin-top: 0;
}

.card-title {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 10px;
  font-size: 14px;
  font-weight: 600;
  color: #303133;
}

.card-title .muted {
  font-weight: 400;
  font-size: 12px;
}

.value.is-warn {
  color: var(--el-color-warning);
}

.value.is-danger {
  color: var(--el-color-danger);
}
</style>
