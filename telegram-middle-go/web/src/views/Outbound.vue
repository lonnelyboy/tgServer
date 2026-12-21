<script setup lang="ts">
// 下行队列（docs/05 §3.8）：state / account_id / chat_id 筛选；行展开 payload；
// FAILED → 重试（重置 PENDING），DISPATCHED → 释放租约（同一个 retry 接口）。
import { onMounted, reactive, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import * as adminApi from '@/api/admin'
import type { OutboundRow } from '@/types/admin'
import { OUTBOUND_STATES } from '@/types/admin'
import { formatTime, truncate } from '@/utils/format'
import PageHeader from '@/components/PageHeader.vue'
import StatusTag from '@/components/StatusTag.vue'
import JsonBlock from '@/components/JsonBlock.vue'

const rows = ref<OutboundRow[]>([])
const total = ref(0)
const loading = ref(false)

const filters = reactive({
  state: '',
  account_id: '',
  chat_id: '',
  page: 1,
  page_size: 50,
})

async function load(): Promise<void> {
  loading.value = true
  try {
    const res = await adminApi.listOutbound({
      state: filters.state || undefined,
      account_id: filters.account_id.trim() || undefined,
      chat_id: filters.chat_id.trim() || undefined,
      page: filters.page,
      page_size: filters.page_size,
    })
    rows.value = res.items ?? []
    total.value = res.total ?? 0
  } finally {
    loading.value = false
  }
}

onMounted(load)

function search(): void {
  filters.page = 1
  void load()
}

function resetFilters(): void {
  filters.state = ''
  filters.account_id = ''
  filters.chat_id = ''
  filters.page = 1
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

const retrying = ref<Set<string>>(new Set())

async function retry(row: OutboundRow): Promise<void> {
  const isRelease = row.state === 'DISPATCHED'
  try {
    await ElMessageBox.confirm(
      isRelease
        ? '释放该行的租约（lease_until 置为过期），让调度器/回查回收后重新发送？'
        : '把该行重置为 PENDING（attempts=0，next_run_at=now），立即重新排队发送？',
      isRelease ? '释放租约' : '重试下行',
      { confirmButtonText: isRelease ? '释放租约' : '重试', cancelButtonText: '取消', type: 'warning' },
    )
  } catch {
    return
  }
  retrying.value.add(row.idempotency_key)
  try {
    const res = await adminApi.retryOutbound(row.idempotency_key)
    ElMessage.success(`已处理，新状态：${res.state ?? '—'}`)
    await load()
  } finally {
    retrying.value.delete(row.idempotency_key)
  }
}

function canRetry(row: OutboundRow): boolean {
  return row.state === 'FAILED' || row.state === 'DISPATCHED'
}
</script>

<template>
  <div class="page">
    <PageHeader title="下行队列" subtitle="发送任务队列表：失败重试 / 释放租约">
      <template #actions>
        <el-button :loading="loading" @click="load">刷新</el-button>
      </template>
    </PageHeader>

    <div class="page-card">
      <div class="toolbar">
        <el-select v-model="filters.state" placeholder="全部状态" clearable style="width: 180px" @change="search">
          <el-option v-for="s in OUTBOUND_STATES" :key="s" :label="s" :value="s" />
        </el-select>
        <el-input v-model="filters.account_id" placeholder="account_id" clearable style="width: 160px" class="mono"
          @keydown.enter="search" @clear="search" />
        <el-input v-model="filters.chat_id" placeholder="chat_id" clearable style="width: 160px" class="mono"
          @keydown.enter="search" @clear="search" />
        <el-button type="primary" @click="search">查询</el-button>
        <el-button @click="resetFilters">重置</el-button>
        <span class="spacer" />
        <span class="muted mono">共 {{ total }} 条</span>
      </div>

      <el-table v-loading="loading" :data="rows" row-key="id" size="small" empty-text="没有匹配的下行任务">
        <el-table-column type="expand">
          <template #default="{ row }">
            <div class="expand">
              <dl class="detail-grid">
                <dt>id</dt>
                <dd class="mono">{{ row.id }}</dd>
                <dt>task_id</dt>
                <dd class="mono break-all">{{ row.task_id || '—' }}</dd>
                <dt>topic_root_id</dt>
                <dd class="mono">{{ row.topic_root_id }}</dd>
                <dt>lease_until</dt>
                <dd class="mono">{{ formatTime(row.lease_until) }}</dd>
                <dt>created_at</dt>
                <dd class="mono">{{ formatTime(row.created_at) }}</dd>
              </dl>
              <h4 class="detail-title">payload</h4>
              <JsonBlock :value="row.payload" />
            </div>
          </template>
        </el-table-column>
        <el-table-column label="idempotency_key" min-width="210" show-overflow-tooltip>
          <template #default="{ row }">
            <span class="mono">{{ row.idempotency_key }}</span>
          </template>
        </el-table-column>
        <el-table-column prop="action_type" label="动作" width="130" show-overflow-tooltip />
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
        <el-table-column label="回复消息" width="120">
          <template #default="{ row }">
            <span class="mono">{{ row.reply_to_msg_id || '—' }}</span>
          </template>
        </el-table-column>
        <el-table-column label="状态" width="170">
          <template #default="{ row }">
            <StatusTag :value="row.state" kind="outbound" />
          </template>
        </el-table-column>
        <el-table-column label="尝试" width="86" align="center">
          <template #default="{ row }">
            <span class="mono">{{ row.attempts }}/{{ row.max_attempts }}</span>
          </template>
        </el-table-column>
        <el-table-column label="sent_msg_id" width="120">
          <template #default="{ row }">
            <span class="mono">{{ row.sent_msg_id ?? '—' }}</span>
          </template>
        </el-table-column>
        <el-table-column label="last_error" min-width="200">
          <template #default="{ row }">
            <el-tooltip v-if="row.last_error" :content="row.last_error" placement="top">
              <span class="text-danger">{{ truncate(row.last_error, 40) }}</span>
            </el-tooltip>
            <span v-else class="muted">—</span>
          </template>
        </el-table-column>
        <el-table-column label="next_run_at" width="160">
          <template #default="{ row }">
            <span class="mono">{{ formatTime(row.next_run_at) }}</span>
          </template>
        </el-table-column>
        <el-table-column label="updated_at" width="160">
          <template #default="{ row }">
            <span class="mono">{{ formatTime(row.updated_at) }}</span>
          </template>
        </el-table-column>
        <el-table-column label="操作" width="120" fixed="right">
          <template #default="{ row }">
            <el-button v-if="canRetry(row as OutboundRow)" link type="primary" :loading="retrying.has(row.idempotency_key)"
              @click="retry(row as OutboundRow)">
              {{ row.state === 'FAILED' ? '重试' : '释放租约' }}
            </el-button>
            <span v-else class="muted">—</span>
          </template>
        </el-table-column>
      </el-table>

      <div class="pager">
        <el-pagination :current-page="filters.page" :page-size="filters.page_size" :total="total"
          :page-sizes="[20, 50, 100, 200]" layout="total, sizes, prev, pager, next, jumper"
          @current-change="onPageChange" @size-change="onSizeChange" />
      </div>
    </div>
  </div>
</template>

<style scoped>
.expand {
  padding: 6px 18px 16px;
}

.detail-title {
  margin: 14px 0 6px;
  font-size: 12px;
  color: #909399;
  font-weight: 500;
}

.text-danger {
  color: var(--el-color-danger);
}
</style>
