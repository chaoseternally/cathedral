<script setup lang="ts">
import { nextTick, useTemplateRef } from 'vue';
import CatIcon, { type CatIconName } from './CatIcon.vue';

export interface CatTabItem {
  id: string;
  label: string;
  icon?: CatIconName;
  badge?: string | number;
  disabled?: boolean;
}

const props = withDefaults(
  defineProps<{
    items: CatTabItem[];
    variant?: 'underline' | 'segmented' | 'pane';
  }>(),
  {
    variant: 'underline',
  },
);

const model = defineModel<string>({ required: true });
const tabList = useTemplateRef<HTMLDivElement>('tabList');

function focusTab(id: string) {
  nextTick(() => {
    const tab = [...(tabList.value?.querySelectorAll<HTMLButtonElement>('[role="tab"]') ?? [])].find(
      (element) => element.dataset.tabId === id,
    );
    tab?.focus();
  });
}

function onKeydown(event: KeyboardEvent, index: number) {
  const enabled = props.items.filter((item) => !item.disabled);
  if (!enabled.length) return;
  if (event.key === 'Home' || event.key === 'End') {
    event.preventDefault();
    const item = event.key === 'Home' ? enabled[0] : enabled[enabled.length - 1];
    model.value = item.id;
    focusTab(item.id);
    return;
  }
  if (event.key !== 'ArrowRight' && event.key !== 'ArrowLeft') return;
  event.preventDefault();
  const delta = event.key === 'ArrowRight' ? 1 : -1;
  let next = index;
  do {
    next = (next + delta + props.items.length) % props.items.length;
  } while (props.items[next]?.disabled);
  const item = props.items[next];
  if (!item) return;
  model.value = item.id;
  focusTab(item.id);
}
</script>

<template>
  <div ref="tabList" class="cat-tabs" :class="`cat-tabs--${variant}`" role="tablist" aria-orientation="horizontal">
    <button
      v-for="(item, idx) in items"
      :key="item.id"
      type="button"
      role="tab"
      class="cat-tab"
      :class="{ 'is-active': item.id === model }"
      :data-tab-id="item.id"
      :tabindex="item.id === model ? 0 : -1"
      :aria-selected="item.id === model"
      :disabled="item.disabled"
      @click="model = item.id"
      @keydown="onKeydown($event, idx)"
    >
      <CatIcon v-if="item.icon" :name="item.icon" :size="13" />
      <span>{{ item.label }}</span>
      <span v-if="item.badge !== undefined && item.badge !== ''" class="cat-tab__badge ds-mono">
        {{ item.badge }}
      </span>
    </button>
  </div>
</template>

<style scoped>
.cat-tabs {
  display: inline-flex;
  align-items: center;
  max-width: 100%;
}

.cat-tab {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-family: var(--ds-font-sans);
  font-size: var(--ds-text-sm);
  font-weight: 500;
  color: var(--ds-text-muted);
  background: transparent;
  border: 1px solid transparent;
  white-space: nowrap;
  cursor: pointer;
  transition: color var(--ds-dur-fast) var(--ds-ease), background-color var(--ds-dur-fast) var(--ds-ease), border-color var(--ds-dur-fast) var(--ds-ease);
}

.cat-tab:hover:not(:disabled) {
  color: var(--ds-text);
}

.cat-tab:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}

.cat-tab__badge {
  font-size: 10.5px;
  padding: 1px 5px;
  border-radius: var(--ds-radius-pill);
  background: var(--ds-bg-hover);
  color: var(--ds-text-muted);
  line-height: 1.3;
}

/* Underline */
.cat-tabs--underline {
  gap: 4px;
  border-bottom: 1px solid var(--ds-border);
  width: 100%;
}

.cat-tabs--underline .cat-tab {
  position: relative;
  height: 32px;
  padding: 0 10px;
  border-radius: var(--ds-radius-sm) var(--ds-radius-sm) 0 0;
}

.cat-tabs--underline .cat-tab.is-active {
  color: var(--ds-text);
}

.cat-tabs--underline .cat-tab.is-active::after {
  content: '';
  position: absolute;
  left: 6px;
  right: 6px;
  bottom: -1px;
  height: 2px;
  background: var(--ds-accent);
  border-radius: 2px 2px 0 0;
}

/* Segmented */
.cat-tabs--segmented {
  gap: 2px;
  padding: 3px;
  border-radius: var(--ds-radius-md);
  border: 1px solid var(--ds-border);
  background: var(--ds-bg-panel);
}

.cat-tabs--segmented .cat-tab {
  height: 24px;
  padding: 0 10px;
  border-radius: var(--ds-radius-sm);
}

.cat-tabs--segmented .cat-tab.is-active {
  background: var(--ds-bg-elev);
  border-color: var(--ds-border);
  color: var(--ds-text);
}

/* Pane (ADE tab strip) */
.cat-tabs--pane {
  gap: 2px;
  width: 100%;
  height: 36px;
  padding: 0 6px;
  background: var(--ds-bg-panel);
  border: 1px solid var(--ds-border);
  border-radius: var(--ds-radius-md);
}

.cat-tabs--pane .cat-tab {
  height: 26px;
  padding: 0 10px;
  border-radius: var(--ds-radius-sm);
}

.cat-tabs--pane .cat-tab:hover:not(:disabled) {
  background: var(--ds-bg-hover);
}

.cat-tabs--pane .cat-tab.is-active {
  background: var(--ds-bg);
  border-color: var(--ds-border);
  color: var(--ds-text);
}

.cat-tabs--pane .cat-tab.is-active .cat-tab__badge {
  background: var(--ds-accent-soft);
  color: var(--ds-accent);
}
</style>
