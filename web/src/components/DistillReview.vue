<script setup lang="ts">
import { computed, ref } from 'vue'
import type { ReviewItem } from '@/api/distill'

const props = defineProps<{ items: ReviewItem[]; locked: boolean }>()
const emit = defineEmits<{ toggle: [item: ReviewItem] }>()
const category = ref('')
const subset = ref('all')
const categories = computed(() => [...new Set(props.items.map(item => item.category))])
const filtered = computed(() => props.items.filter(item => {
  if (category.value && category.value !== item.category) return false
  if (subset.value === 'evaluation') return item.evaluation
  if (subset.value === 'training') return !item.evaluation
  return true
}))
</script>

<template>
  <div>
    <div class="filters">
      <select v-model="category" class="select" aria-label="问答分类">
        <option value="">全部分类</option>
        <option v-for="c in categories" :key="c" :value="c">{{ c }}</option>
      </select>
      <select v-model="subset" class="select" aria-label="题目用途">
        <option value="all">全部用途</option>
        <option value="training">训练问答</option>
        <option value="evaluation">验收题</option>
      </select>
      <span>共 {{ filtered.length }} 题，核对回答与出处后勾选训练问答。验收题仅供测试。</span>
    </div>
    <article v-for="item in filtered" :key="item.question">
      <div class="question">
        <input v-if="!item.evaluation" type="checkbox" :aria-label="`审核通过：${item.question}`"
          :disabled="locked" :checked="item.approved" @change="emit('toggle', item)" />
        <span v-else class="badge badge-running">验收</span>
        <span class="badge badge-neutral">{{ item.category }}</span>
        <strong>{{ item.question }}</strong>
      </div>
      <p>{{ item.answer }}</p>
      <small>出处：{{ item.sources?.join('；') || '未提供' }}</small>
    </article>
    <p v-if="!filtered.length">暂无匹配的题目，请调整筛选条件。</p>
  </div>
</template>

<style scoped>
.filters, .question { display: flex; align-items: center; gap: 8px; }
.filters { flex-wrap: wrap; font-size: 13px; color: var(--ink-secondary); padding-bottom: 10px; }
.select { width: auto; }
article { padding: 14px 0; border-top: 1px solid var(--line-subtle); }
article:has(:checked) { background: var(--accent-soft); }
input { width: 18px; height: 18px; flex: none; accent-color: var(--accent); }
p { white-space: pre-wrap; margin: 6px 0; }
small { color: var(--ink-secondary); font-size: 13px; }
@media (max-width: 600px) { .select, p { font-size: 16px; } }
</style>
