<script setup lang="ts">
// 审计（docs/05 §3.9）：GET /v1/admin/audit?page=&page_size=50&action=；只读，detail 可展开。
import { onMounted, reactive, ref } from 'vue'
import * as adminApi from '@/api/admin'
import type { AuditItem } from '@/types/admin'
import { formatTime, truncate } from '@/utils/format'
import PageHeader from '@/components/PageHeader.vue'
import JsonBlock from '@/components/JsonBlock.vue'

const rows = ref<AuditItem[]>([])
const total = ref(0)
const loading = ref(false)

const filters = reactive({
  action: '',
  page: 1,
  page_size: 50,
})

async function load(): Promise<void> {
  loading.value = true
  try {
    const res = await adminApi.listAudit({
      action: filters.action.trim() || undefined,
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

function onPageChange(page: number): void {
  filters.page = page
  void load()
}

function onSizeChange(size: number): void {
  filters.page_size = size
  filters.page = 1
  void load()
}

function detailSummary(detail: unknown): string {
  if (detail === null || detail === undefined) return '—'
  if (typeof detail === 'string') return truncate(detail, 80)
  try {
    return truncate(JSON.stringify(detail), 80)
  } catch {
    return '—'
  }
}

function isExpandable(detail: unknown): boolean {
  return detail !== null && detail !== undefined && typeof detail !== 'string'
}
</script>

<template>
  <div class="page">
    <PageHeader title="审计" subtitle="tg_settings_audit 全量分页（只读）">
      <template #actions>
        <el-button :loading="loading" @click="load">刷新</el-button>
      </template>
    </PageHeader>

    <div class="page-card">
      <div class="toolbar">
        <el-input v-model="filters.action" placeholder="action（如 rates.update）" clearable style="width: 240px"
          class="mono" @keydown.enter="search" @clear="search" />
        <el-button type="primary" @click="search">查询</el-button>
        <el-button @click="filters.action = ''; search()">重置</el-button>
        <span class="spacer" />
        <span class="muted mono">共 {{ total }} 条</span>
      </div>

      <el-table v-loading="loading" :data="rows" row-key="id" size="small" empty-text="暂无审计记录">
        <el-table-column type="expand">
          <template #default="{ row }">
            <div class="expand">
              <JsonBlock :value="row.detail" empty="（无 detail）" />
            </div>
          </template>
        </el-table-column>
        <el-table-column label="时间" width="170">
          <template #default="{ row }">
            <span class="mono">{{ formatTime(row.created_at) }}</span>
          </template>
        </el-table-column>
        <el-table-column prop="actor" label="操作人" width="130">
          <template #default="{ row }">
            <span class="mono">{{ row.actor || '—' }}</span>
          </template>
        </el-table-column>
        <el-table-column prop="action" label="动作" width="180">
          <template #default="{ row }">
            <span class="mono">{{ row.action }}</span>
          </template>
        </el-table-column>
        <el-table-column label="detail" min-width="420">
          <template #default="{ row }">
            <span class="mono muted" :title="isExpandable(row.detail) ? '展开行查看完整 JSON' : ''">
              {{ detailSummary(row.detail) }}
            </span>
          </template>
        </el-table-column>
        <el-table-column prop="id" label="id" width="90" align="right">
          <template #default="{ row }">
            <span class="mono">{{ row.id }}</span>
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
</style>
