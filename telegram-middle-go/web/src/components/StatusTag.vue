<script setup lang="ts">
// 状态标签：按 kind 把后端枚举值映射为中文文案 + el-tag 类型（+ 小圆点）。
import { computed } from 'vue'

export type StatusKind = 'account' | 'log' | 'outbound' | 'tier' | 'trigger' | 'template' | 'transport'

interface StatusStyle {
  label: string
  type: 'success' | 'info' | 'warning' | 'danger' | 'primary'
  /** 圆点颜色（不传则用 tag 默认色） */
  dot?: string
}

const ACCOUNT: Record<string, StatusStyle> = {
  ACTIVE: { label: 'ACTIVE', type: 'success' },
  PAUSED: { label: 'PAUSED', type: 'info' },
  FLOOD_PAUSED: { label: 'FLOOD_PAUSED', type: 'warning' },
  BANNED: { label: 'BANNED', type: 'danger' },
}

const LOG: Record<string, StatusStyle> = {
  REPLIED: { label: 'REPLIED 已回复', type: 'success' },
  SKIPPED: { label: 'SKIPPED 跳过', type: 'info' },
  HUMAN: { label: 'HUMAN 转人工', type: 'warning' },
  SHADOW: { label: 'SHADOW 影子', type: 'primary' },
  TIMEOUT: { label: 'TIMEOUT 超时', type: 'warning' },
  FAILED: { label: 'FAILED 失败', type: 'danger' },
}

const OUTBOUND: Record<string, StatusStyle> = {
  PENDING: { label: 'PENDING 待发送', type: 'info' },
  DISPATCHED: { label: 'DISPATCHED 已下发', type: 'primary' },
  SENT: { label: 'SENT 已发送', type: 'success' },
  RETRY: { label: 'RETRY 重试中', type: 'warning' },
  FAILED: { label: 'FAILED 失败', type: 'danger' },
  ABORTED: { label: 'ABORTED 已放弃', type: 'info' },
}

const TIER: Record<string, StatusStyle> = {
  L0: { label: 'L0 模板', type: 'info' },
  L1: { label: 'L1 规则', type: 'primary' },
  QUICK: { label: 'QUICK 快答', type: 'primary' },
  L2_TEXT: { label: 'L2 文本', type: 'warning' },
  L2_VISION: { label: 'L2 图片', type: 'warning' },
}

const TRIGGER: Record<string, StatusStyle> = {
  all: { label: '全部消息', type: 'primary' },
  keyword: { label: '关键词', type: 'success' },
  mention: { label: '仅 @', type: 'warning' },
}

const TEMPLATE: Record<string, StatusStyle> = {
  db: { label: 'db 已覆盖', type: 'warning' },
  pack: { label: 'pack 默认', type: 'info' },
}

const TABLES: Record<StatusKind, Record<string, StatusStyle>> = {
  account: ACCOUNT,
  log: LOG,
  outbound: OUTBOUND,
  tier: TIER,
  trigger: TRIGGER,
  template: TEMPLATE,
  transport: {},
}

const props = withDefaults(
  defineProps<{
    value: string | null | undefined
    kind?: StatusKind
    /** 只显示原始值（不做映射） */
    raw?: boolean
  }>(),
  { kind: 'account', raw: false },
)

const style = computed<StatusStyle | null>(() => {
  const v = props.value
  if (v === null || v === undefined || v === '') return null
  if (props.raw) return { label: v, type: 'info' }
  return TABLES[props.kind]?.[v] ?? { label: v, type: 'info' }
})
</script>

<template>
  <span v-if="!style" class="muted">—</span>
  <el-tag v-else :type="style.type" size="small" disable-transitions>{{ style.label }}</el-tag>
</template>
