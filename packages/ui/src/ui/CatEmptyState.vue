<script setup lang="ts">
import CatIcon, { type CatIconName } from './CatIcon.vue';

withDefaults(
  defineProps<{
    icon?: CatIconName;
    title: string;
    description?: string;
  }>(),
  {
    icon: 'layers',
    description: '',
  },
);
</script>

<template>
  <div class="cat-empty">
    <div class="cat-empty__icon">
      <CatIcon :name="icon" :size="18" />
    </div>
    <div class="cat-empty__title">{{ title }}</div>
    <p v-if="description" class="cat-empty__desc">{{ description }}</p>
    <div v-if="$slots.actions" class="cat-empty__actions">
      <slot name="actions" />
    </div>
  </div>
</template>

<style scoped>
.cat-empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  text-align: center;
  padding: 24px 20px;
  border-radius: var(--ds-radius-md);
  border: 1px solid var(--ds-border-subtle);
  background: var(--ds-bg-panel);
  gap: 6px;
}

.cat-empty__icon {
  width: 34px;
  height: 34px;
  border-radius: var(--ds-radius-md);
  background: var(--ds-bg-elev);
  color: var(--ds-text-dim);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  margin-bottom: 2px;
}

.cat-empty__title {
  font-size: var(--ds-text-sm);
  font-weight: 600;
  color: var(--ds-text);
}

.cat-empty__desc {
  margin: 0;
  max-width: 44ch;
  font-size: var(--ds-text-xs);
  color: var(--ds-text-dim);
  line-height: var(--ds-leading-normal);
}

.cat-empty__actions {
  margin-top: 6px;
  display: flex;
  align-items: center;
  gap: 8px;
}
</style>
