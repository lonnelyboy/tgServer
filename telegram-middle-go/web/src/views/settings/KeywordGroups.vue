<script setup lang="ts">
// 通道关键词（docs/05 §3.5）：列表 GET /admin/keyword-groups；
// 编辑弹窗 GET 全量 → PUT（name/priority/enabled/keywords/presets/active_reply_text）；行内「立即生效」POST …/activate。
import { computed, onMounted, reactive, ref } from 'vue'
import { ElMessage } from 'element-plus'
import * as adminApi from '@/api/admin'
import type { KeywordGroup, KeywordPreset, KeywordPresetInput } from '@/types/admin'
import { formatTime, truncate } from '@/utils/format'
import PageHeader from '@/components/PageHeader.vue'
import TagInput from '@/components/TagInput.vue'

const groups = ref<KeywordGroup[]>([])
const version = ref<number | null>(null)
const loading = ref(false)

async function load(): Promise<void> {
  loading.value = true
  try {
    const res = await adminApi.listKeywordGroups()
    groups.value = res.groups ?? []
    version.value = res.version ?? null
  } finally {
    loading.value = false
  }
}

onMounted(load)

const GROUP_LABEL: Record<string, string> = {
  channel_status: '通道状态 / 波动',
  channel_stuck: '卡单',
  channel_success: '成功率',
}

function groupLabel(key: string): string {
  return GROUP_LABEL[key] ?? ''
}

function presetCount(group: KeywordGroup): number {
  return group.presets?.length ?? 0
}

function otherPresetCount(group: KeywordGroup): number {
  const active = group.activeReplyText
  const total = presetCount(group)
  const matches = (group.presets ?? []).filter((p) => p.text === active).length
  return Math.max(0, total - matches)
}

// ---------------- 编辑弹窗 ----------------

interface PresetRow extends KeywordPresetInput {
  label: string
  text: string
  sort: number
  /** 本地唯一 key */
  uid: number
}

let presetUid = 0

const dialogVisible = ref(false)
const dialogLoading = ref(false)
const dialogSaving = ref(false)
const editingKey = ref('')
const form = reactive({
  name: '',
  priority: 100,
  enabled: true,
  keywords: [] as string[],
  presets: [] as PresetRow[],
  activeMode: 'preset' as 'preset' | 'custom',
  activePresetUid: null as number | null,
  activeCustom: '',
  activePresetLabel: '',
  updatedBy: '',
  updatedAt: '',
})

function toRows(presets: KeywordPreset[]): PresetRow[] {
  return (presets ?? []).map((p) => {
    presetUid += 1
    return { uid: presetUid, label: p.label, text: p.text, sort: p.sort }
  })
}

async function openEdit(group: KeywordGroup): Promise<void> {
  dialogVisible.value = true
  dialogLoading.value = true
  editingKey.value = group.groupKey
  // 先用列表数据填充，再取详情（保证拿到最新的 presets/active）
  applyGroup(group)
  try {
    const res = await adminApi.getKeywordGroup(group.groupKey)
    if (res.group) applyGroup(res.group)
  } catch {
    // 详情失败时沿用列表数据
  } finally {
    dialogLoading.value = false
  }
}

function applyGroup(group: KeywordGroup): void {
  form.name = group.name ?? ''
  form.priority = group.priority ?? 100
  form.enabled = group.enabled !== false
  form.keywords = [...(group.keywords ?? [])]
  form.presets = toRows(group.presets ?? [])
  form.updatedBy = group.updatedBy ?? ''
  form.updatedAt = group.updatedAt ?? ''
  const active = group.activeReplyText ?? ''
  const matched = form.presets.find((p) => p.text === active)
  if (matched) {
    form.activeMode = 'preset'
    form.activePresetUid = matched.uid
    form.activePresetLabel = matched.label
    form.activeCustom = ''
  } else if (active) {
    form.activeMode = 'custom'
    form.activePresetUid = null
    form.activeCustom = active
  } else if (form.presets.length > 0) {
    form.activeMode = 'preset'
    form.activePresetUid = form.presets[0].uid
  } else {
    form.activeMode = 'custom'
    form.activeCustom = ''
  }
}

function addPreset(): void {
  presetUid += 1
  form.presets.push({ uid: presetUid, label: '', text: '', sort: form.presets.length })
}

function removePreset(index: number): void {
  const removed = form.presets[index]
  form.presets.splice(index, 1)
  if (form.activePresetUid === removed.uid) {
    form.activePresetUid = form.presets[0]?.uid ?? null
  }
}

function movePreset(index: number, delta: number): void {
  const next = index + delta
  if (next < 0 || next >= form.presets.length) return
  const [row] = form.presets.splice(index, 1)
  form.presets.splice(next, 0, row)
}

/** 默认 label = text 前 24 个字符（后端同规则） */
function effectiveLabel(row: PresetRow): string {
  const label = row.label.trim()
  if (label) return label
  return truncate(row.text.trim(), 24)
}

const activePreview = computed(() => {
  if (form.activeMode === 'custom') return form.activeCustom.trim()
  const row = form.presets.find((p) => p.uid === form.activePresetUid)
  return row ? row.text.trim() : ''
})

async function save(): Promise<void> {
  const keywords = form.keywords.map((k) => k.trim()).filter((k) => k !== '')
  if (keywords.length === 0) {
    ElMessage.warning('关键词列表不能为空')
    return
  }
  const presets: KeywordPresetInput[] = []
  for (const [index, row] of form.presets.entries()) {
    const text = row.text.trim()
    if (text === '') continue
    presets.push({ label: effectiveLabel(row), text, sort: index })
  }
  const activeText = activePreview.value
  if (activeText === '') {
    ElMessage.warning('生效话术不能为空（选择预设或填写自定义文本）')
    return
  }
  dialogSaving.value = true
  try {
    await adminApi.saveKeywordGroup(editingKey.value, {
      name: form.name.trim() || undefined,
      priority: form.priority,
      enabled: form.enabled,
      keywords,
      presets,
      active_reply_text: activeText,
    })
    ElMessage.success('已保存')
    dialogVisible.value = false
    await load()
  } finally {
    dialogSaving.value = false
  }
}

// ---------------- 行内「立即生效」 ----------------

const activating = ref<string | null>(null)

async function activate(group: KeywordGroup, preset: KeywordPreset): Promise<void> {
  const id = `${group.groupKey}:${preset.sort}`
  activating.value = id
  try {
    await adminApi.activateKeywordGroup(group.groupKey, preset.text)
    ElMessage.success(`「${preset.label || group.name}」话术已生效`)
    await load()
  } finally {
    activating.value = null
  }
}

const dialogTitle = computed(() => `编辑通道关键词 · ${editingKey.value}${groupLabel(editingKey.value) ? `（${groupLabel(editingKey.value)}）` : ''}`)
</script>

<template>
  <div v-loading="loading">
    <PageHeader title="通道关键词" :subtitle="`三组通道状态话术${version !== null ? ` · 设置版本 ${version}` : ''}`">
      <template #actions>
        <el-button @click="load">刷新</el-button>
      </template>
    </PageHeader>

    <div class="page-card">
      <el-table :data="groups" row-key="groupKey" size="small" empty-text="没有关键词组">
        <el-table-column label="分组" min-width="190">
          <template #default="{ row }">
            <strong>{{ groupLabel(row.groupKey) || row.name }}</strong>
            <div class="muted mono">{{ row.groupKey }}</div>
          </template>
        </el-table-column>
        <el-table-column prop="name" label="名称" min-width="150" show-overflow-tooltip />
        <el-table-column prop="priority" label="优先级" width="90" align="right" />
        <el-table-column label="启用" width="80" align="center">
          <template #default="{ row }">
            <el-tag :type="row.enabled ? 'success' : 'info'" size="small">{{ row.enabled ? '启用' : '停用' }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column label="关键词" width="90" align="right">
          <template #default="{ row }">
            <span class="mono">{{ row.keywords?.length ?? 0 }}</span>
          </template>
        </el-table-column>
        <el-table-column label="当前生效话术" min-width="260">
          <template #default="{ row }">
            <el-tooltip :content="row.activeReplyText || '（空）'" placement="top" :disabled="!row.activeReplyText">
              <span>{{ truncate(row.activeReplyText, 48) || '—' }}</span>
            </el-tooltip>
          </template>
        </el-table-column>
        <el-table-column label="预设 / 其它" width="110" align="center">
          <template #default="{ row }">
            <span class="mono">{{ presetCount(row as KeywordGroup) }} / {{ otherPresetCount(row as KeywordGroup) }}</span>
          </template>
        </el-table-column>
        <el-table-column label="更新时间" width="160">
          <template #default="{ row }">
            <span class="mono">{{ formatTime(row.updatedAt) }}</span>
            <div class="muted mono">{{ row.updatedBy || '—' }}</div>
          </template>
        </el-table-column>
        <el-table-column label="操作" width="170" fixed="right">
          <template #default="{ row }">
            <el-button link type="primary" @click="openEdit(row as KeywordGroup)">编辑</el-button>
            <el-dropdown v-if="row.presets?.length" trigger="click" class="inline-dropdown"
              @command="(preset: KeywordPreset) => activate(row as KeywordGroup, preset)">
              <el-button link type="success" :loading="activating?.startsWith(`${row.groupKey}:`)">
                立即生效
              </el-button>
              <template #dropdown>
                <el-dropdown-menu>
                  <el-dropdown-item v-for="preset in row.presets" :key="preset.sort" :command="preset">
                    {{ preset.label || truncate(preset.text, 24) }}
                    <el-tag v-if="preset.text === row.activeReplyText" size="small" type="success" class="ml-4">
                      当前
                    </el-tag>
                  </el-dropdown-item>
                </el-dropdown-menu>
              </template>
            </el-dropdown>
          </template>
        </el-table-column>
      </el-table>
    </div>

    <!-- 编辑弹窗 -->
    <el-dialog v-model="dialogVisible" :title="dialogTitle" width="780px" top="6vh" :close-on-click-modal="false"
      destroy-on-close>
      <div v-loading="dialogLoading">
        <el-form label-width="110px">
          <el-form-item label="名称">
            <el-input v-model="form.name" maxlength="64" style="width: 280px" />
          </el-form-item>
          <el-form-item label="优先级">
            <el-input-number v-model="form.priority" :min="0" :max="1000" controls-position="right" />
            <span class="muted ml-8">大者优先（0~1000）</span>
          </el-form-item>
          <el-form-item label="启用">
            <el-switch v-model="form.enabled" />
          </el-form-item>
          <el-form-item label="关键词">
            <TagInput v-model="form.keywords" placeholder="回车添加关键词" />
          </el-form-item>
        </el-form>

        <div class="preset-head">
          <strong>话术预设</strong>
          <div>
            <el-button size="small" @click="addPreset">新增预设</el-button>
            <el-button size="small" @click="form.presets = []">清空</el-button>
          </div>
        </div>

        <el-empty v-if="form.presets.length === 0" description="还没有预设，点「新增预设」添加" :image-size="64" />

        <div v-for="(row, index) in form.presets" :key="row.uid" class="preset-row">
          <div class="preset-row__head">
            <el-input v-model="row.label" placeholder="label（留空取正文前 24 字）" size="small" class="preset-label" />
            <el-radio v-model="form.activeMode" value="preset" class="preset-radio"
              @change="form.activePresetUid = row.uid">
              生效
            </el-radio>
            <el-button-group>
              <el-button size="small" :disabled="index === 0" @click="movePreset(index, -1)">↑</el-button>
              <el-button size="small" :disabled="index === form.presets.length - 1" @click="movePreset(index, 1)">
                ↓
              </el-button>
              <el-button size="small" type="danger" plain @click="removePreset(index)">删除</el-button>
            </el-button-group>
          </div>
          <el-input v-model="row.text" type="textarea" :rows="3" placeholder="话术正文（支持多行）" class="mono" />
        </div>

        <el-form label-width="110px" class="active-form">
          <el-form-item label="生效话术">
            <div class="active-picker">
              <el-radio v-model="form.activeMode" value="custom">自定义文本</el-radio>
              <el-input v-if="form.activeMode === 'custom'" v-model="form.activeCustom" type="textarea" :rows="3"
                placeholder="自定义生效话术" class="mono" />
              <span v-else class="muted">在上方某个预设上勾选「生效」</span>
            </div>
          </el-form-item>
          <el-form-item label="生效预览">
            <pre class="pre-block active-preview">{{ activePreview || '（空）' }}</pre>
          </el-form-item>
          <el-form-item v-if="form.updatedBy" label="上次修改">
            <span class="muted mono">{{ form.updatedBy }} · {{ formatTime(form.updatedAt) }}</span>
          </el-form-item>
        </el-form>
      </div>

      <template #footer>
        <el-button @click="dialogVisible = false">取消</el-button>
        <el-button type="primary" :loading="dialogSaving" @click="save">保存</el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.ml-4 {
  margin-left: 4px;
}

.ml-8 {
  margin-left: 8px;
}

.inline-dropdown {
  margin-left: 8px;
}

.preset-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin: 6px 0 10px;
}

.preset-row {
  border: 1px solid #ebeef5;
  border-radius: 6px;
  padding: 10px 12px;
  margin-bottom: 10px;
  background: #fafbfc;
}

.preset-row__head {
  display: flex;
  align-items: center;
  gap: 10px;
  margin-bottom: 8px;
}

.preset-label {
  flex: 1;
}

.preset-radio {
  margin-right: 0;
}

.active-form {
  margin-top: 8px;
}

.active-picker {
  width: 100%;
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.active-preview {
  width: 100%;
  min-height: 60px;
}
</style>
