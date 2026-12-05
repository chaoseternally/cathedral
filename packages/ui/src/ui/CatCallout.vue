<script setup lang="ts">
import CatIcon, { type CatIconName } from './CatIcon.vue';

export type CatCalloutTone = 'info' | 'ok' | 'warn' | 'err' | 'accent';

const props = withDefaults(
  defineProps<{
    tone?: CatCalloutTone;
    title?: string;
    icon?: CatIconName;
  }>(),
  {
    tone: 'info',
    title: '',
    icon: undefined,
  },
);

const defaultIcons: Record<CatCalloutTone, CatIconName> = {
  info: 'info',
  ok: 'check',
  warn: 'warn',
  err: 'error',
  accent: 'sparkles',
};
</script>

<template>
  <div class="cat-callout" :class="`cat-callout--${tone}`" role="status">
    <span class="cat-callout__icon">
      <CatIcon :name="props.icon || defaultIcons[tone]" :size="15" />
    </span>
    <div class="cat-callout__content">
      <div v-if="title" class="cat-callout__title">{{ title }}</div>
      <div class="cat-callout__body">
        <slot />
      </div>
    </div>
    <div v-if="$slots.actions" class="cat-callout__actions">
      <slot name="actions" />
    </div>
  </div>
</template>

<style scoped>
.cat-callout {
  display: flex;
  align-items: flex-start;
  gap: 10px;
  padding: 11px 13px;
  border-radius: var(--ds-radius-lg);
  border: 1px solid var(--ds-border);
  background: var(--ds-bg-panel);
  color: var(--ds-text);
  font-size: var(--ds-text-sm);
  line-height: var(--ds-leading-normal);
}

.cat-callout__icon {
  display: inline-flex;
  align-items: center;
  margin-top: 1px;
  flex: none;
}

.cat-callout__content {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.cat-callout__title {
  font-weight: 600;
  color: var(--ds-text);
}

.cat-callout__body {
  color: var(--ds-text-muted);
}

.cat-callout__actions {
  display: flex;
  align-items: center;
  gap: 6px;
  flex: none;
}

.cat-callout--info {
  background: var(--ds-info-soft);
  border-color: var(--ds-info-border);
}
.cat-callout--info .cat-callout__icon { color: var(--ds-info); }

.cat-callout--ok {
  background: var(--ds-ok-soft);
  border-color: var(--ds-ok-border);
}
.cat-callout--ok .cat-callout__icon { color: var(--ds-ok); }

.cat-callout--warn {
  background: var(--ds-warn-soft);
  border-color: var(--ds-warn-border);
}
.cat-callout--warn .cat-callout__icon { color: var(--ds-warn); }

.cat-callout--err {
  background: var(--ds-err-soft);
  border-color: var(--ds-err-border);
}
.cat-callout--err .cat-callout__icon { color: var(--ds-err); }

.cat-callout--accent {
  background: var(--ds-accent-soft);
  border-color: var(--ds-accent-border);
}
.cat-callout--accent .cat-callout__icon { color: var(--ds-accent); }
</style>
