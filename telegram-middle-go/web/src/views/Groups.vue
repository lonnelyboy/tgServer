<script setup lang="ts">
// 群管理（docs/05 §3.4）：GET /v1/admin/groups?account_id=&q=&page=&page_size=；
// 行内 switch 直接保存（全量 PUT，失败回滚）；新建 POST /admin/groups；编辑抽屉全量字段。
import { computed, onMounted, reactive, ref } from 'vue'
import { ElMessage, type FormInstance, type FormRules } from 'element-plus'
import * as adminApi from '@/api/admin'
import type {
  AccountAdmin,
  GroupCreateInput,
  GroupPolicy,
  GroupPolicyInput,
  TriggerMode,
} from '@/types/admin'
import { TRIGGER_MODES } from '@/types/admin'

import PageHeader from '@/components/PageHeader.vue'
import StatusTag from '@/components/StatusTag.vue'
import TagInput from '@/components/TagInput.vue'

// ---------------- 列表 ----------------

const rows = ref<GroupPolicy[]>([])
const total = ref(0)
const loading = ref(false)
const accounts = ref<AccountAdmin[]>([])

const filters = reactive({
  account_id: '',
  q: '',
  page: 1,
  page_size: 50,
})

const accountOptions = computed(() => accounts.value.map((a) => a.account_id))

async function loadAccounts(): Promise<void> {
  try {
    const res = await adminApi.listAccounts()
    accounts.value = res.accounts ?? []
  } catch {
    // 账号列表失败不影响群列表
  }
}

async function load(): Promise<void> {
  loading.value = true
  try {
    const res = await adminApi.listGroups({
      account_id: filters.account_id || undefined,
      q: filters.q.trim() || undefined,
      page: filters.page,
      page_size: filters.page_size,
    })
    rows.value = res.items ?? []
    total.value = res.total ?? 0
  } finally {
    loading.value = false
  }
}

onMounted(async () => {
  await Promise.all([loadAccounts(), load()])
})

function search(): void {
  filters.page = 1
  void load()
}

function resetFilters(): void {
  filters.account_id = ''
  filters.q = ''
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

// ---------------- 行内 switch（全量 PUT，失败回滚） ----------------

/** 正在保存行（按 chat_id） */
const savingRows = ref<Set<number>>(new Set())

function toInput(row: GroupPolicy): GroupPolicyInput {
  const { chat_id: _chatId, policy_version: _version, ...rest } = row
  return { ...rest }
}

async function patchField(
  row: GroupPolicy,
  patch: Partial<GroupPolicyInput>,
): Promise<void> {
  const target: GroupPolicyInput = { ...toInput(row), ...patch }
  savingRows.value.add(row.chat_id)
  const before = { ...row }
  Object.assign(row, patch)
  try {
    const res = await adminApi.updateGroup(row.chat_id, target)
    if (res.group) {
      const index = rows.value.findIndex((r) => r.chat_id === row.chat_id)
      if (index >= 0) rows.value[index] = res.group
    }
    ElMessage.success(`已保存 #${row.chat_id}`)
  } catch {
    Object.assign(row, before)
  } finally {
    savingRows.value.delete(row.chat_id)
  }
}

function onSwitchChange(row: GroupPolicy, field: 'enabled' | 'test_recognize' | 'human_takeover', value: boolean): void {
  void patchField(row, { [field]: value } as Partial<GroupPolicyInput>)
}

// ---------------- 新建 ----------------

const createVisible = ref(false)
const createLoading = ref(false)
const createFormRef = ref<FormInstance>()
const createForm = reactive({
  chat_id: '',
  account_id: '',
  title: '',
})

const createRules: FormRules = {
  chat_id: [
    { required: true, message: '请填写 chat_id', trigger: 'blur' },
    {
      validator: (_rule, value: string, callback) => {
        if (!/^-?\d+$/.test(String(value).trim())) {
          callback(new Error('chat_id 必须是整数'))
          return
        }
        callback()
      },
      trigger: 'blur',
    },
  ],
  account_id: [{ required: true, message: '请选择归属账号', trigger: 'change' }],
}

function openCreate(): void {
  createForm.chat_id = ''
  createForm.account_id = accountOptions.value[0] ?? ''
  createForm.title = ''
  createVisible.value = true
  createFormRef.value?.clearValidate()
}

async function submitCreate(): Promise<void> {
  const form = createFormRef.value
  if (form) {
    const ok = await form.validate().catch(() => false)
    if (!ok) return
  }
  createLoading.value = true
  try {
    const payload: GroupCreateInput = {
      chat_id: Number(createForm.chat_id.trim()),
      account_id: createForm.account_id,
    }
    if (createForm.title.trim()) payload.title = createForm.title.trim()
    await adminApi.createGroup(payload)
    ElMessage.success('群策略已创建（其余字段取默认值）')
    createVisible.value = false
    filters.page = 1
    await load()
  } finally {
    createLoading.value = false
  }
}

// ---------------- 编辑抽屉 ----------------

const drawerVisible = ref(false)
const drawerLoading = ref(false)
const drawerSaving = ref(false)
const drawerTarget = ref<GroupPolicy | null>(null)
const drawerFormRef = ref<FormInstance>()

interface DrawerForm extends GroupPolicyInput {}

const drawerForm = reactive<DrawerForm>({
  account_id: '',
  title: '',
  enabled: true,
  test_recognize: false,
  human_takeover: false,
  trigger_mode: 'all',
  keywords: [],
  cooldown_sec: 3,
  max_message_age_sec: 300,
  handled_look_ahead: 5,
  reply_without_quote: false,
  reply_delay_min_ms: 0,
  reply_delay_max_ms: 0,
  reply_no_eid_enabled: false,
  reply_bot_abnormal_enabled: true,
  reply_blurry_enabled: false,
  support_accounts: [],
  query_bots: [],
  test_reply_from: [],
  source_ask_bot: '',
})

const drawerRules: FormRules = {
  account_id: [{ required: true, message: '请选择归属账号', trigger: 'change' }],
  reply_delay_max_ms: [
    {
      validator: (_rule, value: number, callback) => {
        if (typeof value === 'number' && value < drawerForm.reply_delay_min_ms) {
          callback(new Error('最大延迟不能小于最小延迟'))
          return
        }
        callback()
      },
      trigger: 'change',
    },
  ],
}

function fillDrawer(group: GroupPolicy): void {
  const input = toInput(group)
  Object.keys(drawerForm).forEach((key) => {
    const k = key as keyof DrawerForm
    // 逐个赋值以保留 reactive 对象引用
    ;(drawerForm[k] as unknown) = Array.isArray(input[k]) ? [...(input[k] as string[])] : input[k]
  })
}

async function openEdit(row: GroupPolicy): Promise<void> {
  drawerVisible.value = true
  drawerLoading.value = true
  drawerTarget.value = row
  fillDrawer(row)
  try {
    // 抽屉打开时用详情接口再取一次，保证是最新策略
    const res = await adminApi.getGroup(row.chat_id)
    if (res.group) {
      drawerTarget.value = res.group
      fillDrawer(res.group)
    }
  } catch {
    // 详情失败时沿用列表行数据
  } finally {
    drawerLoading.value = false
    drawerFormRef.value?.clearValidate()
  }
}

async function submitDrawer(): Promise<void> {
  const target = drawerTarget.value
  if (!target) return
  const form = drawerFormRef.value
  if (form) {
    const ok = await form.validate().catch(() => false)
    if (!ok) return
  }
  if (drawerForm.reply_delay_min_ms > drawerForm.reply_delay_max_ms) {
    ElMessage.warning('最小延迟不能大于最大延迟')
    return
  }
  if (drawerForm.trigger_mode !== 'all' && drawerForm.keywords.length === 0) {
    ElMessage.warning('触发模式为 keyword / mention 时，需要至少一个关键词')
    return
  }
  drawerSaving.value = true
  try {
    const payload: GroupPolicyInput = {
      ...drawerForm,
      keywords: [...drawerForm.keywords],
      support_accounts: [...drawerForm.support_accounts],
      query_bots: [...drawerForm.query_bots],
      test_reply_from: [...drawerForm.test_reply_from],
      title: drawerForm.title.trim(),
      source_ask_bot: drawerForm.source_ask_bot.trim(),
    }
    const res = await adminApi.updateGroup(target.chat_id, payload)
    const updated = res.group
    const index = rows.value.findIndex((r) => r.chat_id === target.chat_id)
    if (updated && index >= 0) rows.value[index] = updated
    ElMessage.success(`已保存 #${target.chat_id}（策略版本 ${updated?.policy_version ?? '—'}）`)
    drawerVisible.value = false
  } finally {
    drawerSaving.value = false
  }
}

const showKeywords = computed(() => drawerForm.trigger_mode === 'keyword' || drawerForm.trigger_mode === 'mention')

const TRIGGER_LABELS: Record<TriggerMode, string> = {
  all: '全部消息',
  keyword: '关键词触发',
  mention: '仅 @ 触发',
}
</script>

<template>
  <div class="page">
    <PageHeader title="群管理" subtitle="TRX 前置：群必须启用且归属正确账号，否则入站记 group_disabled">
      <template #actions>
        <el-button @click="load">刷新</el-button>
        <el-button type="primary" @click="openCreate">新建群策略</el-button>
      </template>
    </PageHeader>

    <el-alert
      type="info"
      show-icon
      :closable="false"
      class="groups-tip"
      title="日常：先建账号 → 再新建群策略并开启「启用」→ 关影子模式后才会真实回复。查询机器人填在 query_bots。"
    />

    <div class="page-card">
      <div class="toolbar">
        <el-select v-model="filters.account_id" placeholder="全部账号" clearable style="width: 180px" @change="search">
          <el-option v-for="a in accountOptions" :key="a" :label="a" :value="a" />
        </el-select>
        <el-input v-model="filters.q" placeholder="chat_id 或群标题" clearable style="width: 240px"
          @keydown.enter="search" @clear="search" />
        <el-button type="primary" @click="search">查询</el-button>
        <el-button @click="resetFilters">重置</el-button>
        <span class="spacer" />
        <span class="muted mono">共 {{ total }} 个群</span>
      </div>

      <el-table v-loading="loading" :data="rows" row-key="chat_id" size="small" empty-text="没有匹配的群策略">
        <el-table-column prop="chat_id" label="chat_id" width="140" fixed="left">
          <template #default="{ row }">
            <span class="mono">{{ row.chat_id }}</span>
          </template>
        </el-table-column>
        <el-table-column prop="title" label="标题" min-width="180" show-overflow-tooltip>
          <template #default="{ row }">
            {{ row.title || '—' }}
          </template>
        </el-table-column>
        <el-table-column prop="account_id" label="归属账号" width="130">
          <template #default="{ row }">
            <span class="mono">{{ row.account_id }}</span>
          </template>
        </el-table-column>
        <el-table-column label="启用" width="78" align="center">
          <template #default="{ row }">
            <el-switch :model-value="row.enabled" :loading="savingRows.has(row.chat_id)" size="small"
              @update:model-value="(v: string | number | boolean) => onSwitchChange(row as GroupPolicy, 'enabled', Boolean(v))" />
          </template>
        </el-table-column>
        <el-table-column label="影子模式" width="92" align="center">
          <template #default="{ row }">
            <el-tooltip content="test_recognize：只识别记录，不实际回复" placement="top">
              <el-switch :model-value="row.test_recognize" :loading="savingRows.has(row.chat_id)" size="small"
                @update:model-value="(v: string | number | boolean) => onSwitchChange(row as GroupPolicy, 'test_recognize', Boolean(v))" />
            </el-tooltip>
          </template>
        </el-table-column>
        <el-table-column label="人工接管" width="92" align="center">
          <template #default="{ row }">
            <el-tooltip :content="row.human_takeover ? '人工接管中：机器人不回复' : '未接管'" placement="top">
              <el-switch :model-value="row.human_takeover" :loading="savingRows.has(row.chat_id)" size="small"
                @update:model-value="(v: string | number | boolean) => onSwitchChange(row as GroupPolicy, 'human_takeover', Boolean(v))" />
            </el-tooltip>
          </template>
        </el-table-column>
        <el-table-column label="触发模式" width="120">
          <template #default="{ row }">
            <StatusTag :value="row.trigger_mode" kind="trigger" />
          </template>
        </el-table-column>
        <el-table-column label="关键词" width="90" align="right">
          <template #default="{ row }">
            <span class="mono">{{ row.keywords?.length ?? 0 }}</span>
          </template>
        </el-table-column>
        <el-table-column prop="cooldown_sec" label="冷却(s)" width="86" align="right" />
        <el-table-column prop="policy_version" label="策略版本" width="90" align="right" />
        <el-table-column label="操作" width="90" fixed="right">
          <template #default="{ row }">
            <el-button link type="primary" @click="openEdit(row as GroupPolicy)">编辑</el-button>
          </template>
        </el-table-column>
      </el-table>

      <div class="pager">
        <el-pagination :current-page="filters.page" :page-size="filters.page_size" :total="total"
          :page-sizes="[20, 50, 100, 200]" layout="total, sizes, prev, pager, next, jumper"
          @current-change="onPageChange" @size-change="onSizeChange" />
      </div>
    </div>

    <!-- 新建 -->
    <el-dialog v-model="createVisible" title="新建群策略" width="520px" :close-on-click-modal="false">
      <el-form ref="createFormRef" :model="createForm" :rules="createRules" label-width="100px">
        <el-form-item label="chat_id" prop="chat_id">
          <el-input v-model="createForm.chat_id" placeholder="如 -1001234567890（按字符串填写）" class="mono" />
        </el-form-item>
        <el-form-item label="归属账号" prop="account_id">
          <el-select v-model="createForm.account_id" placeholder="选择账号" style="width: 100%">
            <el-option v-for="a in accountOptions" :key="a" :label="a" :value="a" />
          </el-select>
        </el-form-item>
        <el-form-item label="标题">
          <el-input v-model="createForm.title" placeholder="可选，仅展示用" maxlength="120" />
        </el-form-item>
        <el-form-item label=" ">
          <span class="muted">其余字段取默认策略（启用、触发模式 all、冷却 3s 等），创建后可在编辑抽屉里调整。</span>
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="createVisible = false">取消</el-button>
        <el-button type="primary" :loading="createLoading" @click="submitCreate">创建</el-button>
      </template>
    </el-dialog>

    <!-- 编辑抽屉 -->
    <el-drawer v-model="drawerVisible" :title="`群策略 · ${drawerTarget?.chat_id ?? ''}`" size="620px"
      :close-on-click-modal="false" destroy-on-close>
      <div v-loading="drawerLoading">
        <el-form ref="drawerFormRef" :model="drawerForm" :rules="drawerRules" label-width="150px" label-position="right">
          <el-form-item label="chat_id">
            <span class="mono">{{ drawerTarget?.chat_id ?? '—' }}</span>
            <span class="muted ml-8">策略版本 {{ drawerTarget?.policy_version ?? '—' }}（保存后自增）</span>
          </el-form-item>
          <el-form-item label="归属账号" prop="account_id">
            <el-select v-model="drawerForm.account_id" style="width: 240px">
              <el-option v-for="a in accountOptions" :key="a" :label="a" :value="a" />
            </el-select>
          </el-form-item>
          <el-form-item label="标题">
            <el-input v-model="drawerForm.title" maxlength="120" />
          </el-form-item>

          <el-divider content-position="left">开关</el-divider>
          <el-form-item label="启用">
            <el-switch v-model="drawerForm.enabled" />
            <span class="muted ml-8">关闭后该群消息不再处理</span>
          </el-form-item>
          <el-form-item label="影子模式 test_recognize">
            <el-switch v-model="drawerForm.test_recognize" />
            <span class="muted ml-8">只识别与记录，不实际回复</span>
          </el-form-item>
          <el-form-item label="人工接管 human_takeover">
            <el-switch v-model="drawerForm.human_takeover" />
            <span class="muted ml-8">开启后机器人不自动回复</span>
          </el-form-item>

          <el-divider content-position="left">触发</el-divider>
          <el-form-item label="触发模式">
            <el-radio-group v-model="drawerForm.trigger_mode">
              <el-radio v-for="m in TRIGGER_MODES" :key="m" :value="m">{{ TRIGGER_LABELS[m] }}</el-radio>
            </el-radio-group>
          </el-form-item>
          <el-form-item v-if="showKeywords" label="关键词 keywords">
            <TagInput v-model="drawerForm.keywords" placeholder="回车添加（keyword / mention 用）" />
          </el-form-item>
          <el-form-item label="冷却 cooldown_sec">
            <el-input-number v-model="drawerForm.cooldown_sec" :min="0" :max="86400" controls-position="right" />
            <span class="muted ml-8">秒</span>
          </el-form-item>
          <el-form-item label="最大消息年龄">
            <el-input-number v-model="drawerForm.max_message_age_sec" :min="0" :max="86400" controls-position="right" />
            <span class="muted ml-8">秒（超过则不处理）</span>
          </el-form-item>
          <el-form-item label="已处理回看条数">
            <el-input-number v-model="drawerForm.handled_look_ahead" :min="0" :max="1000" controls-position="right" />
          </el-form-item>

          <el-divider content-position="left">回复</el-divider>
          <el-form-item label="不带引用回复">
            <el-switch v-model="drawerForm.reply_without_quote" />
          </el-form-item>
          <el-form-item label="最小延迟 ms">
            <el-input-number v-model="drawerForm.reply_delay_min_ms" :min="0" :max="600000" :step="100"
              controls-position="right" />
          </el-form-item>
          <el-form-item label="最大延迟 ms" prop="reply_delay_max_ms">
            <el-input-number v-model="drawerForm.reply_delay_max_ms" :min="0" :max="600000" :step="100"
              controls-position="right" />
          </el-form-item>
          <el-form-item label="无 EID 话术">
            <el-switch v-model="drawerForm.reply_no_eid_enabled" />
          </el-form-item>
          <el-form-item label="机器人异常话术">
            <el-switch v-model="drawerForm.reply_bot_abnormal_enabled" />
          </el-form-item>
          <el-form-item label="图片模糊话术">
            <el-switch v-model="drawerForm.reply_blurry_enabled" />
          </el-form-item>

          <el-divider content-position="left">辅助</el-divider>
          <el-form-item label="客服账号 support_accounts">
            <TagInput v-model="drawerForm.support_accounts" placeholder="数字 ID / QQ，回车添加" />
          </el-form-item>
          <el-form-item label="查询机器人 query_bots">
            <TagInput v-model="drawerForm.query_bots" placeholder="机器人用户名，回车添加" />
          </el-form-item>
          <el-form-item label="测试回复来源 test_reply_from">
            <TagInput v-model="drawerForm.test_reply_from" placeholder="回车添加" />
          </el-form-item>
          <el-form-item label="来源询问机器人">
            <el-input v-model="drawerForm.source_ask_bot" maxlength="64" style="width: 240px" />
          </el-form-item>
        </el-form>
      </div>

      <template #footer>
        <el-button @click="drawerVisible = false">取消</el-button>
        <el-button type="primary" :loading="drawerSaving" @click="submitDrawer">保存</el-button>
      </template>
    </el-drawer>
  </div>
</template>

<style scoped>
.groups-tip {
  margin-bottom: 14px;
}

.ml-8 {
  margin-left: 8px;
}
</style>
