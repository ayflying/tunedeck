<script setup lang="ts">
import type { CompareOutput } from '@/types/api'

defineProps<{
  output: Pick<CompareOutput, 'thinking' | 'reply'>
  pending?: boolean
}>()
</script>

<template>
  <div class="reply-body">
    <details v-if="output.thinking" :open="pending && !output.reply">
      <summary>{{ pending && !output.reply ? '正在思考…' : '思考过程' }}</summary>
      <div class="text">{{ output.thinking }}</div>
    </details>
    <div v-if="output.reply" class="text">{{ output.reply }}</div>
    <span v-else-if="!pending || !output.thinking" class="hint">{{ pending ? '等待模型输出…' : '（模型未输出正文）' }}</span>
  </div>
</template>

<style scoped>
.reply-body {
  padding: 14px 16px;
  font-size: 14px;
  line-height: 1.72;
  min-height: 104px;
  color: var(--ink-primary);
}
.text { white-space: pre-wrap; overflow-wrap: anywhere; }
details, .hint { color: var(--ink-secondary); font-size: 13px; }
details { margin-bottom: 10px; }
details .text { margin-top: 6px; padding-left: 12px; border-left: 2px solid var(--line-strong); }
summary { cursor: pointer; width: fit-content; }
summary:hover { color: var(--accent); }
summary:focus-visible { outline: 2px solid var(--accent); outline-offset: 2px; }
</style>
