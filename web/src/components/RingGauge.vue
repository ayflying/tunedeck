<script setup lang="ts">
import { computed } from 'vue'

const props = withDefaults(
  defineProps<{
    percent: number
    size?: number
    strokeWidth?: number
    color?: string
    valueText?: string
    subLabel?: string
  }>(),
  {
    size: 84,
    strokeWidth: 7,
    color: '#2563eb',
    valueText: '',
    subLabel: '',
  },
)

const clamped = computed(() => Math.max(0, Math.min(100, Number.isFinite(props.percent) ? props.percent : 0)))
const radius = computed(() => (props.size - props.strokeWidth) / 2)
const circumference = computed(() => 2 * Math.PI * radius.value)
const dashOffset = computed(() => circumference.value * (1 - clamped.value / 100))
const displayValue = computed(() => props.valueText || `${Math.round(clamped.value)}%`)
</script>

<template>
  <div class="ring-wrap" :style="{ width: `${size}px`, height: `${size}px` }">
    <svg :width="size" :height="size" :viewBox="`0 0 ${size} ${size}`" class="ring-svg">
      <circle
        class="ring-track"
        :cx="size / 2"
        :cy="size / 2"
        :r="radius"
        :stroke-width="strokeWidth"
      />
      <circle
        class="ring-value"
        :cx="size / 2"
        :cy="size / 2"
        :r="radius"
        :stroke="color"
        :stroke-width="strokeWidth"
        :stroke-dasharray="circumference"
        :stroke-dashoffset="dashOffset"
      />
    </svg>
    <div class="ring-center">
      <span class="ring-num mono">{{ displayValue }}</span>
      <span v-if="subLabel" class="ring-sub">{{ subLabel }}</span>
    </div>
  </div>
</template>

<style scoped>
.ring-wrap {
  position: relative;
  display: inline-grid;
  place-items: center;
  flex-shrink: 0;
}

.ring-svg {
  transform: rotate(-90deg);
}

.ring-track {
  fill: none;
  stroke: var(--bg-recessed);
}

.ring-value {
  fill: none;
  stroke-linecap: round;
  transition: stroke-dashoffset 0.35s ease, stroke 0.25s ease;
}

.ring-center {
  position: absolute;
  inset: 0;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  text-align: center;
}

.ring-num {
  font-size: 15px;
  font-weight: 700;
  color: var(--ink-primary);
  line-height: 1.15;
}

.ring-sub {
  font-size: 10.5px;
  color: var(--ink-muted);
  margin-top: 2px;
}
</style>
