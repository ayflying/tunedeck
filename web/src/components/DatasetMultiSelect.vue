<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type { Dataset } from '@/types/api'

/**
 * 可搜索的同阶段多选数据集下拉框组件。
 * 只展示当前训练模式（PT 或 SFT）匹配的数据集，避免数量增多后占满左侧表单。
 */
const props = defineProps<{
  datasets: Dataset[]
  modelValue: string[]
  stage: 'pt' | 'sft'
}>()

const emit = defineEmits<{
  'update:modelValue': [ids: string[]]
}>()

const rootRef = ref<HTMLElement | null>(null)
const searchInputRef = ref<HTMLInputElement | null>(null)
const open = ref(false)
const keyword = ref('')

const stageLabel = computed(() => (props.stage === 'pt' ? 'PT' : 'SFT'))

const selectedSet = computed(() => new Set(props.modelValue))

const selectedItems = computed(() =>
  props.datasets.filter((d) => selectedSet.value.has(d.id)),
)

const filteredDatasets = computed(() => {
  const q = keyword.value.trim().toLowerCase()
  if (!q) return props.datasets
  return props.datasets.filter(
    (d) =>
      d.name.toLowerCase().includes(q) ||
      d.format.toLowerCase().includes(q) ||
      d.filename.toLowerCase().includes(q),
  )
})

const allFilteredSelected = computed(
  () =>
    filteredDatasets.value.length > 0 &&
    filteredDatasets.value.every((d) => selectedSet.value.has(d.id)),
)

function toggleOpen() {
  if (props.datasets.length === 0) return
  open.value = !open.value
  if (open.value) {
    void nextTick(() => {
      searchInputRef.value?.focus()
    })
  }
}

function closeDropdown() {
  open.value = false
  keyword.value = ''
}

function toggleItem(id: string) {
  const next = new Set(props.modelValue)
  if (next.has(id)) {
    next.delete(id)
  } else {
    next.add(id)
  }
  emit('update:modelValue', Array.from(next))
}

function removeItem(id: string) {
  emit(
    'update:modelValue',
    props.modelValue.filter((item) => item !== id),
  )
}

function toggleSelectAllFiltered() {
  const next = new Set(props.modelValue)
  if (allFilteredSelected.value) {
    for (const ds of filteredDatasets.value) {
      next.delete(ds.id)
    }
  } else {
    for (const ds of filteredDatasets.value) {
      next.add(ds.id)
    }
  }
  emit('update:modelValue', Array.from(next))
}

function clearAll() {
  emit('update:modelValue', [])
}

function formatTag(ds: Dataset): string {
  return ds.format === 'text' ? 'PT' : ds.format
}

function onDocumentMouseDown(ev: MouseEvent) {
  if (!open.value) return
  const target = ev.target as Node | null
  if (rootRef.value && target && !rootRef.value.contains(target)) {
    closeDropdown()
  }
}

function onDocumentKeyDown(ev: KeyboardEvent) {
  if (open.value && ev.key === 'Escape') {
    closeDropdown()
  }
}

watch(
  () => props.stage,
  () => {
    closeDropdown()
  },
)

onMounted(() => {
  document.addEventListener('mousedown', onDocumentMouseDown)
  document.addEventListener('keydown', onDocumentKeyDown)
})

onBeforeUnmount(() => {
  document.removeEventListener('mousedown', onDocumentMouseDown)
  document.removeEventListener('keydown', onDocumentKeyDown)
})
</script>

<template>
  <div ref="rootRef" class="ds-select-root">
    <div v-if="datasets.length === 0" class="ds-empty-hint">
      暂无 {{ stageLabel }} 模式数据集，请先导入对应数据或切换训练模式。
    </div>

    <template v-else>
      <div
        class="ds-trigger"
        :class="{ open }"
        role="combobox"
        tabindex="0"
        :aria-expanded="open"
        @click="toggleOpen"
        @keydown.enter.prevent="toggleOpen"
        @keydown.space.prevent="toggleOpen"
      >
        <div class="ds-trigger-body">
          <span v-if="selectedItems.length === 0" class="ds-placeholder">
            点击选择或搜索 {{ stageLabel }} 数据集（支持多选）…
          </span>
          <div v-else class="ds-chip-list">
            <span
              v-for="ds in selectedItems"
              :key="ds.id"
              class="ds-chip"
              :title="`${ds.name}（${ds.sampleCount} 条）`"
            >
              <span class="ds-chip-text">{{ ds.name }}</span>
              <button
                type="button"
                class="ds-chip-del"
                aria-label="移除该数据集"
                @click.stop="removeItem(ds.id)"
              >
                ×
              </button>
            </span>
          </div>
        </div>
        <span class="ds-caret" :class="{ open }" aria-hidden="true">▾</span>
      </div>

      <div v-if="open" class="ds-dropdown">
        <div class="ds-search-box">
          <input
            ref="searchInputRef"
            v-model="keyword"
            type="text"
            class="input ds-search-input"
            :placeholder="`搜索 ${stageLabel} 数据集名称…`"
            @click.stop
          />
          <button
            v-if="keyword"
            type="button"
            class="ds-search-clear"
            aria-label="清空搜索"
            @click.stop="keyword = ''"
          >
            ×
          </button>
        </div>

        <div class="ds-toolbar">
          <span class="ds-toolbar-meta mono">
            匹配 {{ filteredDatasets.length }} / {{ datasets.length }} 份
          </span>
          <div class="ds-toolbar-actions">
            <button
              v-if="filteredDatasets.length > 0"
              type="button"
              class="ds-action-link"
              @click.stop="toggleSelectAllFiltered"
            >
              {{ allFilteredSelected ? '取消全选' : '全选匹配项' }}
            </button>
            <button
              v-if="modelValue.length > 0"
              type="button"
              class="ds-action-link"
              @click.stop="clearAll"
            >
              清空已选
            </button>
          </div>
        </div>

        <div v-if="filteredDatasets.length === 0" class="ds-no-match">
          未找到匹配「{{ keyword }}」的 {{ stageLabel }} 数据集
        </div>

        <div v-else class="ds-option-list">
          <label
            v-for="ds in filteredDatasets"
            :key="ds.id"
            class="ds-option"
            :class="{ selected: selectedSet.has(ds.id) }"
            :title="ds.name"
            @click.stop
          >
            <input
              type="checkbox"
              :checked="selectedSet.has(ds.id)"
              @change="toggleItem(ds.id)"
            />
            <span class="ds-option-name">{{ ds.name }}</span>
            <span class="badge badge-neutral mono">{{ formatTag(ds) }}</span>
            <span class="ds-option-cnt mono">{{ ds.sampleCount }} 条</span>
          </label>
        </div>
      </div>
    </template>
  </div>
</template>

<style scoped>
.ds-select-root {
  position: relative;
}

.ds-empty-hint {
  padding: 10px 12px;
  border: 1px dashed var(--line-strong);
  border-radius: var(--radius-sm);
  font-size: 12.5px;
  color: var(--ink-secondary);
}

.ds-trigger {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 38px;
  padding: 5px 10px;
  border: 1px solid var(--line-strong);
  border-radius: var(--radius-sm);
  background: var(--bg-surface);
  cursor: pointer;
  transition: border-color 0.15s ease, box-shadow 0.15s ease;
}

.ds-trigger:hover {
  border-color: var(--accent-border, var(--accent));
}

.ds-trigger.open,
.ds-trigger:focus-visible {
  outline: none;
  border-color: var(--accent);
  box-shadow: 0 0 0 2px rgba(37, 99, 235, 0.14);
}

.ds-trigger-body {
  flex: 1;
  min-width: 0;
}

.ds-placeholder {
  font-size: 13px;
  color: var(--ink-muted);
}

.ds-chip-list {
  display: flex;
  flex-wrap: wrap;
  gap: 5px;
  max-height: 84px;
  overflow-y: auto;
}

.ds-chip {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  max-width: 100%;
  padding: 2px 7px;
  border-radius: 5px;
  border: 1px solid var(--accent-border, rgba(37, 99, 235, 0.25));
  background: var(--accent-soft, rgba(37, 99, 235, 0.08));
  color: var(--ink-primary);
  font-size: 12px;
  line-height: 1.4;
}

.ds-chip-text {
  max-width: 220px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.ds-chip-del {
  border: none;
  background: none;
  padding: 0 2px;
  color: var(--ink-muted);
  font-size: 14px;
  line-height: 1;
  cursor: pointer;
}

.ds-chip-del:hover {
  color: var(--signal-err, #dc2626);
}

.ds-caret {
  flex-shrink: 0;
  color: var(--ink-muted);
  font-size: 12px;
  transition: transform 0.15s ease;
}

.ds-caret.open {
  transform: rotate(180deg);
}

.ds-dropdown {
  position: absolute;
  z-index: 40;
  left: 0;
  right: 0;
  top: calc(100% + 5px);
  padding: 8px;
  border: 1px solid var(--line-strong);
  border-radius: var(--radius-sm);
  background: var(--bg-surface);
  box-shadow: 0 10px 26px rgba(15, 23, 42, 0.12);
  display: flex;
  flex-direction: column;
  gap: 7px;
}

.ds-search-box {
  position: relative;
  display: flex;
  align-items: center;
}

.ds-search-input {
  width: 100%;
  height: 32px;
  padding-right: 26px;
  font-size: 12.5px;
}

.ds-search-clear {
  position: absolute;
  right: 6px;
  border: none;
  background: none;
  color: var(--ink-muted);
  font-size: 15px;
  line-height: 1;
  cursor: pointer;
  padding: 2px 4px;
}

.ds-search-clear:hover {
  color: var(--ink-primary);
}

.ds-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 0 2px;
}

.ds-toolbar-meta {
  font-size: 11.5px;
  color: var(--ink-muted);
}

.ds-toolbar-actions {
  display: flex;
  align-items: center;
  gap: 10px;
}

.ds-action-link {
  border: none;
  background: none;
  padding: 0;
  color: var(--accent);
  font-size: 12px;
  cursor: pointer;
  white-space: nowrap;
}

.ds-action-link:hover {
  text-decoration: underline;
}

.ds-no-match {
  padding: 14px 8px;
  text-align: center;
  font-size: 12.5px;
  color: var(--ink-muted);
}

.ds-option-list {
  display: flex;
  flex-direction: column;
  gap: 4px;
  max-height: 220px;
  overflow-y: auto;
}

.ds-option {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 8px;
  border-radius: 6px;
  border: 1px solid transparent;
  background: var(--bg-subtle);
  font-size: 12.5px;
  cursor: pointer;
}

.ds-option:hover {
  border-color: var(--line-strong);
}

.ds-option.selected {
  border-color: var(--accent-border, rgba(37, 99, 235, 0.3));
  background: var(--accent-soft, rgba(37, 99, 235, 0.08));
}

.ds-option-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.ds-option-cnt {
  flex-shrink: 0;
  font-size: 11.5px;
  color: var(--ink-muted);
}
</style>
