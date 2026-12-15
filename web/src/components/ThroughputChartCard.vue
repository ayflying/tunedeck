<script setup lang="ts">
import { computed, ref } from 'vue'
import type { LossPoint } from '@/types/api'

type MetricTab = 'tokens' | 'lr' | 'grad'

const props = defineProps<{
  points: LossPoint[]
}>()

const activeTab = ref<MetricTab>('tokens')
const hoverIdx = ref<number | null>(null)

const W = 640
const H = 230
const PAD = { top: 18, right: 18, bottom: 30, left: 56 }
const innerW = W - PAD.left - PAD.right
const innerH = H - PAD.top - PAD.bottom

const tabMeta = computed(() => {
  switch (activeTab.value) {
    case 'tokens':
      return {
        title: '训练吞吐速度（Tokens/s）',
        color: '#0891b2',
        fillId: 'tdTpsFill',
        extract: (p: LossPoint) => p.tokensPerSec,
        fmt: (v: number) => `${Math.round(v)} tok/s`,
        axisFmt: (v: number) => (v >= 1000 ? `${(v / 1000).toFixed(1)}k` : `${Math.round(v)}`),
      }
    case 'lr':
      return {
        title: '学习率调度（Learning Rate）',
        color: '#7c3aed',
        fillId: 'tdLrFill',
        extract: (p: LossPoint) => p.learningRate,
        fmt: (v: number) => v.toExponential(2),
        axisFmt: (v: number) => v.toExponential(1),
      }
    default:
      return {
        title: '梯度范数稳定性（Grad Norm）',
        color: '#d97706',
        fillId: 'tdGradFill',
        extract: (p: LossPoint) => p.gradNorm,
        fmt: (v: number) => v.toFixed(3),
        axisFmt: (v: number) => v.toFixed(1),
      }
  }
})

const validPoints = computed(() =>
  props.points.filter((p) => {
    const v = tabMeta.value.extract(p)
    return Number.isFinite(v) && v > 0
  }),
)

const yRange = computed(() => {
  const vals = validPoints.value.map((p) => tabMeta.value.extract(p))
  if (vals.length === 0) return { min: 0, max: 1 }
  const minVal = Math.min(...vals)
  const maxVal = Math.max(...vals)
  const span = Math.max(maxVal - minVal, maxVal * 0.15, 1e-7)
  return {
    min: Math.max(0, minVal - span * 0.12),
    max: maxVal + span * 0.12,
  }
})

const plotted = computed(() => {
  const list = validPoints.value
  if (list.length === 0) return []
  const { min, max } = yRange.value
  const span = Math.max(1e-9, max - min)
  return list.map((p, idx) => {
    const val = tabMeta.value.extract(p)
    const x =
      list.length === 1
        ? PAD.left + innerW / 2
        : PAD.left + (idx / (list.length - 1)) * innerW
    const y = PAD.top + innerH - ((val - min) / span) * innerH
    return { point: p, val, x, y }
  })
})

const linePath = computed(() =>
  plotted.value
    .map((p, i) => `${i === 0 ? 'M' : 'L'} ${p.x.toFixed(1)} ${p.y.toFixed(1)}`)
    .join(' '),
)

const areaPath = computed(() => {
  if (plotted.value.length < 2) return ''
  const first = plotted.value[0]
  const last = plotted.value[plotted.value.length - 1]
  const baseY = PAD.top + innerH
  return `${linePath.value} L ${last.x.toFixed(1)} ${baseY} L ${first.x.toFixed(1)} ${baseY} Z`
})

const yTicks = computed(() => {
  const { min, max } = yRange.value
  return [0, 0.25, 0.5, 0.75, 1].map((t) => ({
    val: tabMeta.value.axisFmt(max - t * (max - min)),
    y: PAD.top + t * innerH,
  }))
})

const hovered = computed(() => (hoverIdx.value !== null ? plotted.value[hoverIdx.value] || null : null))
</script>

<template>
  <section class="panel chart-card">
    <div class="card-head">
      <div>
        <h3>{{ tabMeta.title }}</h3>
        <p class="sub">
          <template v-if="activeTab === 'tokens'">监控训练吞吐是否稳定，快速发现降频或 IO 瓶颈</template>
          <template v-else-if="activeTab === 'lr'">确认 Warmup 爬坡与 Cosine 学习率衰减正常执行</template>
          <template v-else>监控梯度范数是否平稳，防止学习率过大导致梯度爆炸</template>
        </p>
      </div>

      <div class="tab-pills" role="tablist">
        <button
          type="button"
          class="pill-btn"
          :class="{ active: activeTab === 'tokens' }"
          @click="activeTab = 'tokens'; hoverIdx = null"
        >
          速度 tok/s
        </button>
        <button
          type="button"
          class="pill-btn"
          :class="{ active: activeTab === 'lr' }"
          @click="activeTab = 'lr'; hoverIdx = null"
        >
          学习率 LR
        </button>
        <button
          type="button"
          class="pill-btn"
          :class="{ active: activeTab === 'grad' }"
          @click="activeTab = 'grad'; hoverIdx = null"
        >
          梯度范数
        </button>
      </div>
    </div>

    <div v-if="plotted.length === 0" class="empty-chart">
      启动训练产生步数日志后，这里会实时绘制 {{ tabMeta.title }} 趋势图
    </div>

    <div v-else class="svg-box" @mouseleave="hoverIdx = null">
      <svg :viewBox="`0 0 ${W} ${H}`" class="chart-svg" preserveAspectRatio="none">
        <defs>
          <linearGradient :id="tabMeta.fillId" x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" :stop-color="tabMeta.color" stop-opacity="0.22" />
            <stop offset="100%" :stop-color="tabMeta.color" stop-opacity="0.01" />
          </linearGradient>
        </defs>

        <g v-for="(tick, idx) in yTicks" :key="idx">
          <line :x1="PAD.left" :x2="W - PAD.right" :y1="tick.y" :y2="tick.y" class="grid-line" />
          <text :x="PAD.left - 8" :y="tick.y + 4" text-anchor="end" class="axis-text mono">
            {{ tick.val }}
          </text>
        </g>

        <path v-if="areaPath" :d="areaPath" :fill="`url(#${tabMeta.fillId})`" />
        <path :d="linePath" fill="none" :stroke="tabMeta.color" stroke-width="2.3" stroke-linejoin="round" />

        <g v-for="(pt, idx) in plotted" :key="pt.point.step + '-' + idx">
          <circle
            :cx="pt.x"
            :cy="pt.y"
            :r="hoverIdx === idx ? 5 : plotted.length <= 35 ? 2.8 : 0"
            :fill="tabMeta.color"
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

        <text :x="PAD.left" :y="H - 8" class="axis-text mono">Step {{ plotted[0].point.step }}</text>
        <text :x="W - PAD.right" :y="H - 8" text-anchor="end" class="axis-text mono">
          Step {{ plotted[plotted.length - 1].point.step }}
        </text>
      </svg>

      <div v-if="hovered" class="tooltip mono">
        Step <strong>{{ hovered.point.step }}</strong> ·
        <strong>{{ tabMeta.fmt(hovered.val) }}</strong>
        <template v-if="activeTab === 'tokens' && hovered.point.samplesPerSec">
          · {{ hovered.point.samplesPerSec.toFixed(2) }} samples/s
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
  flex-wrap: wrap;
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

.tab-pills {
  display: inline-flex;
  gap: 4px;
  padding: 3px;
  background: var(--bg-recessed);
  border-radius: var(--radius-sm);
}

.pill-btn {
  border: none;
  background: transparent;
  padding: 4px 10px;
  border-radius: 4px;
  font-size: 12px;
  font-weight: 500;
  color: var(--ink-secondary);
  cursor: pointer;
}

.pill-btn.active {
  background: var(--bg-surface);
  color: var(--accent);
  box-shadow: 0 1px 2px rgba(15, 23, 42, 0.08);
}

.empty-chart {
  height: 230px;
  display: grid;
  place-items: center;
  padding: 16px;
  text-align: center;
  border: 1px dashed var(--line-strong);
  border-radius: var(--radius-sm);
  color: var(--ink-muted);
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
