<script setup lang="ts">
import { onUnmounted, watch } from 'vue'

/**
 * AppModal 统一模态弹框组件。
 * 用于数据集预览、训练任务产物与日志、融合导出详情等所有浮层展示场景，
 * 保持遮罩、Esc/点击关闭、背景滚动锁定、头部操作栏与内部滚动行为完全一致。
 */
const props = withDefaults(
  defineProps<{
    open: boolean
    title: string
    subtitle?: string
    maxWidth?: string
    closeLabel?: string
  }>(),
  {
    subtitle: '',
    maxWidth: '920px',
    closeLabel: '关闭',
  },
)

const emit = defineEmits<{
  close: []
}>()

function onKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape' && props.open) {
    emit('close')
  }
}

watch(
  () => props.open,
  (visible) => {
    if (visible) {
      window.addEventListener('keydown', onKeydown)
      document.body.style.overflow = 'hidden'
    } else {
      window.removeEventListener('keydown', onKeydown)
      document.body.style.overflow = ''
    }
  },
  { immediate: true },
)

onUnmounted(() => {
  window.removeEventListener('keydown', onKeydown)
  document.body.style.overflow = ''
})
</script>

<template>
  <Teleport to="body">
    <Transition name="td-modal">
      <div
        v-if="open"
        class="modal-backdrop"
        role="dialog"
        aria-modal="true"
        @click.self="emit('close')"
      >
        <section class="panel modal-card" :style="{ width: `min(${maxWidth}, 100%)` }">
          <header class="modal-head">
            <div class="modal-title-wrap">
              <div class="title-row">
                <h2>{{ title }}</h2>
                <slot name="title-extra" />
              </div>
              <p v-if="subtitle" class="modal-subtitle mono">{{ subtitle }}</p>
            </div>

            <div class="modal-actions">
              <slot name="actions" />
              <button type="button" class="btn btn-sm" @click="emit('close')">
                {{ closeLabel }}
              </button>
            </div>
          </header>

          <div class="modal-body">
            <slot />
          </div>
        </section>
      </div>
    </Transition>
  </Teleport>
</template>

<style scoped>
.modal-backdrop {
  position: fixed;
  inset: 0;
  z-index: 1000;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 24px 16px;
  background: rgba(15, 23, 42, 0.48);
  backdrop-filter: blur(2px);
}

.modal-card {
  max-height: calc(100vh - 48px);
  display: flex;
  flex-direction: column;
  overflow: hidden;
  box-shadow: 0 20px 50px rgba(15, 23, 42, 0.22);
}

.modal-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  padding: 18px 20px 14px;
  border-bottom: 1px solid var(--line-subtle);
  flex-shrink: 0;
  flex-wrap: wrap;
}

.modal-title-wrap {
  min-width: 0;
  flex: 1;
}

.title-row {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.title-row h2 {
  margin: 0;
  font-size: 16px;
}

.modal-subtitle {
  margin: 4px 0 0;
  font-size: 12.5px;
  color: var(--ink-secondary);
  word-break: break-all;
}

.modal-actions {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
  flex-shrink: 0;
}

.modal-actions :deep(.btn),
.modal-actions .btn {
  white-space: nowrap;
}

.modal-body {
  padding: 16px 20px 20px;
  overflow-y: auto;
  flex: 1;
  min-height: 0;
}

.td-modal-enter-active,
.td-modal-leave-active {
  transition: opacity 0.16s ease;
}

.td-modal-enter-active .modal-card,
.td-modal-leave-active .modal-card {
  transition: transform 0.16s ease, opacity 0.16s ease;
}

.td-modal-enter-from,
.td-modal-leave-to {
  opacity: 0;
}

.td-modal-enter-from .modal-card,
.td-modal-leave-to .modal-card {
  transform: translateY(8px) scale(0.985);
  opacity: 0;
}
</style>
