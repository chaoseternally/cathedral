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
  border: 1px solid var(--ds-border);
  background: var(--ds-bg-panel);
  color: var(--ds-text-muted);
  font-weight: 500;
  line-height: 1;
  white-space: nowrap;
}

.cat-badge--sm {
  height: 20px;
  padding: 0 7px;
  font-size: var(--ds-text-xs);
}

.cat-badge--md {
  height: 24px;
  padding: 0 9px;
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
  border-color: var(--ds-accent-border);
  color: var(--ds-accent);
}

.cat-badge--ok {
  background: var(--ds-ok-soft);
  border-color: var(--ds-ok-border);
  color: var(--ds-ok);
}

.cat-badge--warn {
  background: var(--ds-warn-soft);
  border-color: var(--ds-warn-border);
  color: var(--ds-warn);
}

.cat-badge--err {
  background: var(--ds-err-soft);
  border-color: var(--ds-err-border);
  color: var(--ds-err);
}

.cat-badge--info {
  background: var(--ds-info-soft);
  border-color: var(--ds-info-border);
  color: var(--ds-info);
}

.cat-badge--branch {
  background: var(--ds-branch-soft);
  border-color: var(--ds-branch-border);
  color: var(--ds-branch);
}
</style>
