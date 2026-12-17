<script setup lang="ts">
import type { TrainerHealth } from '@/types/api'

defineProps<{
  health: TrainerHealth | null
  loading: boolean
}>()

defineEmits<{
  refresh: []
}>()

function memPercent(used: number, total: number): number {
  if (!total || total <= 0) return 0
  return Math.min(100, Math.round((used / total) * 100))
}
</script>

<template>
  <header class="status-bar">
    <div class="status-left">
      <span class="dot" :class="health?.online ? 'online' : 'offline'" />
      <span class="status-text">
        训练引擎：<strong>{{ health?.online ? '在线' : '离线' }}</strong>
      </span>

      <template v-if="health?.online && health.gpus.length > 0">
        <span class="sep">|</span>
        <div v-for="(gpu, idx) in health.gpus" :key="idx" class="gpu-chip">
          <span class="gpu-name">{{ gpu.name }}</span>
          <div class="vram-track" :title="`显存 ${gpu.memoryUsedMb} / ${gpu.memoryTotalMb} MiB`">
            <div
              class="vram-fill"
              :style="{ width: `${memPercent(gpu.memoryUsedMb, gpu.memoryTotalMb)}%` }"
            />
          </div>
          <span class="mono gpu-metric">
            {{ (gpu.memoryUsedMb / 1024).toFixed(1) }} / {{ (gpu.memoryTotalMb / 1024).toFixed(0) }} GB
            ({{ gpu.utilization }}%)
          </span>
        </div>
      </template>

      <span v-else-if="health?.online" class="muted">未检测到 NVIDIA GPU</span>
      <span v-else-if="health?.error" class="err-hint">{{ health.error }}</span>
    </div>

    <div class="status-right">
      <span v-if="health?.online && !health.llamaFactoryReady" class="badge badge-failed">
        未检测到 llamafactory-cli
      </span>
      <span v-if="health?.activeJobId" class="badge badge-running mono">
        训练中 {{ health.activeJobId.slice(0, 8) }}
      </span>
      <button
        type="button"
        class="btn btn-sm"
        :class="{ 'is-loading': loading }"
        :disabled="loading"
        @click="$emit('refresh')"
      >
        <span v-if="loading" class="btn-spinner" aria-hidden="true" />
        {{ loading ? '刷新中…' : '刷新状态' }}
      </button>
    </div>
  </header>
</template>

<style scoped>
.status-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
  padding: 10px 20px;
  background: var(--bg-surface);
  border-bottom: 1px solid var(--line-subtle);
}

.status-left,
.status-right {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
}

.dot {
  width: 9px;
  height: 9px;
  border-radius: 50%;
  flex-shrink: 0;
}

.dot.online {
  background: var(--signal-ok);
  box-shadow: 0 0 0 3px var(--signal-ok-soft);
}

.dot.offline {
  background: var(--signal-err);
  box-shadow: 0 0 0 3px var(--signal-err-soft);
}

.sep {
  color: var(--line-strong);
}

.gpu-chip {
  display: flex;
  align-items: center;
  gap: 8px;
}

.gpu-name {
  font-weight: 500;
  font-size: 13px;
}

.vram-track {
  width: 96px;
  height: 7px;
  border-radius: 99px;
  background: var(--bg-recessed);
  overflow: hidden;
}

.vram-fill {
  height: 100%;
  background: var(--accent);
  transition: width 0.25s ease;
}

.gpu-metric {
  font-size: 12.5px;
  color: var(--ink-secondary);
}

.muted {
  color: var(--ink-muted);
  font-size: 13px;
}

.err-hint {
  color: var(--signal-err);
  font-size: 12.5px;
}
</style>
