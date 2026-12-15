<script setup lang="ts">
import { computed, ref } from 'vue'
import type { LossPoint, TrainJob } from '@/types/api'

const props = defineProps<{
  points: LossPoint[]
  jobs: TrainJob[]
  selectedJobId: string
  featuredJob: TrainJob | null
}>()

defineEmits<{
  selectJob: [jobId: string]
  goWorkbench: []
}>()

const hoverIdx = ref<number | null>(null)

const W = 640
const H = 230
const PAD = { top: 18, right: 18, bottom: 30, left: 48 }
const innerW = W - PAD.left - PAD.right
const innerH = H - PAD.top - PAD.bottom

const stats = computed(() => {
  if (props.points.length === 0) return null
  const losses = props.points.map((p) => p.loss)
  const minVal = Math.min(...losses)
  const maxVal = Math.max(...losses)
  const first = losses[0]
  const last = losses[losses.length - 1]
  const dropPct = first > 0 ? ((first - last) / first) * 100 : 0
  return { minVal, maxVal, first, last, dropPct }
})

const yRange = computed(() => {
  if (!stats.value) return { min: 0, max: 1 }
  const span = Math.max(0.1, stats.value.maxVal - stats.value.minVal)
  const min = Math.max(0, stats.value.minVal - span * 0.12)
  const max = stats.value.maxVal + span * 0.12
  return { min, max }
})

const plotted = computed(() => {
  const list = props.points
  if (list.length === 0) return []
  const { min, max } = yRange.value
  const span = Math.max(0.0001, max - min)
  return list.map((p, idx) => {
    const x =
      list.length === 1
        ? PAD.left + innerW / 2
        : PAD.left + (idx / (list.length - 1)) * innerW
    const y = PAD.top + innerH - ((p.loss - min) / span) * innerH
    return { ...p, x, y }
  })
})

const linePath = computed(() => {
  if (plotted.value.length === 0) return ''
  return plotted.value
    .map((p, i) => `${i === 0 ? 'M' : 'L'} ${p.x.toFixed(1)} ${p.y.toFixed(1)}`)
    .join(' ')
})

// 指数移动平均（EMA）平滑趋势线，便于在高波动单步 Loss 中看清收敛方向
const emaPath = computed(() => {
  if (plotted.value.length < 3) return ''
  const { min, max } = yRange.value
  const span = Math.max(0.0001, max - min)
  let ema = plotted.value[0].loss
  const alpha = 0.28
  return plotted.value
    .map((p, i) => {
      ema = i === 0 ? p.loss : alpha * p.loss + (1 - alpha) * ema
      const y = PAD.top + innerH - ((ema - min) / span) * innerH
      return `${i === 0 ? 'M' : 'L'} ${p.x.toFixed(1)} ${y.toFixed(1)}`
    })
    .join(' ')
})

const areaPath = computed(() => {
  if (plotted.value.length < 2) return ''
  const first = plotted.value[0]
  const last = plotted.value[plotted.value.length - 1]
  const baseY = PAD.top + innerH
  return `${linePath.value} L ${last.x.toFixed(1)} ${baseY} L ${first.x.toFixed(1)} ${baseY} Z`
})

const yTicks = computed(() => {
  const { min, max } = yRange.value
  return [0, 0.25, 0.5, 0.75, 1].map((t) => {
    const val = max - t * (max - min)
    const y = PAD.top + t * innerH
    return { val: val.toFixed(2), y }
  })
})

const hoveredPoint = computed(() => {
  if (hoverIdx.value === null) return null
  return plotted.value[hoverIdx.value] || null
})
</script>

<template>
  <section class="panel chart-card">
    <div class="card-head">
      <div>
        <h3>训练 Loss 收敛曲线</h3>
        <p v-if="featuredJob" class="sub mono">
          {{ featuredJob.name }} · {{ featuredJob.modelName }}
          <template v-if="stats">
            · 起始 {{ stats.first.toFixed(3) }} → 当前 {{ stats.last.toFixed(3) }}
            <span v-if="stats.dropPct > 0" class="drop-pill">下降 {{ stats.dropPct.toFixed(1) }}%</span>
          </template>
        </p>
        <p v-else class="sub">展示每一步的真实训练损失变化</p>
      </div>

      <select
        v-if="jobs.length > 0"
        class="select job-picker"
        :value="selectedJobId || featuredJob?.id || ''"
        @change="$emit('selectJob', ($event.target as HTMLSelectElement).value)"
      >
        <option v-for="j in jobs" :key="j.id" :value="j.id">{{ j.name }}</option>
      </select>
    </div>

    <div v-if="points.length === 0" class="empty-chart">
      <p>当前任务暂无 Loss 曲线记录</p>
      <button type="button" class="btn btn-primary btn-sm" @click="$emit('goWorkbench')">
        前往训练工作台
      </button>
    </div>

    <div v-else class="svg-box" @mouseleave="hoverIdx = null">
      <svg :viewBox="`0 0 ${W} ${H}`" class="chart-svg" preserveAspectRatio="none">
        <defs>
          <linearGradient id="tdLossFill" x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stop-color="#2563eb" stop-opacity="0.22" />
            <stop offset="100%" stop-color="#2563eb" stop-opacity="0.01" />
          </linearGradient>
        </defs>

        <g v-for="(tick, idx) in yTicks" :key="idx">
          <line
            :x1="PAD.left"
            :x2="W - PAD.right"
            :y1="tick.y"
            :y2="tick.y"
            class="grid-line"
          />
          <text :x="PAD.left - 8" :y="tick.y + 4" text-anchor="end" class="axis-text mono">
            {{ tick.val }}
          </text>
        </g>

        <path v-if="areaPath" :d="areaPath" fill="url(#tdLossFill)" />
        <path :d="linePath" fill="none" stroke="#93c5fd" stroke-width="1.6" stroke-linejoin="round" />
        <path v-if="emaPath" :d="emaPath" fill="none" stroke="#2563eb" stroke-width="2.5" stroke-linejoin="round" />
        <path v-else :d="linePath" fill="none" stroke="#2563eb" stroke-width="2.4" stroke-linejoin="round" />

        <g v-for="(pt, idx) in plotted" :key="pt.step + '-' + idx">
          <circle
            :cx="pt.x"
            :cy="pt.y"
            :r="hoverIdx === idx ? 5 : plotted.length <= 35 ? 3 : 0"
            fill="#2563eb"
            stroke="#ffffff"
            stroke-width="1.5"
          />
          <rect
            :x="pt.x - innerW / Math.max(10, plotted.length * 2)"
            :y="PAD.top"
            :width="innerW / Math.max(5, plotted.length)"
            :height="innerH"
            fill="transparent"
            @mouseenter="hoverIdx = idx"
          />
        </g>

        <text :x="PAD.left" :y="H - 8" class="axis-text mono">Step {{ plotted[0].step }}</text>
        <text :x="W - PAD.right" :y="H - 8" text-anchor="end" class="axis-text mono">
          Step {{ plotted[plotted.length - 1].step }}
        </text>
      </svg>

      <div v-if="hoveredPoint" class="tooltip mono">
        Step <strong>{{ hoveredPoint.step }}</strong> · Loss
        <strong>{{ hoveredPoint.loss.toFixed(4) }}</strong>
        <template v-if="hoveredPoint.epoch"> · Epoch {{ hoveredPoint.epoch.toFixed(2) }}</template>
        <template v-if="hoveredPoint.gradNorm"> · Grad {{ hoveredPoint.gradNorm.toFixed(2) }}</template>
        <template v-if="hoveredPoint.tokensPerSec">
          · {{ Math.round(hoveredPoint.tokensPerSec) }} tok/s
        </template>
      </div>
    </div>
  </section>
</template>

<style scoped>
.chart-card {
  padding: 18px 20px;
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.card-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
}

.card-head h3 {
  margin: 0;
  font-size: 15px;
  font-weight: 600;
}

.sub {
  margin: 3px 0 0;
  font-size: 12px;
  color: var(--ink-muted);
}

.drop-pill {
  display: inline-block;
  margin-left: 6px;
  padding: 1px 6px;
  border-radius: 99px;
  background: var(--signal-ok-soft);
  color: var(--signal-ok);
  font-weight: 600;
}

.job-picker {
  height: 30px;
  width: auto;
  max-width: 220px;
  font-size: 12.5px;
}

.empty-chart {
  height: 220px;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 10px;
  border: 1px dashed var(--line-strong);
  border-radius: var(--radius-sm);
  color: var(--ink-muted);
}

.empty-chart p {
  margin: 0;
  font-size: 13px;
}

.svg-box {
  position: relative;
}

.chart-svg {
  width: 100%;
  height: 230px;
  display: block;
}

.grid-line {
  stroke: var(--line-subtle);
  stroke-dasharray: 3 3;
}

.axis-text {
  font-size: 11px;
  fill: var(--ink-muted);
}

.tooltip {
  position: absolute;
  top: 6px;
  right: 12px;
  padding: 5px 10px;
  border-radius: var(--radius-sm);
  background: var(--bg-console);
  color: var(--ink-console);
  font-size: 12px;
  pointer-events: none;
}
</style>
