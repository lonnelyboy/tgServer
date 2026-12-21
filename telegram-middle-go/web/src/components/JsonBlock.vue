<script setup lang="ts">
// JSON 展示块（docs/05 §7 第 3 条）：只走文本节点 `<pre>{{ }}</pre>`，绝不 v-html。
import { computed } from 'vue'
import { prettyJson } from '@/utils/format'

const props = withDefaults(
  defineProps<{
    value: unknown
    /** 空值时显示的占位符 */
    empty?: string
    /** 更高的最大高度 */
    tall?: boolean
  }>(),
  { empty: '（空）', tall: false },
)

const text = computed(() => {
  const out = prettyJson(props.value)
  return out === '' ? props.empty : out
})
</script>

<template>
  <pre class="pre-block" :class="{ 'is-tall': tall }">{{ text }}</pre>
</template>
