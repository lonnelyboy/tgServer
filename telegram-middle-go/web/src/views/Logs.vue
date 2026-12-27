<script setup lang="ts">
// 消息日志（docs/05 §3.7）：筛选 chat_id / account_id / status / reason / 时间范围（默认近 24h）/ page_size；
// 行展开看 user_text 全文、command_sent、bot_reply_text、final_reply、model_used、prompt_version、image_meta、ai_raw_json。
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import * as adminApi from '@/api/admin'
import type { LogRow } from '@/types/admin'
import { LOG_STATUSES } from '@/types/admin'
import { formatLogTime, formatTime, truncate } from '@/utils/format'
import PageHeader from '@/components/PageHeader.vue'
import StatusTag from '@/components/StatusTag.vue'
import JsonBlock from '@/components/JsonBlock.vue'

const route = useRoute()
const router = useRouter()

/** 默认近 24h */
function defaultRange(): [Date, Date] {
  const now = new Date()
  return [new Date(now.getTime() - 24 * 3600 * 1000), now]
}

const filters = reactive({
  chat_id: '',
  account_id: '',
  status: '',
  reason: '',
  anchor_msg_id: '',
  range: defaultRange() as [Date, Date] | null,
  page: 1,
  page_size: 50,
})

const rows = ref<LogRow[]>([])
const total = ref(0)
const loading = ref(false)

const TOO_MANY = 10_000

const tooMany = computed(() => total.value > TOO_MANY)

function queryFromRoute(): void {
  const chatId = route.query.chat_id
  const anchor = route.query.anchor_msg_id
  if (typeof chatId === 'string' && chatId.trim() !== '') filters.chat_id = chatId.trim()
  if (typeof anchor === 'string' && anchor.trim() !== '') filters.anchor_msg_id = anchor.trim()
}

async function load(): Promise<void> {
  loading.value = true
  try {
    const [from, to] = filters.range ?? []
    const res = await adminApi.listLogs({
      chat_id: filters.chat_id.trim() || undefined,
      account_id: filters.account_id.trim() || undefined,
      status: filters.status || undefined,
      reason: filters.reason.trim() || undefined,
      anchor_msg_id: filters.anchor_msg_id.trim() || undefined,
      from: from ? from.toISOString() : undefined,
      to: to ? to.toISOString() : undefined,
      page: filters.page,
      page_size: filters.page_size,
    })
    rows.value = res.items ?? []
    total.value = res.total ?? 0
  } finally {
    loading.value = false
  }
}

onMounted(() => {
  queryFromRoute()
  void load()
})

// 从工单页 / 总览页跳转时（同一路由不同 query）刷新
watch(
  () => route.query,
  (q) => {
    if (route.path !== '/logs') return
    const chatId = typeof q.chat_id === 'string' ? q.chat_id : ''
    const anchor = typeof q.anchor_msg_id === 'string' ? q.anchor_msg_id : ''
    if (!chatId && !anchor) return
    filters.chat_id = chatId
    filters.anchor_msg_id = anchor
    filters.page = 1
    void load()
  },
)

function search(): void {
  filters.page = 1
  void load()
}

function resetFilters(): void {
  filters.chat_id = ''
  filters.account_id = ''
  filters.status = ''
  filters.reason = ''
  filters.anchor_msg_id = ''
  filters.range = defaultRange()
  filters.page = 1
  if (Object.keys(route.query).length > 0) {
    void router.replace({ path: '/logs' })
  }
  void load()
}

function onPageChange(page: number): void {
  filters.page = page
  void load()
}

function onSizeChange(size: number): void {
  filters.page_size = size
  filters.page = 1
  void load()
}

function onRangeChange(): void {
  filters.page = 1
  void load()
}

const STATUS_OPTIONS = LOG_STATUSES

function isFailed(row: LogRow): boolean {
  return row.status === 'FAILED' || row.status === 'TIMEOUT'
}
</script>

<template>
  <div class="page">
    <PageHeader title="消息日志" subtitle="TRX 排障：看 status/reason（如 group_disabled、support_already_handled）、command_sent=/trx、bot 回包">
      <template #actions>
        <el-button :loading="loading" @click="load">刷新</el-button>
      </template>
    </PageHeader>

    <div class="page-card">
      <div class="toolbar">
        <el-input v-model="filters.chat_id" placeholder="chat_id" clearable style="width: 160px" class="mono"
          @keydown.enter="search" @clear="search" />
        <el-input v-model="filters.account_id" placeholder="account_id" clearable style="width: 150px" class="mono"
          @keydown.enter="search" @clear="search" />
        <el-select v-model="filters.status" placeholder="全部状态" clearable style="width: 150px" @change="search">
          <el-option v-for="s in STATUS_OPTIONS" :key="s" :label="s" :value="s" />
        </el-select>
        <el-input v-model="filters.reason" placeholder="reason（模糊）" clearable style="width: 170px"
          @keydown.enter="search" @clear="search" />
        <el-input v-model="filters.anchor_msg_id" placeholder="anchor_msg_id" clearable style="width: 150px" class="mono"
          @keydown.enter="search" @clear="search" />
        <el-date-picker v-model="filters.range" type="datetimerange" range-separator="→" start-placeholder="开始时间"
          end-placeholder="结束时间" :clearable="true" style="width: 360px" @change="onRangeChange" />
        <el-button type="primary" @click="search">查询</el-button>
        <el-button @click="resetFilters">重置</el-button>
        <span class="spacer" />
        <el-select v-model="filters.page_size" style="width: 110px" @change="onSizeChange">
          <el-option :value="20" label="20 条/页" />
          <el-option :value="50" label="50 条/页" />
          <el-option :value="100" label="100 条/页" />
        </el-select>
      </div>

      <el-alert v-if="tooMany" type="warning" :closable="false" show-icon class="mb-12"
        title="结果超过 1 万条，请缩小时间范围或增加筛选条件，否则翻页会很慢。" />

      <span class="muted mono total-hint">共 {{ total }} 条</span>

      <el-table v-loading="loading" :data="rows" row-key="id" size="small" empty-text="没有匹配的日志">
        <el-table-column type="expand">
          <template #default="{ row }">
            <div class="expand">
              <dl class="detail-grid">
                <dt>id</dt>
                <dd class="mono">{{ row.id }}</dd>
                <dt>task_id</dt>
                <dd class="mono break-all">{{ row.task_id || '—' }}</dd>
                <dt>batch_id</dt>
                <dd class="mono break-all">{{ row.batch_id || '—' }}</dd>
                <dt>user_id</dt>
                <dd class="mono">{{ row.user_id }}</dd>
                <dt>from_bot</dt>
                <dd>{{ row.from_bot ? '是' : '否' }}</dd>
                <dt>model_used</dt>
                <dd class="mono">{{ row.model_used || '—' }}</dd>
                <dt>prompt_version</dt>
                <dd class="mono">{{ row.prompt_version || '—' }}</dd>
                <dt>latency_ms</dt>
                <dd class="mono">{{ row.latency_ms }} ms</dd>
                <dt>发送时间</dt>
                <dd class="mono">{{ formatLogTime(row.msg_ts_ms, row.created_at) }}</dd>
                <dt>入库时间</dt>
                <dd class="mono">{{ formatTime(row.created_at) }}</dd>
              </dl>

              <h4 class="detail-title">user_text</h4>
              <pre class="pre-block">{{ row.user_text || '（空）' }}</pre>

              <h4 class="detail-title">command_sent</h4>
              <pre class="pre-block">{{ row.command_sent || '（无）' }}</pre>

              <h4 class="detail-title">bot_reply_text</h4>
              <pre class="pre-block">{{ row.bot_reply_text || '（无）' }}</pre>

              <h4 class="detail-title">final_reply</h4>
              <pre class="pre-block">{{ row.final_reply || '（无）' }}</pre>

              <h4 class="detail-title">image_meta</h4>
              <JsonBlock :value="row.image_meta" empty="（无）" />

              <el-collapse class="raw-collapse">
                <el-collapse-item title="ai_raw_json（点击展开）" name="raw">
                  <JsonBlock :value="row.ai_raw_json" empty="（无）" tall />
                </el-collapse-item>
              </el-collapse>
            </div>
          </template>
        </el-table-column>
        <el-table-column label="发送时间" width="160">
          <template #default="{ row }">
            <span class="mono">{{ formatLogTime(row.msg_ts_ms, row.created_at) }}</span>
          </template>
        </el-table-column>
        <el-table-column label="群" width="140">
          <template #default="{ row }">
            <router-link class="mono" :to="{ path: '/logs', query: { chat_id: String(row.chat_id) } }">
              {{ row.chat_id }}
            </router-link>
          </template>
        </el-table-column>
        <el-table-column label="账号" width="120">
          <template #default="{ row }">
            <span class="mono">{{ row.account_id || '—' }}</span>
          </template>
        </el-table-column>
        <el-table-column label="tier" width="110">
          <template #default="{ row }">
            <StatusTag :value="row.tier_used" kind="tier" />
          </template>
        </el-table-column>
        <el-table-column label="状态" width="150">
          <template #default="{ row }">
            <StatusTag :value="row.status" kind="log" />
          </template>
        </el-table-column>
        <el-table-column label="reason" width="140" show-overflow-tooltip>
          <template #default="{ row }">
            <span :class="{ 'text-danger': isFailed(row as LogRow) }">{{ row.reason || '—' }}</span>
          </template>
        </el-table-column>
        <el-table-column label="user_text" min-width="200">
          <template #default="{ row }">
            <el-tooltip :content="row.user_text || '（空）'" placement="top" :disabled="!row.user_text">
              <span>{{ truncate(row.user_text, 60) || '—' }}</span>
            </el-tooltip>
          </template>
        </el-table-column>
        <el-table-column label="final_reply" min-width="200">
          <template #default="{ row }">
            <el-tooltip :content="row.final_reply || '（空）'" placement="top" :disabled="!row.final_reply">
              <span>{{ truncate(row.final_reply, 60) || '—' }}</span>
            </el-tooltip>
          </template>
        </el-table-column>
        <el-table-column label="耗时" width="90" align="right">
          <template #default="{ row }">
            <span class="mono">{{ row.latency_ms }} ms</span>
          </template>
        </el-table-column>
      </el-table>

      <div class="pager">
        <el-pagination :current-page="filters.page" :page-size="filters.page_size" :total="total"
          layout="total, prev, pager, next, jumper" :pager-count="7" @current-change="onPageChange" />
      </div>
    </div>
  </div>
</template>

<style scoped>
.mb-12 {
  margin-bottom: 12px;
}

.total-hint {
  display: inline-block;
  margin-bottom: 8px;
}

.expand {
  padding: 6px 18px 16px;
}

.detail-title {
  margin: 14px 0 6px;
  font-size: 12px;
  color: #909399;
  font-weight: 500;
}

.raw-collapse {
  margin-top: 14px;
}

.text-danger {
  color: var(--el-color-danger);
}
</style>
