<script setup lang="ts">
import { computed } from 'vue';
import { CatIcon } from '../../ui';

const props = defineProps<{ text: string; live?: boolean }>();
const meta = computed(() => (props.live ? 'в процессе…' : `${props.text.length} симв.`));
</script>

<template>
  <details class="reasoning-block" :open="live || undefined">
    <summary>
      <span class="reasoning-label">
        <CatIcon name="sparkles" :size="12" />
        Рассуждение
      </span>
      <span class="reasoning-meta mono">{{ meta }}</span>
    </summary>
    <div class="reasoning-body">{{ text }}</div>
  </details>
</template>

<style scoped>
.reasoning-block {
  border: 1px solid var(--border);
  border-radius: var(--radius);
  background: var(--bg-panel);
  overflow: hidden;
  font-size: 12px;
}

.reasoning-block > summary {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 5px 10px;
  color: var(--text-dim);
  cursor: pointer;
  user-select: none;
  list-style: none;
}

.reasoning-block > summary::-webkit-details-marker {
  display: none;
}

.reasoning-block > summary:hover {
  background: var(--bg-hover);
  color: var(--text-muted);
}

.reasoning-label {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  flex: none;
}

.reasoning-meta {
  flex: none;
  color: var(--text-dim);
  font-size: 10.5px;
}

.reasoning-body {
  max-height: 240px;
  overflow: auto;
  padding: 7px 10px 9px;
  border-top: 1px solid var(--border);
  background: var(--bg);
  color: var(--text-muted);
  font-size: 12px;
  line-height: 1.5;
  white-space: pre-wrap;
  overscroll-behavior: contain;
}
</style>
