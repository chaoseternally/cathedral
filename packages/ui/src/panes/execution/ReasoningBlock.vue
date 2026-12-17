<script setup lang="ts">
import { t } from '../../i18n/index.ts';
import { computed } from 'vue';
import { CatIcon } from '../../ui';

const props = defineProps<{ text: string; live?: boolean }>();

const preview = computed(() => {
  const flat = props.text.replace(/\s+/g, ' ').trim();
  if (!flat) return '';
  if (props.live && flat.length > 96) {
    return '…' + flat.slice(-96);
  }
  return flat.length <= 110 ? flat : flat.slice(0, 110) + '…';
});
</script>

<template>
  <details class="reasoning-inline">
    <summary class="reasoning-summary">
      <span v-if="live" class="reasoning-live-dot" aria-hidden="true" />
      <CatIcon v-else name="sparkles" :size="11" class="reasoning-icon" />
      <span class="reasoning-title">{{ live ? t('thinkingStatus') : t('thoughts') }}</span>
      <span v-if="preview" class="reasoning-preview">{{ preview }}</span>
      <CatIcon name="chevron-down" :size="12" class="reasoning-chevron" aria-hidden="true" />
    </summary>
    <div class="reasoning-body">{{ text }}</div>
  </details>
</template>

<style scoped>
.reasoning-inline {
  margin: 2px 0;
  padding-left: 10px;
  border-left: 1.5px solid var(--ds-border);
  color: var(--ds-text-dim);
  font-size: 12px;
}

.reasoning-summary {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 2px 0;
  cursor: pointer;
  user-select: none;
  list-style: none;
  color: var(--ds-text-dim);
  min-width: 0;
}

.reasoning-summary::-webkit-details-marker {
  display: none;
}

.reasoning-summary:hover {
  color: var(--ds-text-muted);
}

.reasoning-chevron {
  flex: none;
  margin-left: auto;
  color: var(--ds-text-dim);
  transition: transform 140ms ease;
}

.reasoning-inline[open] .reasoning-chevron {
  transform: rotate(180deg);
}

.reasoning-icon {
  flex: none;
  opacity: 0.7;
}

.reasoning-live-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--ds-accent);
  flex: none;
  animation: reasoning-pulse 1.4s ease-in-out infinite;
}

@keyframes reasoning-pulse {
  0%, 100% { opacity: 0.35; }
  50% { opacity: 1; }
}

.reasoning-title {
  flex: none;
  font-size: 11.5px;
  font-weight: 500;
}

.reasoning-preview {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  opacity: 0.72;
  font-size: 11.5px;
}

.reasoning-inline[open] .reasoning-preview {
  display: none;
}

.reasoning-body {
  max-height: 200px;
  overflow: auto;
  padding: 3px 0 4px;
  color: var(--ds-text-muted);
  opacity: 0.85;
  font-size: 12px;
  line-height: 1.5;
  white-space: pre-wrap;
  overscroll-behavior: contain;
}

@media (prefers-reduced-motion: reduce) {
  .reasoning-live-dot { animation: none; }
}
</style>
