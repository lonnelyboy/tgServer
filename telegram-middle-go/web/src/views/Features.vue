<script setup lang="ts">
// 功能开关：GET/PUT /v1/admin/features；默认 TRX 开、其余按需启用。
import { computed, onMounted, ref } from 'vue'
import { ElMessage } from 'element-plus'
import * as adminApi from '@/api/admin'
import type { FeatureItem } from '@/types/admin'
import PageHeader from '@/components/PageHeader.vue'

const items = ref<FeatureItem[]>([])
const loading = ref(false)
const savingId = ref('')
const loadError = ref('')

const trxOn = computed(() => items.value.find((i) => i.id === 'trx')?.enabled === true)
const enabledCount = computed(() => items.value.filter((i) => i.enabled).length)

async function load(): Promise<void> {
  loading.value = true
  loadError.value = ''
  try {
    const res = await adminApi.getFeatures()
    items.value = res.items ?? []
  } catch (err) {
    loadError.value = err instanceof Error ? err.message : String(err)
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
</script>

<template>
  <div class="page">
    <PageHeader title="功能开关" subtitle="按需启停场景能力；当前默认只跑 TRX 流水查单">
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
</style>
