<script setup lang="ts">
// 字符串数组编辑器：el-tag 列表 + 输入框回车追加；支持自定义分隔符批量粘贴。
import { computed, ref } from 'vue'

const props = withDefaults(
  defineProps<{
    modelValue: string[]
    placeholder?: string
    /** 是否允许重复值 */
    allowDuplicate?: boolean
    disabled?: boolean
  }>(),
  { placeholder: '输入后回车添加', allowDuplicate: false, disabled: false },
)

const emit = defineEmits<{ 'update:modelValue': [value: string[]] }>()

const input = ref('')

const value = computed(() => props.modelValue ?? [])


/** 支持一次粘贴多个值（逗号 / 换行 / 中文逗号 / 分号） */
function commit(): void {
  const raw = input.value
  if (!raw.trim()) {
    input.value = ''
    return
  }
  const parts = raw.split(/[\s,，;；]+/).filter((p) => p.trim() !== '')
  const current = [...value.value]
  for (const p of parts) {
    const text = p.trim()
    if (!text) continue
    if (!props.allowDuplicate && current.includes(text)) continue
    current.push(text)
  }
  emit('update:modelValue', current)
  input.value = ''
}

function remove(index: number): void {
  const next = [...value.value]
  next.splice(index, 1)
  emit('update:modelValue', next)
}

function onBackspace(): void {
  if (input.value !== '') return
  if (value.value.length === 0) return
  remove(value.value.length - 1)
}
</script>

<template>
  <div class="tag-input" :class="{ 'is-disabled': disabled }">
    <el-tag
      v-for="(item, index) in value"
      :key="`${item}-${index}`"
      class="tag-input__tag"
      :closable="!disabled"
      type="info"
      @close="remove(index)"
    >
      {{ item }}
    </el-tag>
    <el-input
      v-model="input"
      class="tag-input__input"
      size="small"
      :disabled="disabled"
      :placeholder="placeholder"
      @keydown.enter.prevent="commit"
      @keydown.backspace="onBackspace"
      @blur="commit"
    />
  </div>
</template>

<style scoped>
.tag-input {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
  width: 100%;
  min-height: 32px;
}

.tag-input.is-disabled {
  opacity: 0.7;
}

.tag-input__tag {
  max-width: 100%;
}

.tag-input__input {
  width: 150px;
  flex: 0 0 150px;
}
</style>
