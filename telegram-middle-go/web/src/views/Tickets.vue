<script setup lang="ts">
// 工单（docs/05 §3.6）：未解决 / 已解决两个 tab；
// GET /v1/admin/tickets?resolved=&chat_id=&reason=&page=&page_size=；标记已解决 POST /admin/tickets/:id/resolve。
import { computed, onMounted, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { ElMessage, ElMessageBox } from 'element-plus'
import * as adminApi from '@/api/admin'
import type { Ticket } from '@/types/admin'
import { formatTime } from '@/utils/format'
import { copyText } from '@/utils/clipboard'
import PageHeader from '@/components/PageHeader.vue'

const router = useRouter()

const tab = ref<'open' | 'resolved'>('open')
const rows = ref<Ticket[]>([])
const total = ref(0)
const loading = ref(false)

const filters = reactive({
  chat_id: '',
  reason: '',
  page: 1,
  page_size: 20,
})

const drawerVisible = ref(false)
const drawerTicket = ref<Ticket | null>(null)

async function load(): Promise<void> {
  loading.value = true
  try {
    const res = await adminApi.listTickets({
      resolved: tab.value === 'open' ? false : true,
      chat_id: filters.chat_id.trim() || undefined,
      reason: filters.reason.trim() || undefined,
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
  filters.chat_id = ''
  filters.reason = ''
  filters.page = 1
  void load()
}

function switchTab(): void {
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

async function resolve(row: Ticket): Promise<void> {
  try {
    await ElMessageBox.confirm(`把工单 #${row.ticket_id}（群 ${row.chat_id}）标记为已解决？`, '确认解决', {
      confirmButtonText: '标记已解决',
      cancelButtonText: '取消',
      type: 'info',
    })
  } catch {
    return
  }
  await adminApi.resolveTicket(row.ticket_id)
  ElMessage.success('已标记为已解决')
  await load()
}

function viewLogs(row: Ticket): void {
  void router.push({
    path: '/logs',
    query: { chat_id: String(row.chat_id), anchor_msg_id: String(row.anchor_msg_id) },
  })
}

async function copyTaskId(row: Ticket): Promise<void> {
  const ok = await copyText(row.task_id)
  if (ok) ElMessage.success('task_id 已复制')
  else ElMessage.warning('复制失败，请手动复制')
}

function openDetail(row: Ticket): void {
  drawerTicket.value = row
  drawerVisible.value = true
}

const emptyText = computed(() => (tab.value === 'open' ? '没有未解决工单' : '没有已解决工单'))
</script>

<template>
  <div class="page">
    <PageHeader title="工单" subtitle="人工介入记录：未解决 / 已解决">
      <template #actions>
        <el-button :loading="loading" @click="load">刷新</el-button>
      </template>
    </PageHeader>

    <div class="page-card">
      <el-tabs v-model="tab" @tab-change="switchTab">
        <el-tab-pane label="未解决" name="open" />
        <el-tab-pane label="已解决" name="resolved" />
      </el-tabs>

      <div class="toolbar">
        <el-input v-model="filters.chat_id" placeholder="chat_id" clearable style="width: 180px" class="mono"
          @keydown.enter="search" @clear="search" />
        <el-input v-model="filters.reason" placeholder="原因（模糊）" clearable style="width: 200px"
          @keydown.enter="search" @clear="search" />
        <el-button type="primary" @click="search">查询</el-button>
        <el-button @click="resetFilters">重置</el-button>
        <span class="spacer" />
        <span class="muted mono">共 {{ total }} 条</span>
      </div>

      <el-table v-loading="loading" :data="rows" row-key="ticket_id" size="small" :empty-text="emptyText">
        <el-table-column label="创建时间" width="160">
          <template #default="{ row }">
            <span class="mono">{{ formatTime(row.created_at) }}</span>
          </template>
        </el-table-column>
        <el-table-column label="群" min-width="210">
          <template #default="{ row }">
            <el-button link type="primary" @click="viewLogs(row as Ticket)">{{ row.chat_title || row.chat_id }}</el-button>
            <div class="muted mono">{{ row.chat_id }}</div>
          </template>
        </el-table-column>
        <el-table-column prop="reason" label="原因" min-width="150" show-overflow-tooltip />
        <el-table-column label="单号" min-width="140">
          <template #default="{ row }">
            <span class="mono">{{ row.number || '—' }}</span>
          </template>
        </el-table-column>
        <el-table-column label="发送人" width="120" show-overflow-tooltip>
          <template #default="{ row }">{{ row.sender_name || '—' }}</template>
        </el-table-column>
        <el-table-column label="anchor_msg_id" width="150">
          <template #default="{ row }">
            <span class="mono">{{ row.anchor_msg_id }}</span>
          </template>
        </el-table-column>
        <el-table-column label="task_id" min-width="190" show-overflow-tooltip>
          <template #default="{ row }">
            <span class="mono">{{ row.task_id || '—' }}</span>
          </template>
        </el-table-column>
        <el-table-column label="解决人" width="110">
          <template #default="{ row }">
            <span class="mono">{{ row.resolved_by || '—' }}</span>
            <div v-if="row.resolved_at" class="muted mono">{{ formatTime(row.resolved_at) }}</div>
          </template>
        </el-table-column>
        <el-table-column label="操作" width="220" fixed="right">
          <template #default="{ row }">
            <el-button link type="primary" @click="openDetail(row as Ticket)">详情</el-button>
            <el-button link type="primary" @click="viewLogs(row as Ticket)">查看日志</el-button>
            <el-button link type="primary" @click="copyTaskId(row as Ticket)">复制 task_id</el-button>
            <el-button v-if="!row.resolved" link type="success" @click="resolve(row as Ticket)">标记已解决</el-button>
          </template>
        </el-table-column>
      </el-table>

      <div class="pager">
        <el-pagination :current-page="filters.page" :page-size="filters.page_size" :total="total"
          :page-sizes="[20, 50, 100]" layout="total, sizes, prev, pager, next, jumper"
          @current-change="onPageChange" @size-change="onSizeChange" />
      </div>
    </div>

    <el-drawer v-model="drawerVisible" :title="`工单 #${drawerTicket?.ticket_id ?? ''}`" size="520px">
      <template v-if="drawerTicket">
        <dl class="detail-grid">
          <dt>创建时间</dt>
          <dd class="mono">{{ formatTime(drawerTicket.created_at) }}</dd>
          <dt>状态</dt>
          <dd>{{ drawerTicket.resolved ? `已解决（${drawerTicket.resolved_by || '—'}）` : '未解决' }}</dd>
          <dt>解决时间</dt>
          <dd class="mono">{{ drawerTicket.resolved_at ? formatTime(drawerTicket.resolved_at) : '—' }}</dd>
          <dt>群</dt>
          <dd>
            {{ drawerTicket.chat_title || '—' }}
            <span class="muted mono">({{ drawerTicket.chat_id }})</span>
          </dd>
          <dt>原因</dt>
          <dd>{{ drawerTicket.reason || '—' }}</dd>
          <dt>单号</dt>
          <dd class="mono">{{ drawerTicket.number || '—' }}</dd>
          <dt>发送人</dt>
          <dd>{{ drawerTicket.sender_name || '—' }}</dd>
          <dt>anchor_msg_id</dt>
          <dd class="mono">{{ drawerTicket.anchor_msg_id }}</dd>
          <dt>task_id</dt>
          <dd class="mono break-all">{{ drawerTicket.task_id || '—' }}</dd>
        </dl>

        <h4 class="detail-title">detail</h4>
        <pre class="pre-block is-tall">{{ drawerTicket.detail || '（空）' }}</pre>

        <div class="drawer-actions">
          <el-button @click="viewLogs(drawerTicket)">查看日志</el-button>
          <el-button v-if="!drawerTicket.resolved" type="success" @click="resolve(drawerTicket)">
            标记已解决
          </el-button>
        </div>
      </template>
    </el-drawer>
  </div>
</template>

<style scoped>
.detail-title {
  margin: 18px 0 8px;
  font-size: 13px;
  color: #909399;
  font-weight: 500;
}

.drawer-actions {
  display: flex;
  gap: 10px;
  margin-top: 18px;
}
</style>
