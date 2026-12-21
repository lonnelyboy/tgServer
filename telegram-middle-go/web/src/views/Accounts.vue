<script setup lang="ts">
// 账号管理（docs/05 §3.3）：GET /v1/admin/accounts 10s 轮询；
// 新建 POST /admin/accounts、编辑 PATCH /admin/accounts/:id、签发 token PUT /admin/gateway/accounts/:id/token（明文只显示一次）。
import { onMounted, reactive, ref } from 'vue'
import { ElMessage, ElMessageBox, type FormInstance, type FormRules } from 'element-plus'
import * as adminApi from '@/api/admin'
import type { AccountAdmin, AccountCreateInput, AccountPatchInput, AccountStatus } from '@/types/admin'
import { ACCOUNT_STATUSES } from '@/types/admin'
import { randomHexToken, truncate, formatTime } from '@/utils/format'
import { copyText } from '@/utils/clipboard'
import { usePolling } from '@/composables/usePolling'
import PageHeader from '@/components/PageHeader.vue'
import StatusTag from '@/components/StatusTag.vue'

const rows = ref<AccountAdmin[]>([])
const loading = ref(false)
const lastUpdated = ref<Date | null>(null)
const bannerOpen = ref(true)

async function load(): Promise<void> {
  loading.value = rows.value.length === 0
  try {
    const res = await adminApi.listAccounts()
    rows.value = res.accounts ?? []
    lastUpdated.value = new Date()
  } finally {
    loading.value = false
  }
}

const poller = usePolling(load, 10_000, false)

onMounted(() => {
  void load()
  poller.start()
})

// ---------------- 新建 ----------------

const createVisible = ref(false)
const createLoading = ref(false)
const createFormRef = ref<FormInstance>()
const createForm = reactive<AccountCreateInput>({
  account_id: '',
  phone_masked: '',
  proxy_url: '',
  max_groups: 500,
})

const createRules: FormRules = {
  account_id: [
    { required: true, message: '请填写账号 ID', trigger: 'blur' },
    { min: 1, max: 64, message: '长度 1~64 个字符', trigger: 'blur' },
  ],
  max_groups: [{ type: 'number', min: 1, max: 1_000_000, message: '1 ~ 1,000,000', trigger: 'change' }],
}

function openCreate(): void {
  createForm.account_id = ''
  createForm.phone_masked = ''
  createForm.proxy_url = ''
  createForm.max_groups = 500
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
    const payload: AccountCreateInput = { account_id: createForm.account_id.trim() }
    if (createForm.phone_masked?.trim()) payload.phone_masked = createForm.phone_masked.trim()
    if (createForm.proxy_url?.trim()) payload.proxy_url = createForm.proxy_url.trim()
    if (createForm.max_groups) payload.max_groups = createForm.max_groups
    const res = await adminApi.createAccount(payload)
    ElMessage.success(`账号 ${res.account?.account_id ?? payload.account_id} 已创建`)
    createVisible.value = false
    await load()
    try {
      await ElMessageBox.confirm('账号已创建，但还没有 token —— 现在去签发 token 吗？', '签发 token', {
        confirmButtonText: '去签发',
        cancelButtonText: '稍后',
        type: 'info',
      })
      openToken(res.account ?? ({ account_id: payload.account_id } as AccountAdmin))
    } catch {
      // 稍后再说
    }
  } finally {
    createLoading.value = false
  }
}

// ---------------- 编辑 ----------------

const editVisible = ref(false)
const editLoading = ref(false)
const editTarget = ref<AccountAdmin | null>(null)
const editFormRef = ref<FormInstance>()
const editForm = reactive({
  phone_masked: '',
  proxy_url: '',
  max_groups: 500,
  status: 'ACTIVE' as AccountStatus,
})

const editRules: FormRules = {
  max_groups: [{ type: 'number', min: 1, max: 1_000_000, message: '1 ~ 1,000,000', trigger: 'change' }],
}

function openEdit(row: AccountAdmin): void {
  editTarget.value = row
  editForm.phone_masked = row.phone_masked ?? ''
  editForm.proxy_url = row.proxy_url ?? ''
  editForm.max_groups = row.max_groups || 1
  editForm.status = row.status
  editVisible.value = true
  editFormRef.value?.clearValidate()
}

async function submitEdit(): Promise<void> {
  const target = editTarget.value
  if (!target) return
  const form = editFormRef.value
  if (form) {
    const ok = await form.validate().catch(() => false)
    if (!ok) return
  }
  editLoading.value = true
  try {
    const payload: AccountPatchInput = {
      phone_masked: editForm.phone_masked.trim(),
      proxy_url: editForm.proxy_url.trim(),
      max_groups: editForm.max_groups,
      status: editForm.status,
    }
    // PATCH 拒绝空对象；总是发送全部字段（后端不接受 null）
    await adminApi.patchAccount(target.account_id, payload)
    ElMessage.success('已保存')
    editVisible.value = false
    await load()
  } finally {
    editLoading.value = false
  }
}

// ---------------- 签发 token ----------------

const tokenVisible = ref(false)
const tokenTarget = ref<AccountAdmin | null>(null)
const tokenInput = ref('')
const tokenSubmitting = ref(false)
const tokenIssued = ref('')

function openToken(row: AccountAdmin): void {
  tokenTarget.value = row
  tokenInput.value = randomHexToken()
  tokenIssued.value = ''
  tokenVisible.value = true
}

function regenerateToken(): void {
  tokenInput.value = randomHexToken()
}

async function submitToken(): Promise<void> {
  const target = tokenTarget.value
  if (!target) return
  const value = tokenInput.value.trim()
  if (value.length < 8) {
    ElMessage.warning('token 至少 8 个字符')
    return
  }
  tokenSubmitting.value = true
  try {
    await adminApi.setAccountToken(target.account_id, value)
    tokenIssued.value = value
    tokenInput.value = ''
    ElMessage.success('token 已保存（旧 token 立即失效）')
    await load()
  } finally {
    tokenSubmitting.value = false
  }
}

async function copyIssued(): Promise<void> {
  const ok = await copyText(tokenIssued.value)
  if (ok) ElMessage.success('已复制到剪贴板')
  else ElMessage.warning('复制失败，请手动选中复制')
}

function closeToken(): void {
  tokenVisible.value = false
  tokenIssued.value = ''
  tokenInput.value = ''
}

// ---------------- 展示辅助 ----------------

function transportText(row: AccountAdmin): string {
  if (!row.connected && !row.online) return '—'
  return row.transport ? row.transport.toUpperCase() : '—'
}

function onlineType(row: AccountAdmin): 'success' | 'info' {
  return row.online ? 'success' : 'info'
}

function statusHint(status: AccountStatus): string {
  if (status === 'BANNED') return 'BANNED：网关将拒绝该账号连接（已连接的 WS 不会立刻断开，下次 hello 拒绝）'
  if (status === 'PAUSED') return 'PAUSED：已连接的 WS 不会主动断开，重启/重连后不再接受；仅影响新连接'
  if (status === 'FLOOD_PAUSED') return 'FLOOD_PAUSED：因 flood 临时暂停（由网关自动维护）'
  return 'ACTIVE：正常接受连接'
}
</script>

<template>
  <div class="page">
    <PageHeader title="账号管理" subtitle="网关在线状态、token 签发与启停">
      <template #actions>
        <span v-if="lastUpdated" class="muted mono">更新于 {{ formatTime(lastUpdated) }}</span>
        <el-button :loading="loading" @click="load">刷新</el-button>
        <el-button type="primary" @click="openCreate">新建账号</el-button>
      </template>
    </PageHeader>

    <el-collapse-transition>
      <el-alert v-show="bannerOpen" type="info" :closable="false" class="banner">
        <template #title>
          <span>
            TCP 转发端请使用 <code class="mono">wss://&lt;host&gt;/v1/gateway/ws</code>，每个账号使用独立 token（
            <code class="mono">?account_id=</code> + <code class="mono">Authorization: Bearer &lt;token&gt;</code>）。
            不提供删除：停用请改状态为 PAUSED / BANNED。
          </span>
          <el-button link type="primary" class="banner-close" @click="bannerOpen = false">收起</el-button>
        </template>
      </el-alert>
    </el-collapse-transition>

    <div class="page-card">
      <el-table v-loading="loading" :data="rows" row-key="account_id" size="small" empty-text="还没有账号">
        <el-table-column prop="account_id" label="账号 ID" min-width="150" fixed="left">
          <template #default="{ row }">
            <span class="mono">{{ row.account_id }}</span>
            <el-tag v-if="!row.has_token" type="danger" size="small" class="ml-4">无 token</el-tag>
          </template>
        </el-table-column>
        <el-table-column prop="phone_masked" label="手机号" width="130">
          <template #default="{ row }">{{ row.phone_masked || '—' }}</template>
        </el-table-column>
        <el-table-column label="状态" width="130">
          <template #default="{ row }">
            <StatusTag :value="row.status" kind="account" />
          </template>
        </el-table-column>
        <el-table-column label="在线" width="120">
          <template #default="{ row }">
            <el-tag :type="onlineType(row as AccountAdmin)" size="small" effect="plain">
              {{ row.online ? '在线' : '离线' }}
            </el-tag>
            <span class="muted mono ml-4">{{ transportText(row as AccountAdmin) }}</span>
          </template>
        </el-table-column>
        <el-table-column label="最近心跳" width="160">
          <template #default="{ row }">
            <span class="mono">{{ formatTime(row.last_heartbeat_at) }}</span>
          </template>
        </el-table-column>
        <el-table-column label="最近事件" width="160">
          <template #default="{ row }">
            <span class="mono">{{ formatTime(row.last_event_at) }}</span>
          </template>
        </el-table-column>
        <el-table-column label="未确认下行" width="100" align="right">
          <template #default="{ row }">
            <span :class="{ 'text-warn': row.unacked_outbound > 0 }">{{ row.unacked_outbound }}</span>
          </template>
        </el-table-column>
        <el-table-column prop="client_version" label="客户端版本" width="130">
          <template #default="{ row }">
            <span class="mono">{{ row.client_version || '—' }}</span>
          </template>
        </el-table-column>
        <el-table-column prop="max_groups" label="群上限" width="90" align="right" />
        <el-table-column label="最近错误" min-width="180">
          <template #default="{ row }">
            <el-tooltip v-if="row.last_error" :content="row.last_error" placement="top">
              <span class="text-danger">{{ truncate(row.last_error, 36) }}</span>
            </el-tooltip>
            <span v-else class="muted">—</span>
          </template>
        </el-table-column>
        <el-table-column label="操作" width="180" fixed="right">
          <template #default="{ row }">
            <el-button link type="primary" @click="openEdit(row as AccountAdmin)">编辑</el-button>
            <el-button link type="primary" @click="openToken(row as AccountAdmin)">
              {{ row.has_token ? '重置 token' : '签发 token' }}
            </el-button>
          </template>
        </el-table-column>
      </el-table>
    </div>

    <!-- 新建 -->
    <el-dialog v-model="createVisible" title="新建账号" width="520px" :close-on-click-modal="false">
      <el-form ref="createFormRef" :model="createForm" :rules="createRules" label-width="110px">
        <el-form-item label="账号 ID" prop="account_id">
          <el-input v-model="createForm.account_id" maxlength="64" placeholder="如 acc01（1~64 字符）" />
        </el-form-item>
        <el-form-item label="手机号（脱敏）" prop="phone_masked">
          <el-input v-model="createForm.phone_masked" placeholder="如 +55 11 ****1234，可选" />
        </el-form-item>
        <el-form-item label="代理地址" prop="proxy_url">
          <el-input v-model="createForm.proxy_url" placeholder="如 socks5://127.0.0.1:1080，可选" />
        </el-form-item>
        <el-form-item label="群上限" prop="max_groups">
          <el-input-number v-model="createForm.max_groups" :min="1" :max="1000000" :step="100" controls-position="right" />
        </el-form-item>
        <el-form-item label="状态">
          <span class="muted">新建账号状态为 ACTIVE；创建后需要签发 token 才能接入网关。</span>
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="createVisible = false">取消</el-button>
        <el-button type="primary" :loading="createLoading" @click="submitCreate">创建</el-button>
      </template>
    </el-dialog>

    <!-- 编辑 -->
    <el-dialog v-model="editVisible" :title="`编辑账号 ${editTarget?.account_id ?? ''}`" width="540px"
      :close-on-click-modal="false">
      <el-form ref="editFormRef" :model="editForm" :rules="editRules" label-width="110px">
        <el-form-item label="手机号（脱敏）">
          <el-input v-model="editForm.phone_masked" placeholder="展示用，不含明文" />
        </el-form-item>
        <el-form-item label="代理地址">
          <el-input v-model="editForm.proxy_url" placeholder="socks5:// / http://" />
        </el-form-item>
        <el-form-item label="群上限" prop="max_groups">
          <el-input-number v-model="editForm.max_groups" :min="1" :max="1000000" :step="100" controls-position="right" />
        </el-form-item>
        <el-form-item label="状态">
          <el-select v-model="editForm.status" style="width: 200px">
            <el-option v-for="s in ACCOUNT_STATUSES" :key="s" :label="s" :value="s" />
          </el-select>
        </el-form-item>
        <el-form-item label=" ">
          <el-alert :title="statusHint(editForm.status)" type="warning" :closable="false" show-icon />
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="editVisible = false">取消</el-button>
        <el-button type="primary" :loading="editLoading" @click="submitEdit">保存</el-button>
      </template>
    </el-dialog>

    <!-- 签发 / 重置 token -->
    <el-dialog v-model="tokenVisible" :title="`${tokenIssued ? 'token 已签发' : '签发 / 重置 token'} · ${tokenTarget?.account_id ?? ''}`"
      width="620px" :close-on-click-modal="false" @close="closeToken">
      <template v-if="!tokenIssued">
        <el-alert type="warning" :closable="false" show-icon
          title="保存后只显示这一次，旧 token 立即失效。请立即复制并配置到转发端。" class="mb-12" />
        <el-form label-width="70px">
          <el-form-item label="新 token">
            <el-input v-model="tokenInput" class="mono" placeholder="至少 8 个字符" />
            <el-button class="ml-8" @click="regenerateToken">随机生成</el-button>
          </el-form-item>
        </el-form>
      </template>
      <template v-else>
        <el-alert type="success" :closable="false" show-icon
          title="token 已保存。这是唯一一次显示明文，关闭弹窗后将无法再次查看。" class="mb-12" />
        <div class="issued-token mono">{{ tokenIssued }}</div>
        <div class="issued-actions">
          <el-button type="primary" @click="copyIssued">复制 token</el-button>
          <span class="muted">关闭后如需更换，只能再次重置。</span>
        </div>
      </template>
      <template #footer>
        <template v-if="!tokenIssued">
          <el-button @click="tokenVisible = false">取消</el-button>
          <el-button type="primary" :loading="tokenSubmitting" @click="submitToken">确认保存</el-button>
        </template>
        <el-button v-else type="primary" @click="closeToken">我已保存，关闭</el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.banner {
  margin-bottom: 14px;
}

.banner-close {
  margin-left: 8px;
}

.banner code {
  background: rgb(0 0 0 / 5%);
  padding: 0 4px;
  border-radius: 3px;
}

.ml-4 {
  margin-left: 4px;
}

.ml-8 {
  margin-left: 8px;
}

.mb-12 {
  margin-bottom: 12px;
}

.text-warn {
  color: var(--el-color-warning);
  font-weight: 600;
}

.text-danger {
  color: var(--el-color-danger);
}

.issued-token {
  padding: 12px 14px;
  background: #f7f8fa;
  border: 1px dashed #dcdfe6;
  border-radius: 6px;
  font-size: 13px;
  word-break: break-all;
  user-select: all;
}

.issued-actions {
  display: flex;
  align-items: center;
  gap: 12px;
  margin-top: 14px;
}
</style>
