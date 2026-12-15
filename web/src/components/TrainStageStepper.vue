<script setup lang="ts">
import { computed } from 'vue'
import type { TrainJob, TrainSpeed } from '@/types/api'

const props = defineProps<{
  job: TrainJob
  speed: TrainSpeed
}>()

const STAGES = [
  { key: 'prepare', label: '准备环境' },
  { key: 'loading_model', label: '加载底座' },
  { key: 'lora_setup', label: '挂载 LoRA' },
  { key: 'dataset', label: '预处理数据' },
  { key: 'training', label: '迭代训练' },
  { key: 'saving', label: '保存权重' },
  { key: 'done', label: '训练完成' },
]

const activeIdx = computed(() => {
  const phase = props.speed.phase || 'prepare'
  if (phase === 'done') return STAGES.length - 1
  if (phase === 'failed' || phase === 'cancelled') {
    return props.job.currentStep > 0 ? 4 : 1
  }
  const idx = STAGES.findIndex((s) => s.key === phase)
  return idx >= 0 ? idx : 0
})

const isErrored = computed(() => props.job.status === 'failed' || props.job.status === 'cancelled')

function formatTokens(n: number): string {
  if (!n || n <= 0) return '0'
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(2)}M`
  if (n >= 1_000) return `${(n / 1_000).toFixed(1)}K`
  return String(n)
}

function formatDuration(sec: number): string {
  if (!sec || sec <= 0) return '—'
  const h = Math.floor(sec / 3600)
  const m = Math.floor((sec % 3600) / 60)
  const s = sec % 60
  if (h > 0) return `${h}h ${m}m ${s}s`
  if (m > 0) return `${m}m ${s}s`
  return `${s}s`
}
</script>

<template>
  <section class="panel stepper-card">
    <div class="stepper-top">
      <div class="job-meta">
        <strong>{{ job.name }}</strong>
        <span class="mono meta-pill">{{ job.modelName }}</span>
        <span class="meta-pill">{{ job.datasetName }}</span>
        <span class="mono meta-pill">
          Rank {{ job.hyperparams.loraRank }} · {{ job.hyperparams.quantizationBit || 16 }}-bit ·
          Batch {{ job.hyperparams.perDeviceBatchSize }}×{{ job.hyperparams.gradientAccumulation }}
        </span>
      </div>
      <div class="time-meta mono">
        <span>
          已处理词元：
          <strong>{{ formatTokens(speed.processedTokens) }}</strong>
          <template v-if="speed.totalTokensEst > 0"> / {{ formatTokens(speed.totalTokensEst) }}</template>
        </span>
        <span>已耗时：<strong>{{ formatDuration(speed.elapsedSeconds) }}</strong></span>
        <span>预计剩余：<strong>{{ formatDuration(speed.etaSeconds) }}</strong></span>
      </div>
    </div>

    <div class="steps-track">
      <div
        v-for="(st, idx) in STAGES"
        :key="st.key"
        class="step-node"
        :class="{
          done: idx < activeIdx || (job.status === 'succeeded' && idx === STAGES.length - 1),
          active: idx === activeIdx && job.status !== 'succeeded',
          error: isErrored && idx === activeIdx,
        }"
      >
        <span class="step-dot mono">{{ idx < activeIdx ? '✓' : idx + 1 }}</span>
        <span class="step-lbl">{{ st.label }}</span>
        <span v-if="idx < STAGES.length - 1" class="step-line" />
      </div>
    </div>
  </section>
</template>

<style scoped>
.stepper-card {
  padding: 14px 20px;
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.stepper-top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}

.job-meta,
.time-meta {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
  font-size: 12.5px;
}

.meta-pill {
  padding: 2px 8px;
  border-radius: 99px;
  background: var(--bg-recessed);
  color: var(--ink-secondary);
  font-size: 12px;
}

.time-meta {
  color: var(--ink-secondary);
}

.steps-track {
  display: grid;
  grid-template-columns: repeat(7, minmax(0, 1fr));
  gap: 6px;
  align-items: center;
}

.step-node {
  position: relative;
  display: flex;
  align-items: center;
  gap: 7px;
  font-size: 12.5px;
  color: var(--ink-muted);
}

.step-dot {
  width: 22px;
  height: 22px;
  border-radius: 50%;
  background: var(--bg-recessed);
  color: var(--ink-muted);
  display: grid;
  place-items: center;
  font-size: 11px;
  font-weight: 700;
  flex-shrink: 0;
}

.step-lbl {
  white-space: nowrap;
}

.step-line {
  flex: 1;
  height: 2px;
  background: var(--line-subtle);
  margin-right: 4px;
}

.step-node.done {
  color: var(--ink-primary);
}

.step-node.done .step-dot {
  background: var(--signal-ok-soft);
  color: var(--signal-ok);
}

.step-node.done .step-line {
  background: #86efac;
}

.step-node.active {
  color: var(--accent);
  font-weight: 600;
}

.step-node.active .step-dot {
  background: var(--accent);
  color: #ffffff;
  box-shadow: 0 0 0 3px var(--accent-soft);
}

.step-node.error {
  color: var(--signal-err);
}

.step-node.error .step-dot {
  background: var(--signal-err);
  color: #ffffff;
}

@media (max-width: 960px) {
  .steps-track {
    grid-template-columns: repeat(4, minmax(0, 1fr));
    row-gap: 8px;
  }

  .step-line {
    display: none;
  }
}
</style>
