<script setup lang="ts">
// 配置中心框架（docs/05 §3.5）：顶部 tab 只做导航，内容由下方唯一 router-view 渲染
// （避免每个 tab-pane 各挂一个 router-view 导致同一页面重复挂载、重复请求）。
import { computed } from 'vue'
import { useRoute, useRouter } from 'vue-router'

const route = useRoute()
const router = useRouter()

const TABS = [
  { name: '/settings/rates', label: '汇率' },
  { name: '/settings/fees', label: '费率' },
  { name: '/settings/vip-groups', label: 'VIP 群' },
  { name: '/settings/keyword-groups', label: '通道关键词' },
  { name: '/settings/templates', label: '话术模板' },
]

const active = computed({
  get: () => route.path,
  set: (value: string) => {
    if (value !== route.path) void router.push(value)
  },
})
</script>

<template>
  <div class="page">
    <el-tabs v-model="active" class="settings-tabs">
      <el-tab-pane v-for="tab in TABS" :key="tab.name" :name="tab.name" :label="tab.label" />
    </el-tabs>

    <div class="settings-body">
      <router-view v-slot="{ Component }">
        <component :is="Component" />
      </router-view>
    </div>
  </div>
</template>

<style scoped>
.settings-tabs {
  margin-bottom: 4px;
}

.settings-tabs :deep(.el-tabs__header) {
  margin-bottom: 14px;
}

.settings-tabs :deep(.el-tabs__content) {
  display: none;
}

.settings-body {
  background: #fff;
  border-radius: 6px;
  padding: 16px 18px;
  box-shadow: 0 1px 2px rgb(0 0 0 / 4%);
}
</style>
