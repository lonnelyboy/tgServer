<script setup lang="ts">
// 页面标题栏：标题 + 可选说明 + 右侧操作区。
withDefaults(
  defineProps<{
    title: string
    subtitle?: string
  }>(),
  { subtitle: '' },
)
</script>

<template>
  <div class="page-header">
    <div class="page-header__main">
      <h2 class="page-header__title">{{ title }}</h2>
      <span v-if="subtitle" class="page-header__subtitle">{{ subtitle }}</span>
    </div>
    <div class="page-header__actions">
      <slot name="actions" />
    </div>
  </div>
</template>

<style scoped>
.page-header {
  display: flex;
  align-items: center;
  gap: 12px;
  margin-bottom: 14px;
}

.page-header__main {
  display: flex;
  align-items: baseline;
  gap: 10px;
  flex: 1;
  min-width: 0;
}

.page-header__title {
  margin: 0;
  font-size: 18px;
  font-weight: 600;
  color: #303133;
}

.page-header__subtitle {
  color: #909399;
  font-size: 13px;
}

.page-header__actions {
  display: flex;
  align-items: center;
  gap: 8px;
}
</style>
