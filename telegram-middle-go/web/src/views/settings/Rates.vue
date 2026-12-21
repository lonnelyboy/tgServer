<script setup lang="ts">
// 汇率（docs/05 §3.5）：GET /v1/admin/rates → NORMAL / VIP 两套（rate 4 位小数、mode MANUAL/BOT）。
// 保存 PUT /v1/admin/rates {scope, rate, mode, actor}；页脚显示 updatedBy/updatedAt（旧接口 camelCase）。
import { onMounted, reactive, ref } from 'vue'
import { ElMessage } from 'element-plus'
import * as adminApi from '@/api/admin'
import type { RateMode, RateScope, RateView } from '@/types/admin'
import { RATE_SCOPES } from '@/types/admin'
import { formatTime } from '@/utils/format'
import PageHeader from '@/components/PageHeader.vue'

interface CardState {
  rate: number
  mode: RateMode
  loading: boolean
  saving: boolean
  view: RateView | null
}

const cards = reactive<Record<RateScope, CardState>>({
  NORMAL: { rate: 0, mode: 'MANUAL', loading: false, saving: false, view: null },
  VIP: { rate: 0, mode: 'MANUAL', loading: false, saving: false, view: null },
})

const version = ref<number | null>(null)
const loading = ref(false)

const SCOPE_LABEL: Record<RateScope, string> = { NORMAL: '普通群 NORMAL', VIP: 'VIP 群' }

async function load(): Promise<void> {
  loading.value = true
  try {
    const res = await adminApi.getRates()
    version.value = res.version ?? null
    for (const scope of RATE_SCOPES) {
      const view = res[scope] ?? null
      cards[scope].view = view
      if (view) {
        cards[scope].rate = Number(view.rate) || 0
        cards[scope].mode = view.mode === 'BOT' ? 'BOT' : 'MANUAL'
      }
    }
  } finally {
    loading.value = false
  }
}

onMounted(load)

async function save(scope: RateScope): Promise<void> {
  const card = cards[scope]
  if (!Number.isFinite(card.rate) || card.rate <= 0) {
    ElMessage.warning('汇率必须大于 0')
    return
  }
  card.saving = true
  try {
    const res = await adminApi.updateRate({ scope, rate: Number(card.rate.toFixed(4)), mode: card.mode })
    version.value = res.meta?.version ?? version.value
    ElMessage.success(`${SCOPE_LABEL[scope]} 汇率已保存`)
    await load()
  } finally {
    card.saving = false
  }
}
</script>

<template>
  <div v-loading="loading">
    <PageHeader title="汇率" :subtitle="version !== null ? `设置版本 ${version}` : 'NORMAL / VIP 两套汇率'">
      <template #actions>
        <el-button @click="load">刷新</el-button>
      </template>
    </PageHeader>

    <div class="rate-grid">
      <div v-for="scope in RATE_SCOPES" :key="scope" class="rate-card">
        <div class="rate-card__head">
          <strong>{{ SCOPE_LABEL[scope] }}</strong>
          <span class="muted mono">{{ scope }}</span>
        </div>

        <el-form label-width="88px" label-position="left">
          <el-form-item label="汇率">
            <el-input-number v-model="cards[scope].rate" :min="0" :max="1000000" :step="0.01" :precision="4"
              controls-position="right" style="width: 200px" />
            <span class="muted ml-8">1 USDT ≈ ? BRL</span>
          </el-form-item>
          <el-form-item label="来源模式">
            <el-radio-group v-model="cards[scope].mode">
              <el-radio value="MANUAL">MANUAL 手动</el-radio>
              <el-radio value="BOT">BOT 发 /cu 解析</el-radio>
            </el-radio-group>
          </el-form-item>
        </el-form>

        <div class="rate-card__foot muted mono">
          <span v-if="cards[scope].view">
            更新：{{ cards[scope].view.updatedBy || '—' }} · {{ formatTime(cards[scope].view.updatedAt) }}
          </span>
          <span v-else>尚未加载</span>
        </div>

        <div class="rate-card__actions">
          <el-button type="primary" :loading="cards[scope].saving" @click="save(scope)">保存</el-button>
        </div>
      </div>
    </div>

    <el-alert type="info" :closable="false" show-icon class="hint"
      title="BOT 模式：服务端会向群内发送 /cu 命令并按回复解析汇率；MANUAL 模式使用这里填写的固定值。" />
  </div>
</template>

<style scoped>
.rate-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 14px;
}

.rate-card {
  background: #fff;
  border: 1px solid #ebeef5;
  border-radius: 6px;
  padding: 16px 18px;
}

.rate-card__head {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  margin-bottom: 12px;
  font-size: 15px;
}

.rate-card__foot {
  margin-top: 4px;
  font-size: 12px;
}

.rate-card__actions {
  display: flex;
  justify-content: flex-end;
  margin-top: 14px;
}

.ml-8 {
  margin-left: 8px;
}

.hint {
  margin-top: 14px;
}
</style>
