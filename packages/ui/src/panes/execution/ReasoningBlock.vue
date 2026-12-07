<script setup lang="ts">
import { computed } from 'vue';
import { CatIcon } from '../../ui';

const props = defineProps<{ text: string; live?: boolean }>();

const preview = computed(() => {
  const flat = props.text.replace(/\s+/g, ' ').trim();
  if (flat.length <= 110) return flat;
  return flat.slice(0, 110) + '…';
});
</script>

<template>
  <details class="reasoning-inline" :open="live || undefined">
    <summary class="reasoning-summary">
      <CatIcon name="sparkles" :size="11" class="reasoning-icon" />
      <span class="reasoning-title">{{ live ? 'Думает…' : 'Мысли' }}</span>
      <span v-if="!live && preview" class="reasoning-preview">{{ preview }}</span>
    </summary>
    <div class="reasoning-body">{{ text }}</div>
  </details>
</template>

<style scoped>
.reasoning-inline {
  margin: 2px 0;
  padding-left: 10px;
  border-left: 2px solid var(--border);
  color: var(--text-dim);
  font-size: 12px;
}

.reasoning-summary {
  display: flex;
  align-items: baseline;
  gap: 6px;
  padding: 2px 0;
  cursor: pointer;
  user-select: none;
  list-style: none;
  color: var(--text-dim);
  min-width: 0;
}

.reasoning-summary::-webkit-details-marker {
  display: none;
}

.reasoning-summary:hover {
  color: var(--text-muted);
}

.reasoning-icon {
  flex: none;
  opacity: 0.7;
  transform: translateY(1px);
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
  max-height: 220px;
  overflow: auto;
  padding: 3px 0 4px;
  color: var(--text-muted);
  opacity: 0.85;
  font-size: 12px;
  line-height: 1.5;
  white-space: pre-wrap;
  overscroll-behavior: contain;
}
</style>
