<script setup lang="ts">
// 功能开关：场景能力 + 群是否处理消息。
import { computed, onMounted, ref } from 'vue'
import { ElMessage } from 'element-plus'
import * as adminApi from '@/api/admin'
import type { FeatureItem, GroupPolicy, GroupPolicyInput } from '@/types/admin'
import PageHeader from '@/components/PageHeader.vue'
import TagInput from '@/components/TagInput.vue'

interface GroupChoice {
  chat_id: number
  title: string
  account_id: string
  enabled: boolean
  registered: boolean
  policy?: GroupPolicy
}

const items = ref<FeatureItem[]>([])
const groups = ref<GroupChoice[]>([])
const loading = ref(false)
const savingId = ref('')
const groupSaving = ref<number | 'all' | ''>('')
const loadError = ref('')
const groupError = ref('')
const debounceSec = ref(4)
const debounceSaving = ref(false)
const debounceError = ref('')
const botReplyTimeoutSec = ref(90)
const botReplyTimeoutSaving = ref(false)
const botReplyTimeoutError = ref('')
const queryBots = ref<string[]>([])
const supportAccounts = ref<string[]>([])
const supportNickPrefixes = ref<string[]>([])
const opsRolesSaving = ref(false)
const opsRolesError = ref('')

const trxOn = computed(() => items.value.find((i) => i.id === 'trx')?.enabled === true)
const enabledCount = computed(() => items.value.filter((i) => i.enabled).length)
const enabledGroupCount = computed(() => groups.value.filter((g) => g.enabled).length)
const allGroupsChecked = computed(() => groups.value.length > 0 && groups.value.every((g) => g.enabled))
const someGroupsChecked = computed(() => groups.value.some((g) => g.enabled) && !allGroupsChecked.value)

async function loadFeatures(): Promise<void> {
  const res = await adminApi.getFeatures()
  items.value = res.items ?? []
}

async function loadDebounce(): Promise<void> {
  const res = await adminApi.getDebounce()
  debounceSec.value = Number.isFinite(res.seconds) ? res.seconds : 4
}

async function loadBotReplyTimeout(): Promise<void> {
  const res = await adminApi.getBotReplyTimeout()
  botReplyTimeoutSec.value = Number.isFinite(res.seconds) ? res.seconds : 90
}

async function loadOpsRoles(): Promise<void> {
  const res = await adminApi.getOpsRoles()
  queryBots.value = [...(res.query_bots ?? [])]
  supportAccounts.value = [...(res.support_accounts ?? [])]
  supportNickPrefixes.value = [...(res.support_nick_prefixes ?? [])]
}

async function loadAllPolicies(): Promise<GroupPolicy[]> {
  const itemsOut: GroupPolicy[] = []
  let page = 1
  for (;;) {
    const res = await adminApi.listGroups({ page, page_size: 200 })
    itemsOut.push(...(res.items ?? []))
    if (itemsOut.length >= (res.total ?? 0) || (res.items ?? []).length === 0) break
    page += 1
  }
  return itemsOut
}

function chatLabel(chatId: number, title?: string): string {
  const name = (title || '').trim()
  return name && name !== String(chatId) ? name : String(chatId)
}

function rememberChat(
  byId: Map<number, GroupChoice>,
  chatId: number,
  accountId: string,
  title?: string,
): void {
  const current = byId.get(chatId)
  const label = chatLabel(chatId, title)
  if (!current) {
    byId.set(chatId, {
      chat_id: chatId,
      title: label,
      account_id: accountId,
      enabled: false,
      registered: false,
    })
    return
  }
  if (label !== String(chatId)) current.title = label
  if (!current.account_id && accountId) current.account_id = accountId
}

async function loadGroups(): Promise<void> {
  const [policies, liveRes, logsRes, watchedRes] = await Promise.all([
    loadAllPolicies(),
    adminApi.listLiveMessages({ limit: 500 }),
    adminApi.listLogs({ page: 1, page_size: 200 }),
    adminApi.listWatchedGroups(),
  ])
  const byId = new Map<number, GroupChoice>()
  for (const policy of policies) {
    byId.set(policy.chat_id, {
      chat_id: policy.chat_id,
      title: chatLabel(policy.chat_id, policy.title),
      account_id: policy.account_id,
      enabled: policy.enabled,
      registered: true,
      policy,
    })
  }
  for (const row of watchedRes.items ?? []) {
    rememberChat(byId, row.chat_id, row.account_id, row.title)
  }
  for (const row of liveRes.items ?? []) {
    rememberChat(byId, row.chat_id, row.account_id, row.chat_title)
  }
  for (const row of logsRes.items ?? []) {
    rememberChat(byId, row.chat_id, row.account_id)
  }
  groups.value = Array.from(byId.values()).sort((a, b) => a.title.localeCompare(b.title, 'zh-CN'))
}

async function load(): Promise<void> {
  loading.value = true
  loadError.value = ''
  groupError.value = ''
  debounceError.value = ''
  botReplyTimeoutError.value = ''
  opsRolesError.value = ''
  try {
    await Promise.all([loadFeatures(), loadDebounce(), loadBotReplyTimeout(), loadOpsRoles()])
  } catch (err) {
    loadError.value = err instanceof Error ? err.message : String(err)
  }
  try {
    await loadGroups()
  } catch (err) {
    groupError.value = err instanceof Error ? err.message : String(err)
  } finally {
    loading.value = false
  }
}

onMounted(load)

async function onToggle(item: FeatureItem, enabled: boolean): Promise<void> {
  const prev = item.enabled
  item.enabled = enabled
  savingId.value = item.id
  try {
    const res = await adminApi.updateFeatures({ [item.id]: enabled })
    items.value = res.items ?? items.value
    ElMessage.success(`${item.name} 已${enabled ? '开启' : '关闭'}`)
  } catch {
    item.enabled = prev
  } finally {
    savingId.value = ''
  }
}

async function setTrxOnly(): Promise<void> {
  savingId.value = '*'
  try {
    const patch: Record<string, boolean> = {}
    for (const item of items.value) {
      patch[item.id] = item.id === 'trx'
    }
    const res = await adminApi.updateFeatures(patch)
    items.value = res.items ?? []
    ElMessage.success('已设为仅 TRX')
  } finally {
    savingId.value = ''
  }
}

function toInput(policy: GroupPolicy): GroupPolicyInput {
  const { chat_id: _chatId, policy_version: _version, ...rest } = policy
  return { ...rest }
}

async function ensureRegistered(row: GroupChoice): Promise<GroupPolicy> {
  if (row.policy) return row.policy
  if (!row.account_id) {
    throw new Error(`群 ${row.title} 缺少账号，无法开启处理`)
  }
  try {
    const res = await adminApi.createGroup({
      chat_id: row.chat_id,
      account_id: row.account_id,
      title: row.title === String(row.chat_id) ? undefined : row.title,
    })
    row.registered = true
    row.policy = res.group
    row.enabled = res.group.enabled
    return res.group
  } catch {
    const existing = await adminApi.getGroup(row.chat_id)
    row.registered = true
    row.policy = existing.group
    row.enabled = existing.group.enabled
    return existing.group
  }
}

async function setGroupEnabled(row: GroupChoice, enabled: boolean): Promise<void> {
  if (row.enabled === enabled && (enabled ? row.registered : true)) return
  const prev = row.enabled
  row.enabled = enabled
  groupSaving.value = row.chat_id
  try {
    if (enabled) {
      const policy = await ensureRegistered(row)
      if (!policy.enabled) {
        const res = await adminApi.updateGroup(row.chat_id, { ...toInput(policy), enabled: true })
        row.policy = res.group
        row.enabled = res.group.enabled
      }
    } else if (row.policy) {
      const res = await adminApi.updateGroup(row.chat_id, { ...toInput(row.policy), enabled: false })
      row.policy = res.group
      row.enabled = res.group.enabled
    }
    ElMessage.success(`${row.title} 已${enabled ? '开始处理' : '停止处理'}`)
  } catch (err) {
    row.enabled = prev
    ElMessage.error(err instanceof Error ? err.message : String(err))
  } finally {
    groupSaving.value = ''
  }
}

async function setAllGroups(enabled: boolean): Promise<void> {
  if (groups.value.length === 0) return
  groupSaving.value = 'all'
  try {
    if (enabled) {
      for (const row of groups.value) {
        if (row.enabled) continue
        const policy = await ensureRegistered(row)
        if (!policy.enabled) {
          const res = await adminApi.updateGroup(row.chat_id, { ...toInput(policy), enabled: true })
          row.policy = res.group
        }
        row.enabled = true
      }
    } else {
      await adminApi.bulkGroupFlags({ enabled: false })
      for (const row of groups.value) {
        row.enabled = false
        if (row.policy) row.policy.enabled = false
      }
    }
    ElMessage.success(enabled ? '已全选，开始处理这些群消息' : '已取消全选，停止处理群消息')
  } catch (err) {
    ElMessage.error(err instanceof Error ? err.message : String(err))
    await loadGroups()
  } finally {
    groupSaving.value = ''
  }
}

async function saveDebounce(): Promise<void> {
  const seconds = Math.round(Number(debounceSec.value))
  if (!Number.isFinite(seconds) || seconds < 0 || seconds > 60) {
    debounceError.value = '消息抖动必须是 0 到 60 的整数秒'
    return
  }
  debounceSaving.value = true
  debounceError.value = ''
  try {
    const res = await adminApi.updateDebounce(seconds)
    debounceSec.value = res.seconds
    ElMessage.success(`消息抖动已设为 ${res.seconds} 秒`)
  } catch (err) {
    debounceError.value = err instanceof Error ? err.message : String(err)
    await loadDebounce()
  } finally {
    debounceSaving.value = false
  }
}

async function saveBotReplyTimeout(): Promise<void> {
  const seconds = Math.round(Number(botReplyTimeoutSec.value))
  if (!Number.isFinite(seconds) || seconds < 1 || seconds > 600) {
    botReplyTimeoutError.value = '等待回包必须是 1 到 600 的整数秒'
    return
  }
  botReplyTimeoutSaving.value = true
  botReplyTimeoutError.value = ''
  try {
    const res = await adminApi.updateBotReplyTimeout(seconds)
    botReplyTimeoutSec.value = res.seconds
    ElMessage.success(`等待查询机器人回包已设为 ${res.seconds} 秒`)
  } catch (err) {
    botReplyTimeoutError.value = err instanceof Error ? err.message : String(err)
    await loadBotReplyTimeout()
  } finally {
    botReplyTimeoutSaving.value = false
  }
}

async function saveOpsRoles(): Promise<void> {
  opsRolesSaving.value = true
  opsRolesError.value = ''
  try {
    const res = await adminApi.updateOpsRoles({
      query_bots: queryBots.value,
      support_accounts: supportAccounts.value,
      support_nick_prefixes: supportNickPrefixes.value,
    })
    queryBots.value = [...(res.query_bots ?? [])]
    supportAccounts.value = [...(res.support_accounts ?? [])]
    supportNickPrefixes.value = [...(res.support_nick_prefixes ?? [])]
    ElMessage.success('查询机器人和运营客服已保存')
  } catch (err) {
    opsRolesError.value = err instanceof Error ? err.message : String(err)
    await loadOpsRoles()
  } finally {
    opsRolesSaving.value = false
  }
}
</script>

<template>
  <div class="page">
    <PageHeader title="功能开关" subtitle="功能打开后默认不处理消息，只有勾选的测试群才会处理">
      <template #actions>
        <el-button :disabled="savingId !== ''" @click="setTrxOnly">仅 TRX</el-button>
        <el-button :loading="loading" @click="load">刷新</el-button>
      </template>
    </PageHeader>

    <el-alert
      v-if="!trxOn && items.length > 0"
      type="warning"
      show-icon
      :closable="false"
      class="tip"
      title="TRX 流水查单已关闭：收款图/文中的 E 流水不会发 /trx。"
    />
    <el-alert
      v-else-if="trxOn"
      type="success"
      show-icon
      :closable="false"
      class="tip"
      :title="`TRX 已开启 · 共 ${enabledCount} 项功能启用`"
    />

    <el-alert v-if="loadError" type="warning" show-icon :closable="false" :title="`加载失败：${loadError}`" class="tip" />

    <div v-loading="loading" class="page-card debounce-card">
      <div class="group-head">
        <div>
          <strong>消息抖动</strong>
          <p class="muted">同一用户在这段时间内发送、且未被客服引用的消息，会合并成一条再处理。单位是秒。0 表示立即处理。</p>
        </div>
      </div>
      <el-alert v-if="debounceError" type="warning" show-icon :closable="false" :title="debounceError" class="tip" />
      <div class="debounce-row">
        <el-input-number v-model="debounceSec" :min="0" :max="60" :step="1" :disabled="debounceSaving" />
        <span>秒</span>
        <el-button type="primary" :loading="debounceSaving" @click="saveDebounce">保存</el-button>
      </div>
    </div>

    <div v-loading="loading" class="page-card debounce-card">
      <div class="group-head">
        <div>
          <strong>等待查询机器人回包</strong>
          <p class="muted">发出 /trx 等查询命令后，等待机器人回复的最长时间，单位是秒。超时后按群设置回复异常话术。</p>
        </div>
      </div>
      <el-alert v-if="botReplyTimeoutError" type="warning" show-icon :closable="false" :title="botReplyTimeoutError" class="tip" />
      <div class="debounce-row">
        <el-input-number v-model="botReplyTimeoutSec" :min="1" :max="600" :step="1" :disabled="botReplyTimeoutSaving" />
        <span>秒</span>
        <el-button type="primary" :loading="botReplyTimeoutSaving" @click="saveBotReplyTimeout">保存</el-button>
      </div>
    </div>

    <div v-loading="loading" class="page-card debounce-card">
      <div class="group-head">
        <div>
          <strong>查询机器人与运营客服</strong>
          <p class="muted">查询机器人用户名可空，空则任意机器人回包都按查询机器人处理。运营客服按用户名或昵称前缀识别，命中后不进入自动查单。</p>
        </div>
      </div>
      <el-alert v-if="opsRolesError" type="warning" show-icon :closable="false" :title="opsRolesError" class="tip" />
      <div class="ops-roles">
        <label>查询机器人用户名</label>
        <TagInput v-model="queryBots" placeholder="机器人用户名，回车添加" :disabled="opsRolesSaving" />
        <label>运营客服用户名</label>
        <TagInput v-model="supportAccounts" placeholder="用户名，可不带 @，回车添加" :disabled="opsRolesSaving" />
        <label>运营客服昵称前缀</label>
        <TagInput v-model="supportNickPrefixes" placeholder="昵称前缀，回车添加" :disabled="opsRolesSaving" />
        <el-button type="primary" :loading="opsRolesSaving" @click="saveOpsRoles">保存</el-button>
      </div>
    </div>

    <div v-loading="loading" class="page-card">
      <el-table :data="items" size="small" empty-text="暂无功能目录" row-key="id">
        <el-table-column label="功能" min-width="180">
          <template #default="{ row }">
            <div class="feat-name">
              <strong>{{ row.name }}</strong>
              <span class="mono muted">{{ row.id }}</span>
            </div>
          </template>
        </el-table-column>
        <el-table-column prop="desc" label="说明" min-width="280" show-overflow-tooltip />
        <el-table-column label="启用" width="100" align="center" fixed="right">
          <template #default="{ row }">
            <el-switch
              :model-value="row.enabled"
              :loading="savingId === row.id || savingId === '*'"
              @update:model-value="(v: string | number | boolean) => onToggle(row as FeatureItem, Boolean(v))"
            />
          </template>
        </el-table-column>
      </el-table>
      <p class="muted tip-foot">
        保存默认写回场景包 config.json（需配置 PACK_DIR）。关闭某功能后，对应入站路径会跳过，不影响其它已开功能。
      </p>
    </div>

    <div v-loading="loading" class="page-card group-card">
      <div class="group-head">
        <div>
          <strong>群设置（测试）</strong>
          <p class="muted">功能开关打开后，默认仍不处理任何消息。只有这里勾选的群才会进入业务处理；未勾选的群只出现在实时消息里。</p>
        </div>
        <span class="muted">已勾选 {{ enabledGroupCount }}/{{ groups.length }}</span>
      </div>

      <el-alert v-if="groupError" type="warning" show-icon :closable="false" :title="`群列表加载失败：${groupError}`" class="tip" />

      <div v-if="groups.length === 0 && !loading" class="empty muted">还没有可选的群。Telegram 启动并勾选群后会同步到这里。</div>
      <template v-else>
        <el-checkbox
          :model-value="allGroupsChecked"
          :indeterminate="someGroupsChecked"
          :disabled="groupSaving !== '' || groups.length === 0"
          @update:model-value="(v: string | number | boolean) => setAllGroups(Boolean(v))"
        >
          全选
        </el-checkbox>
        <div class="group-list">
          <el-checkbox
            v-for="group in groups"
            :key="group.chat_id"
            :model-value="group.enabled"
            :disabled="groupSaving !== ''"
            @update:model-value="(v: string | number | boolean) => setGroupEnabled(group, Boolean(v))"
          >
            <span class="group-title">{{ group.title }}</span>
            <span class="mono muted">{{ group.chat_id }}</span>
          </el-checkbox>
        </div>
      </template>
    </div>
  </div>
</template>

<style scoped>
.tip {
  margin-bottom: 14px;
}

.feat-name {
  display: flex;
  flex-direction: column;
  gap: 2px;
  line-height: 1.3;
}

.tip-foot {
  margin: 14px 0 0;
  font-size: 12px;
}

.debounce-card,
.group-card {
  margin-top: 14px;
}

.debounce-row {
  display: flex;
  align-items: center;
  gap: 8px;
}

.ops-roles {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.ops-roles label {
  font-size: 13px;
}

.group-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 12px;
}

.group-head p {
  margin: 4px 0 0;
  font-size: 13px;
}

.group-list {
  display: flex;
  flex-direction: column;
  gap: 8px;
  margin-top: 10px;
}

.group-title {
  margin-right: 8px;
}

.empty {
  padding: 12px 0;
}
</style>
