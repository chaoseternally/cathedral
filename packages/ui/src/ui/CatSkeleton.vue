<script setup lang="ts">
withDefaults(
  defineProps<{
    width?: string;
    height?: string;
    radius?: string;
    lines?: number;
  }>(),
  {
    width: '100%',
    height: '12px',
    radius: 'var(--ds-radius-sm)',
    lines: 1,
  },
);
</script>

<template>
  <div v-if="lines > 1" class="cat-skel-stack" aria-hidden="true">
    <span
      v-for="idx in lines"
      :key="idx"
      class="cat-skel"
      :style="{
        width: idx === lines ? '68%' : width,
        height,
        borderRadius: radius,
      }"
    />
  </div>
  <span
    v-else
    class="cat-skel"
    aria-hidden="true"
    :style="{ width, height, borderRadius: radius }"
  />
</template>

<style scoped>
.cat-skel-stack {
  display: flex;
  flex-direction: column;
  gap: 8px;
  width: 100%;
}

.cat-skel {
  display: block;
  background: var(--ds-bg-hover);
  animation: cat-skel-pulse 1.5s ease-in-out infinite;
}

@keyframes cat-skel-pulse {
  0%, 100% { opacity: 0.55; }
  50% { opacity: 0.95; }
}

@media (prefers-reduced-motion: reduce) {
  .cat-skel {
    animation: none;
    opacity: 0.72;
  }
}
</style>
