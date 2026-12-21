<script setup lang="ts">
// 系统（docs/05 §3.10）：紧急开关（二次确认）、调度 tick（展示返回计数与 details JSON）、版本信息。
import { computed, onMounted, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import * as adminApi from '@/api/admin'
import type {
  HealthResponse,
  OverviewResponse,
  SchedulerTickResult,
  SettingsMetaResponse,
} from '@/types/admin'
import { formatTime } from '@/utils/format'
import { useStatusStore } from '@/stores/status'
import PageHeader from '@/components/PageHeader.vue'
import JsonBlock from '@/components/JsonBlock.vue'

const status = useStatusStore()

const meta = ref<SettingsMetaResponse | null>(null)
const health = ref<HealthResponse | null>(null)
const overview = ref<OverviewResponse | null>(null)
const loading = ref(false)

const killEnabled = ref(false)
const killSaving = ref(false)

const tickLoading = ref(false)
const tickResult = ref<SchedulerTickResult | null>(null)

async function load(): Promise<void> {
  loading.value = true
  const [metaRes, healthRes, overviewRes] = await Promise.allSettled([
    adminApi.getSettingsMeta(),
    adminApi.getHealth(),
    adminApi.getOverview(),
  ])
  if (metaRes.status === 'fulfilled') meta.value = metaRes.value
  if (healthRes.status === 'fulfilled') health.value = healthRes.value
  if (overviewRes.status === 'fulfilled') {
    overview.value = overviewRes.value
    killEnabled.value = overviewRes.value.kill_switch?.enabled === true
    status.setKillSwitch(overviewRes.value.kill_switch?.enabled ?? null)
    status.setAccounts(overviewRes.value.accounts.online, overviewRes.value.accounts.total)
  }
  loading.value = false
}

onMounted(load)

async function toggleKill(next: boolean): Promise<void> {
  if (next === killEnabled.value) return
  if (next) {
    try {
      await ElMessageBox.confirm(
        '开启后所有入站事件将被忽略（只记 IGNORED kill_switch），下行队列也不会发送。确定开启？',
        '开启紧急开关',
        { confirmButtonText: '确认开启', cancelButtonText: '取消', type: 'error' },
      )
    } catch {
      return
    }
  } else {
    try {
      await ElMessageBox.confirm('关闭紧急开关，恢复正常处理入站事件与下行发送？', '关闭紧急开关', {
        confirmButtonText: '确认关闭',
        cancelButtonText: '取消',
        type: 'warning',
      })
    } catch {
      return
    }
  }
  killSaving.value = true
  try {
    const res = await adminApi.setKillSwitch(next)
    killEnabled.value = res.enabled
    status.setKillSwitch(res.enabled)
    ElMessage.success(res.enabled ? '紧急开关已开启' : '紧急开关已关闭')
  } finally {
    killSaving.value = false
  }
}

async function runTick(): Promise<void> {
  tickLoading.value = true
  try {
    const res = await adminApi.schedulerTick()
    tickResult.value = res
    ElMessage.success(
      `tick 完成：humanized ${res.humanized}，repliedAbnormal ${res.repliedAbnormal}，requeuedOutbound ${res.requeuedOutbound}`,
    )
  } finally {
    tickLoading.value = false
  }
}

const killTagType = computed(() => (killEnabled.value ? 'danger' : 'success'))
const killText = computed(() => (killEnabled.value ? '已开启（忽略全部入站）' : '未开启（正常运行）'))
</script>

<template>
  <div v-loading="loading" class="page">
    <PageHeader title="系统" subtitle="紧急开关 / 调度 tick / 版本信息">
      <template #actions>
        <el-button @click="load">刷新</el-button>
      </template>
    </PageHeader>

    <div class="page-card">
      <h4 class="section-title">紧急开关（kill switch）</h4>
      <div class="kill-row">
        <el-tag :type="killTagType" effect="dark" size="large">{{ killText }}</el-tag>
        <el-switch :model-value="killEnabled" :loading="killSaving" size="large"
          @update:model-value="(v: string | number | boolean) => toggleKill(Boolean(v))" />
        <span class="muted">
          开启时：所有入站事件只记录 IGNORED kill_switch，不调用 AI、不发送下行。
        </span>
      </div>
    </div>

    <div class="page-card">
      <h4 class="section-title">调度 tick（手动巡检）</h4>
      <div class="tick-row">
        <el-button type="primary" :loading="tickLoading" @click="runTick">执行一次 tick</el-button>
        <span class="muted">等价于调度器的一个周期：人工接管超时回迁、异常补发、下行重排队。</span>
      </div>

      <template v-if="tickResult">
        <div class="tick-stats">
          <div class="tick-stat">
            <div class="muted">humanized</div>
            <div class="tick-value">{{ tickResult.humanized }}</div>
          </div>
          <div class="tick-stat">
            <div class="muted">repliedAbnormal</div>
            <div class="tick-value">{{ tickResult.repliedAbnormal }}</div>
          </div>
          <div class="tick-stat">
            <div class="muted">requeuedOutbound</div>
            <div class="tick-value">{{ tickResult.requeuedOutbound }}</div>
          </div>
        </div>
        <h5 class="sub-title">details</h5>
        <JsonBlock :value="tickResult.details" empty="（本次无变更）" />
      </template>
    </div>

    <div class="page-card">
      <h4 class="section-title">版本信息</h4>
      <dl class="detail-grid">
        <dt>服务名</dt>
        <dd class="mono">{{ health?.name || '—' }}</dd>
        <dt>场景包</dt>
        <dd class="mono">{{ health ? `${health.pack} v${health.version}` : '—' }}</dd>
        <dt>构建版本</dt>
        <dd class="mono">{{ health?.build || '—（/v1/health 未提供 build 字段）' }}</dd>
        <dt>健康状态</dt>
        <dd>
          <el-tag v-if="health" :type="health.ok ? 'success' : 'danger'" size="small">
            {{ health.ok ? 'ok' : '异常' }}
          </el-tag>
          <span v-else class="muted">—</span>
        </dd>
        <dt>设置版本</dt>
        <dd class="mono">{{ meta?.version ?? '—' }}</dd>
        <dt>最近设置更新</dt>
        <dd class="mono">{{ meta ? `${meta.updated_by || '—'} · ${formatTime(meta.updated_at)}` : '—' }}</dd>
        <dt>服务端时间</dt>
        <dd class="mono">{{ overview ? formatTime(overview.server_time) : '—' }}</dd>
        <dt>在线账号</dt>
        <dd class="mono">{{ overview ? `${overview.accounts.online}/${overview.accounts.total}` : '—' }}</dd>
      </dl>
    </div>

    <div v-if="meta?.audit?.length" class="page-card">
      <h4 class="section-title">最近设置审计（settings/meta 返回最近 50 条）</h4>
      <el-table :data="meta.audit" size="small" row-key="id" empty-text="—">
        <el-table-column label="时间" width="170">
          <template #default="{ row }">
            <span class="mono">{{ formatTime(row.createdAt) }}</span>
          </template>
        </el-table-column>
        <el-table-column label="操作人" width="120">
          <template #default="{ row }">
            <span class="mono">{{ row.actor || '—' }}</span>
          </template>
        </el-table-column>
        <el-table-column prop="action" label="动作" width="200">
          <template #default="{ row }">
            <span class="mono">{{ row.action }}</span>
          </template>
        </el-table-column>
        <el-table-column label="detail" min-width="320">
          <template #default="{ row }">
            <span class="mono muted">{{ JSON.stringify(row.detail ?? {}) }}</span>
          </template>
        </el-table-column>
      </el-table>
    </div>
  </div>
</template>

<style scoped>
.section-title {
  margin: 0 0 12px;
  font-size: 14px;
  font-weight: 600;
  color: #303133;
}

.kill-row {
  display: flex;
  align-items: center;
  gap: 14px;
}

.tick-row {
  display: flex;
  align-items: center;
  gap: 12px;
}

.tick-stats {
  display: flex;
  gap: 28px;
  margin-top: 16px;
}

.tick-stat {
  min-width: 120px;
}

.tick-value {
  font-size: 22px;
  font-weight: 600;
  margin-top: 2px;
}

.sub-title {
  margin: 16px 0 6px;
  font-size: 12px;
  color: #909399;
  font-weight: 500;
}
</style>
