<script setup lang="ts">
import { computed } from 'vue'
import type { ResourceSnapshot } from '@/types/api'

const props = defineProps<{
  resources: ResourceSnapshot | null
}>()

const W = 640
const H = 190
const PAD = { top: 14, right: 16, bottom: 26, left: 40 }
const innerW = W - PAD.left - PAD.right
const innerH = H - PAD.top - PAD.bottom

const history = computed(() => props.resources?.history || [])

function buildLine(values: number[]): string {
  if (values.length === 0) return ''
  return values
    .map((v, idx) => {
      const x =
        values.length === 1
          ? PAD.left + innerW / 2
          : PAD.left + (idx / (values.length - 1)) * innerW
      const y = PAD.top + innerH - (Math.max(0, Math.min(100, v)) / 100) * innerH
      return `${idx === 0 ? 'M' : 'L'} ${x.toFixed(1)} ${y.toFixed(1)}`
    })
    .join(' ')
}

function buildArea(line: string, count: number): string {
  if (!line || count < 2) return ''
  const baseY = PAD.top + innerH
  return `${line} L ${(PAD.left + innerW).toFixed(1)} ${baseY} L ${PAD.left.toFixed(1)} ${baseY} Z`
}

const gpuLine = computed(() => buildLine(history.value.map((h) => h.gpuUtil)))
const vramLine = computed(() => buildLine(history.value.map((h) => h.vramPercent)))
const gpuArea = computed(() => buildArea(gpuLine.value, history.value.length))
const vramArea = computed(() => buildArea(vramLine.value, history.value.length))

const hostBars = computed(() => {
  const host = props.resources?.host
  if (!host) return []
  const memPct = host.memTotalMb > 0 ? Math.min(100, (host.memUsedMb / host.memTotalMb) * 100) : 0
  const diskPct = host.diskTotalGb > 0 ? Math.min(100, (host.diskUsedGb / host.diskTotalGb) * 100) : 0
  return [
    {
      label: '主机 CPU 占用',
      percent: Math.round(host.cpuPercent),
      detail: `${host.cpuPercent.toFixed(1)}%`,
      color: '#2563eb',
    },
    {
      label: '主机内存占用',
      percent: Math.round(memPct),
      detail:
        host.memTotalMb > 0
          ? `${(host.memUsedMb / 1024).toFixed(1)} / ${(host.memTotalMb / 1024).toFixed(1)} GB`
          : '—',
      color: '#7c3aed',
    },
    {
      label: '产物卷 /output 磁盘',
      percent: Math.round(diskPct),
      detail:
        host.diskTotalGb > 0
          ? `${host.diskUsedGb.toFixed(0)} / ${host.diskTotalGb.toFixed(0)} GB`
          : '—',
      color: '#0891b2',
    },
  ]
})
</script>

<template>
  <section class="panel chart-card">
    <div class="card-head">
      <div>
        <h3>实时 GPU 与主机资源监控</h3>
        <p class="sub">每 3 秒采样，保留最近 3 分钟显存与算力走势</p>
      </div>
      <div class="legend">
        <span class="leg-item"><i class="swatch" style="background: #2563eb" />GPU 算力 %</span>
        <span class="leg-item"><i class="swatch" style="background: #7c3aed" />显存占用 %</span>
      </div>
    </div>

    <div class="svg-box">
      <svg :viewBox="`0 0 ${W} ${H}`" class="chart-svg" preserveAspectRatio="none">
        <defs>
          <linearGradient id="tdGpuFill" x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stop-color="#2563eb" stop-opacity="0.18" />
            <stop offset="100%" stop-color="#2563eb" stop-opacity="0.01" />
          </linearGradient>
          <linearGradient id="tdVramFill" x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stop-color="#7c3aed" stop-opacity="0.18" />
            <stop offset="100%" stop-color="#7c3aed" stop-opacity="0.01" />
          </linearGradient>
        </defs>

        <g v-for="pct in [0, 25, 50, 75, 100]" :key="pct">
          <line
            :x1="PAD.left"
            :x2="W - PAD.right"
            :y1="PAD.top + innerH - (pct / 100) * innerH"
            :y2="PAD.top + innerH - (pct / 100) * innerH"
            class="grid-line"
          />
          <text
            :x="PAD.left - 8"
            :y="PAD.top + innerH - (pct / 100) * innerH + 4"
            text-anchor="end"
            class="axis-text mono"
          >
            {{ pct }}%
          </text>
        </g>

        <path v-if="vramArea" :d="vramArea" fill="url(#tdVramFill)" />
        <path v-if="gpuArea" :d="gpuArea" fill="url(#tdGpuFill)" />
        <path v-if="vramLine" :d="vramLine" fill="none" stroke="#7c3aed" stroke-width="2" />
        <path v-if="gpuLine" :d="gpuLine" fill="none" stroke="#2563eb" stroke-width="2.2" />

        <text v-if="history.length > 0" :x="PAD.left" :y="H - 6" class="axis-text mono">
          {{ history[0].timestamp }}
        </text>
        <text
          v-if="history.length > 1"
          :x="W - PAD.right"
          :y="H - 6"
          text-anchor="end"
          class="axis-text mono"
        >
          {{ history[history.length - 1].timestamp }}
        </text>
      </svg>
    </div>

    <div class="host-bars">
      <div v-for="bar in hostBars" :key="bar.label" class="bar-item">
        <div class="bar-meta">
          <span>{{ bar.label }}</span>
          <span class="mono">{{ bar.detail }}</span>
        </div>
        <div class="bar-track">
          <div
            class="bar-fill"
            :style="{ width: `${Math.min(100, Math.max(0, bar.percent))}%`, background: bar.color }"
          />
        </div>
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

.legend {
  display: flex;
  align-items: center;
  gap: 12px;
  font-size: 12px;
  color: var(--ink-secondary);
}

.leg-item {
  display: inline-flex;
  align-items: center;
  gap: 5px;
}

.swatch {
  width: 9px;
  height: 9px;
  border-radius: 2px;
  display: inline-block;
}

.chart-svg {
  width: 100%;
  height: 190px;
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

.host-bars {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 12px;
  padding-top: 8px;
  border-top: 1px solid var(--line-subtle);
}

.bar-item {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.bar-meta {
  display: flex;
  justify-content: space-between;
  font-size: 12px;
  color: var(--ink-secondary);
}

.bar-track {
  height: 6px;
  border-radius: 99px;
  background: var(--bg-recessed);
  overflow: hidden;
}

.bar-fill {
  height: 100%;
  border-radius: 99px;
  transition: width 0.35s ease;
}

@media (max-width: 720px) {
  .host-bars {
    grid-template-columns: 1fr;
  }
}
</style>
