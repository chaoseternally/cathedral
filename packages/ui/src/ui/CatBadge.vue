<script setup lang="ts">
export type CatBadgeTone = 'neutral' | 'accent' | 'ok' | 'warn' | 'err' | 'info' | 'branch';

withDefaults(
  defineProps<{
    tone?: CatBadgeTone;
    size?: 'sm' | 'md';
    dot?: boolean;
    mono?: boolean;
  }>(),
  {
    tone: 'neutral',
    size: 'sm',
    dot: false,
    mono: false,
  },
);
</script>

<template>
  <span class="cat-badge" :class="[`cat-badge--${tone}`, `cat-badge--${size}`, { 'ds-mono': mono }]">
    <span v-if="dot" class="cat-badge__dot" aria-hidden="true" />
    <slot />
  </span>
</template>

<style scoped>
.cat-badge {
  display: inline-flex;
  align-items: center;
  flex: none;
  gap: 5px;
  border-radius: var(--ds-radius-pill);
  border: 1px solid transparent;
  background: var(--ds-bg-panel);
  color: var(--ds-text-muted);
  font-weight: 500;
  line-height: 1;
  white-space: nowrap;
}

.cat-badge--sm {
  height: 18px;
  padding: 0 6px;
  font-size: var(--ds-text-xs);
}

.cat-badge--md {
  height: 22px;
  padding: 0 8px;
  font-size: var(--ds-text-sm);
}

.cat-badge__dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: currentColor;
  flex: none;
}

.cat-badge--accent {
  background: var(--ds-accent-soft);
  color: var(--ds-accent);
}

.cat-badge--ok {
  background: var(--ds-ok-soft);
  color: var(--ds-ok);
}

.cat-badge--warn {
  background: var(--ds-warn-soft);
  color: var(--ds-warn);
}

.cat-badge--err {
  background: var(--ds-err-soft);
  color: var(--ds-err);
}

.cat-badge--info {
  background: var(--ds-info-soft);
  color: var(--ds-info);
}

.cat-badge--branch {
  background: var(--ds-branch-soft);
  color: var(--ds-branch);
}
</style>
