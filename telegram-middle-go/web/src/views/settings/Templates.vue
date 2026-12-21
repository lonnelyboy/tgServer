<script setup lang="ts">
// 话术模板（docs/05 §3.5）：GET /admin/reply-templates → {templates:[{key,text,source,updated_at,updated_by}], version}；
// PUT /admin/reply-templates/:key 保存覆盖；GET 单条只读查看；「恢复默认」= DELETE（P2 可选，后端未实现时给出可读提示）。
import { computed, onMounted, reactive, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import * as adminApi from '@/api/admin'
import type { ReplyTemplateItem } from '@/types/admin'
import { formatTime, truncate } from '@/utils/format'
import PageHeader from '@/components/PageHeader.vue'
import StatusTag from '@/components/StatusTag.vue'
import { toApiError } from '@/api/http'

const rows = ref<ReplyTemplateItem[]>([])
const version = ref<number | null>(null)
const loading = ref(false)
const keyword = ref('')

const filtered = computed(() => {
  const q = keyword.value.trim().toLowerCase()
  if (!q) return rows.value
  return rows.value.filter((r) => r.key.toLowerCase().includes(q) || r.text.toLowerCase().includes(q))
})

async function load(): Promise<void> {
  loading.value = true
  try {
    const res = await adminApi.listReplyTemplates()
    rows.value = res.templates ?? []
    version.value = res.version ?? null
  } finally {
    loading.value = false
  }
}

onMounted(load)

// ---------------- 编辑 ----------------

const dialogVisible = ref(false)
const dialogLoading = ref(false)
const dialogSaving = ref(false)
const editing = reactive({
  key: '',
  text: '',
  source: 'pack' as ReplyTemplateItem['source'],
  readOnly: false,
})

async function openEdit(row: ReplyTemplateItem, readOnly = false): Promise<void> {
  dialogVisible.value = true
  dialogLoading.value = true
  editing.key = row.key
  editing.text = row.text
  editing.source = row.source
  editing.readOnly = readOnly
  try {
    const res = await adminApi.getReplyTemplate(row.key)
    if (typeof res.text === 'string') editing.text = res.text
  } catch {
    // 读取失败时保留列表数据
  } finally {
    dialogLoading.value = false
  }
}

async function save(): Promise<void> {
  const text = editing.text.trim()
  if (text === '') {
    ElMessage.warning('话术正文不能为空')
    return
  }
  dialogSaving.value = true
  try {
    const res = await adminApi.updateReplyTemplate(editing.key, text)
    version.value = res.meta?.version ?? version.value
    ElMessage.success('已保存（source = db，覆盖场景包默认值）')
    dialogVisible.value = false
    await load()
  } finally {
    dialogSaving.value = false
  }
}

// ---------------- 恢复默认（P2 可选接口） ----------------

const resetting = ref<string | null>(null)

async function resetDefault(row: ReplyTemplateItem): Promise<void> {
  try {
    await ElMessageBox.confirm(
      `删除 ${row.key} 的数据库覆盖，恢复为场景包默认话术？此接口为 P2 可选（后端可能未实现）。`,
      '恢复默认',
      { confirmButtonText: '恢复默认', cancelButtonText: '取消', type: 'warning' },
    )
  } catch {
    return
  }
  resetting.value = row.key
  try {
    await adminApi.resetReplyTemplate(row.key)
    ElMessage.success('已恢复默认')
    await load()
  } catch (err) {
    const apiError = toApiError(err)
    if (apiError.status === 404 || apiError.status === 405) {
      ElMessage.warning('后端未提供「恢复默认」接口（P2 可选），请改用编辑覆盖内容')
    } else {
      ElMessage.error(apiError.message)
    }
  } finally {
    resetting.value = null
  }
}

const dbCount = computed(() => rows.value.filter((r) => r.source === 'db').length)
</script>

<template>
  <div v-loading="loading">
    <PageHeader title="话术模板"
      :subtitle="`共 ${rows.length} 条（已被后台覆盖 ${dbCount} 条）${version !== null ? ` · 设置版本 ${version}` : ''}`">
      <template #actions>
        <el-button @click="load">刷新</el-button>
      </template>
    </PageHeader>

    <div class="page-card">
      <div class="toolbar">
        <el-input v-model="keyword" placeholder="按 key / 正文筛选" clearable style="width: 280px" class="mono" />
        <span class="spacer" />
        <span class="muted">
          <el-tag size="small" type="warning">db</el-tag> = 已被后台覆盖 ·
          <el-tag size="small" type="info">pack</el-tag> = 场景包 templates.yaml 默认值
        </span>
      </div>

      <el-table :data="filtered" row-key="key" size="small" empty-text="没有匹配的话术模板">
        <el-table-column label="key" width="240" fixed="left">
          <template #default="{ row }">
            <span class="mono">{{ row.key }}</span>
          </template>
        </el-table-column>
        <el-table-column label="来源" width="100" align="center">
          <template #default="{ row }">
            <StatusTag :value="row.source" kind="template" />
          </template>
        </el-table-column>
        <el-table-column label="正文" min-width="380">
          <template #default="{ row }">
            <el-tooltip :content="row.text || '（空）'" placement="top" :disabled="!row.text">
              <span>{{ truncate(row.text, 90) || '—' }}</span>
            </el-tooltip>
          </template>
        </el-table-column>
        <el-table-column label="更新时间" width="160">
          <template #default="{ row }">
            <span class="mono">{{ row.updated_at ? formatTime(row.updated_at) : '—' }}</span>
          </template>
        </el-table-column>
        <el-table-column label="更新人" width="110">
          <template #default="{ row }">
            <span class="mono">{{ row.updated_by || '—' }}</span>
          </template>
        </el-table-column>
        <el-table-column label="操作" width="190" fixed="right">
          <template #default="{ row }">
            <el-button link type="primary" @click="openEdit(row as ReplyTemplateItem)">编辑</el-button>
            <el-button link type="primary" @click="openEdit(row as ReplyTemplateItem, true)">查看</el-button>
            <el-button v-if="row.source === 'db'" link type="warning" :loading="resetting === row.key"
              @click="resetDefault(row as ReplyTemplateItem)">
              恢复默认
            </el-button>
          </template>
        </el-table-column>
      </el-table>
    </div>

    <el-dialog v-model="dialogVisible" :title="`${editing.readOnly ? '查看' : '编辑'}话术 · ${editing.key}`" width="720px"
      :close-on-click-modal="false" destroy-on-close>
      <div v-loading="dialogLoading">
        <el-alert v-if="editing.readOnly" type="info" :closable="false" show-icon class="mb-12" title="只读查看。"
          description="关闭后点「编辑」可修改。" />
        <el-alert v-else type="warning" :closable="false" show-icon class="mb-12"
          title="保存后写入数据库覆盖（source=db），场景包默认值不再生效；可用「恢复默认」清除覆盖。" />
        <el-input v-model="editing.text" type="textarea" :rows="14" class="mono" :readonly="editing.readOnly"
          placeholder="话术正文（支持多行、占位符）" />
        <div class="muted small">当前来源：{{ editing.source }} · 字符数 {{ editing.text.length }}</div>
      </div>
      <template #footer>
        <el-button @click="dialogVisible = false">{{ editing.readOnly ? '关闭' : '取消' }}</el-button>
        <el-button v-if="!editing.readOnly" type="primary" :loading="dialogSaving" @click="save">保存</el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.mb-12 {
  margin-bottom: 12px;
}

.small {
  margin-top: 8px;
  font-size: 12px;
}
</style>
