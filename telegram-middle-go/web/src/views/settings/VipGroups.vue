<script setup lang="ts">
// VIP 群（docs/05 §3.5）：GET /admin/vip-groups → tag 列表 + 批量添加（逗号/换行）+ 删除。
import { computed, onMounted, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import * as adminApi from '@/api/admin'
import { parseChatIds } from '@/utils/format'
import PageHeader from '@/components/PageHeader.vue'

const ids = ref<number[]>([])
const version = ref<number | null>(null)
const loading = ref(false)
const saving = ref(false)
const addInput = ref('')
const removing = ref<number | null>(null)

async function load(): Promise<void> {
  loading.value = true
  try {
    const res = await adminApi.getVipGroups()
    ids.value = res.chat_ids ?? []
    version.value = res.version ?? null
  } finally {
    loading.value = false
  }
}

onMounted(load)

const pendingPreview = computed(() => {
  const { ids: parsed, invalid } = parseChatIds(addInput.value)
  const existing = new Set(ids.value)
  const added = parsed.filter((id) => !existing.has(id))
  const dup = parsed.filter((id) => existing.has(id))
  return { parsed, invalid, added, dup }
})

async function add(): Promise<void> {
  const { added, invalid } = pendingPreview.value
  if (invalid.length > 0) {
    ElMessage.warning(`以下不是合法 chat_id：${invalid.slice(0, 5).join('、')}`)
    return
  }
  if (added.length === 0) {
    ElMessage.warning('没有需要新增的 chat_id')
    return
  }
  saving.value = true
  try {
    const res = await adminApi.addVipGroups(added)
    ids.value = res.chat_ids ?? ids.value
    version.value = res.meta?.version ?? version.value
    addInput.value = ''
    ElMessage.success(`已新增 ${added.length} 个 VIP 群`)
    await load()
  } finally {
    saving.value = false
  }
}

async function remove(chatId: number): Promise<void> {
  try {
    await ElMessageBox.confirm(`把 ${chatId} 移出 VIP 群？该群之后按 NORMAL 汇率/费率处理。`, '移出 VIP', {
      confirmButtonText: '移出',
      cancelButtonText: '取消',
      type: 'warning',
    })
  } catch {
    return
  }
  removing.value = chatId
  try {
    const res = await adminApi.removeVipGroup(chatId)
    ids.value = res.chat_ids ?? ids.value.filter((id) => id !== chatId)
    version.value = res.meta?.version ?? version.value
    ElMessage.success('已移出 VIP')
    await load()
  } finally {
    removing.value = null
  }
}
</script>

<template>
  <div v-loading="loading">
    <PageHeader title="VIP 群" :subtitle="`共 ${ids.length} 个${version !== null ? ` · 设置版本 ${version}` : ''}`">
      <template #actions>
        <el-button @click="load">刷新</el-button>
      </template>
    </PageHeader>

    <div class="page-card">
      <h4 class="section-title">批量添加</h4>
      <div class="add-row">
        <el-input v-model="addInput" type="textarea" :rows="3" class="mono"
          placeholder="chat_id，支持逗号 / 换行 / 空格分隔批量粘贴，例如：&#10;-1001234567890, -1009876543210" />
        <div class="add-side">
          <el-button type="primary" :loading="saving" class="add-btn" @click="add">添加到 VIP</el-button>
          <div class="muted small">
            待新增 <strong>{{ pendingPreview.added.length }}</strong> 个
            <template v-if="pendingPreview.dup.length > 0">（{{ pendingPreview.dup.length }} 个已存在）</template>
          </div>
          <div v-if="pendingPreview.invalid.length > 0" class="text-danger small">
            非法：{{ pendingPreview.invalid.slice(0, 5).join('、') }}
          </div>
        </div>
      </div>

      <h4 class="section-title">当前 VIP 群</h4>
      <el-empty v-if="ids.length === 0" description="还没有 VIP 群（全部按 NORMAL 处理）" :image-size="72" />
      <div v-else class="tag-list">
        <el-tag v-for="id in ids" :key="id" class="vip-tag mono" size="large" :closable="removing !== id"
          :disable-transitions="true" @close="remove(id)">
          {{ id }}
        </el-tag>
      </div>
    </div>
  </div>
</template>

<style scoped>
.section-title {
  margin: 0 0 10px;
  font-size: 14px;
  font-weight: 600;
  color: #303133;
}

.section-title:not(:first-child) {
  margin-top: 24px;
}

.add-row {
  display: flex;
  gap: 14px;
  align-items: stretch;
}

.add-row .el-textarea {
  flex: 1;
}

.add-side {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 8px;
  min-width: 180px;
}

.add-btn {
  width: 100%;
}

.small {
  font-size: 12px;
}

.text-danger {
  color: var(--el-color-danger);
}

.tag-list {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}

.vip-tag {
  font-size: 13px;
}
</style>
