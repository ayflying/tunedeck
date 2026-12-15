<script setup lang="ts">
// TuneDeck 品牌 Logo 复用组件：与网站 favicon 共享同一份 /favicon.svg 矢量源，避免多处维护产生漂移
withDefaults(
  defineProps<{
    size?: number
    alt?: string
  }>(),
  {
    size: 36,
    alt: 'TuneDeck Logo',
  },
)
</script>

<template>
  <img
    class="brand-logo"
    src="/favicon.svg"
    :alt="alt"
    :width="size"
    :height="size"
    :style="{ width: `${size}px`, height: `${size}px` }"
    decoding="async"
  />
</template>

<style scoped>
.brand-logo {
  display: block;
  flex-shrink: 0;
  border-radius: 23.4%;
  box-shadow: 0 2px 6px rgba(37, 99, 235, 0.24);
  user-select: none;
}
</style>
