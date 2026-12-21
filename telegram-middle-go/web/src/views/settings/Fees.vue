<script setup lang="ts">
// 费率（docs/05 §3.5）：GET/PUT /v1/admin/fees；两套 collect_pct（代收）/ payout_pct（代付），[0, 100)，2 位小数。
// 响应字段为旧接口 camelCase：collectPct / payoutPct。
import { computed, onMounted, reactive, ref } from 'vue'
import { ElMessage } from 'element-plus'
import * as adminApi from '@/api/admin'
import type { FeeView, RateScope } from '@/types/admin'
import { RATE_SCOPES } from '@/types/admin'
import { formatTime } from '@/utils/format'
import PageHeader from '@/components/PageHeader.vue'

interface CardState {
  collect: number
  payout: number
  saving: boolean
  view: FeeView | null
}

const cards = reactive<Record<RateScope, CardState>>({
  NORMAL: { collect: 0, payout: 0, saving: false, view: null },
  VIP: { collect: 0, payout: 0, saving: false, view: null },
})

const version = ref<number | null>(null)
const loading = ref(false)

const SCOPE_LABEL: Record<RateScope, string> = { NORMAL: '普通群 NORMAL', VIP: 'VIP 群' }

async function load(): Promise<void> {
  loading.value = true
  try {
    const res = await adminApi.getFees()
    version.value = res.version ?? null
    for (const scope of RATE_SCOPES) {
      const view = res[scope] ?? null
      cards[scope].view = view
      if (view) {
        cards[scope].collect = Number(view.collectPct) || 0
        cards[scope].payout = Number(view.payoutPct) || 0
      }
    }
  } finally {
    loading.value = false
  }
}

onMounted(load)

function preview(scope: RateScope): string {
  const c = cards[scope]
  return `代收 ${c.collect.toFixed(2)}% 代付 ${c.payout.toFixed(2)}%`
}

async function save(scope: RateScope): Promise<void> {
  const card = cards[scope]
  if (card.collect < 0 || card.collect >= 100 || card.payout < 0 || card.payout >= 100) {
    ElMessage.warning('费率必须在 [0, 100) 之间（不含 100）')
    return
  }
  card.saving = true
  try {
    const res = await adminApi.updateFee({
      scope,
      collect_pct: Number(card.collect.toFixed(2)),
      payout_pct: Number(card.payout.toFixed(2)),
    })
    version.value = res.meta?.version ?? version.value
    ElMessage.success(`${SCOPE_LABEL[scope]} 费率已保存`)
    await load()
  } finally {
    card.saving = false
  }
}

const dirtyHint = computed(() => '修改后需点保存才会生效；服务端 settings 缓存 60s 内刷新。')
</script>

<template>
  <div v-loading="loading">
    <PageHeader title="费率" :subtitle="version !== null ? `设置版本 ${version}` : '代收 / 代付百分比'">
      <template #actions>
        <el-button @click="load">刷新</el-button>
      </template>
    </PageHeader>

    <div class="fee-grid">
      <div v-for="scope in RATE_SCOPES" :key="scope" class="fee-card">
        <div class="fee-card__head">
          <strong>{{ SCOPE_LABEL[scope] }}</strong>
          <span class="muted mono">{{ scope }}</span>
        </div>

        <el-form label-width="76px" label-position="left">
          <el-form-item label="代收 %">
            <el-input-number v-model="cards[scope].collect" :min="0" :max="99.99" :step="0.1" :precision="2"
              controls-position="right" style="width: 170px" />
          </el-form-item>
          <el-form-item label="代付 %">
            <el-input-number v-model="cards[scope].payout" :min="0" :max="99.99" :step="0.1" :precision="2"
              controls-position="right" style="width: 170px" />
          </el-form-item>
        </el-form>

        <div class="fee-preview">
          <span class="muted">预览：</span>
          <span class="mono">{{ preview(scope) }}</span>
        </div>

        <div class="fee-card__foot muted mono">
          <span v-if="cards[scope].view">
            更新：{{ cards[scope].view.updatedBy || '—' }} · {{ formatTime(cards[scope].view.updatedAt) }}
          </span>
          <span v-else>尚未加载</span>
        </div>

        <div class="fee-card__actions">
          <el-button type="primary" :loading="cards[scope].saving" @click="save(scope)">保存</el-button>
        </div>
      </div>
    </div>

    <p class="muted tip">{{ dirtyHint }}</p>
  </div>
</template>

<style scoped>
.fee-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 14px;
}

.fee-card {
  background: #fff;
  border: 1px solid #ebeef5;
  border-radius: 6px;
  padding: 16px 18px;
}

.fee-card__head {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  margin-bottom: 12px;
  font-size: 15px;
}

.fee-preview {
  margin: 4px 0 2px;
  font-size: 13px;
}

.fee-card__foot {
  margin-top: 8px;
  font-size: 12px;
}

.fee-card__actions {
  display: flex;
  justify-content: flex-end;
  margin-top: 14px;
}

.tip {
  margin-top: 14px;
  font-size: 12px;
}
</style>
