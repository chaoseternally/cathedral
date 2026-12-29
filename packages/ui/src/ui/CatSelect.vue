<script setup lang="ts">
import { t } from '../i18n/index.ts';
import { computed, nextTick, onBeforeUnmount, ref, useId, useTemplateRef, watch } from 'vue';
import CatIcon from './CatIcon.vue';
import { filterSelectOptions, nextActiveIndex } from '../selectMenu';

export interface CatSelectOption {
  value: string;
  label: string;
  hint?: string;
  group?: string;
}

const props = withDefaults(
  defineProps<{
    options: CatSelectOption[];
    label?: string;
    placeholder?: string;
    hint?: string;
    error?: string;
    title?: string;
    size?: 'sm' | 'md';
    compact?: boolean;
    searchable?: boolean;
    searchPlaceholder?: string;
    disabled?: boolean;
  }>(),
  {
    label: '',
    hint: '',
    error: '',
    title: '',
    size: 'md',
    compact: false,
    searchable: false,
    disabled: false,
  },
);

const model = defineModel<string>({ required: true });
const id = useId();
const listId = `${id}-list`;
const errorId = `${id}-error`;
const hintId = `${id}-hint`;
const open = ref(false);
const query = ref('');
const activeIndex = ref(0);
const rootEl = useTemplateRef<HTMLElement>('rootEl');
const panelEl = useTemplateRef<HTMLElement>('panelEl');
const searchEl = useTemplateRef<HTMLInputElement>('searchEl');
const listEl = useTemplateRef<HTMLElement>('listEl');
const teleportTarget = computed(() => rootEl.value?.closest<HTMLDialogElement>('dialog') ?? 'body');
const panelStyle = ref<Record<string, string>>({});
const inheritedTheme = ref<string>('blooming-dark');
let outsideHandler: ((event: PointerEvent) => void) | null = null;

const showSearch = computed(() => props.searchable || props.options.length > 8);
const selected = computed(() => props.options.find((opt) => opt.value === model.value) || null);

const filtered = computed(() => filterSelectOptions(props.options, query.value));

const grouped = computed(() => {
  const groups: { name: string | null; items: { option: CatSelectOption; index: number }[] }[] = [];
  filtered.value.forEach((option, index) => {
    const name = option.group || null;
    const last = groups[groups.length - 1];
    if (!last || last.name !== name) groups.push({ name, items: [] });
    groups[groups.length - 1].items.push({ option, index });
  });
  return groups;
});
const activeOptionId = computed(() =>
  filtered.value[activeIndex.value] ? `${id}-option-${activeIndex.value}` : undefined,
);
const describedBy = computed(() => (props.error ? errorId : props.hint ? hintId : undefined));

function scrollActiveIntoView() {
  const option = listEl.value?.querySelector<HTMLElement>(`[data-option-index="${activeIndex.value}"]`);
  option?.scrollIntoView({ block: 'nearest' });
}

function detectTheme() {
  const host = rootEl.value?.closest<HTMLElement>('[data-ds-theme], [data-theme]');
  inheritedTheme.value = host?.getAttribute('data-ds-theme') || host?.getAttribute('data-theme') || 'blooming-dark';
}

function placePanel() {
  const trigger = rootEl.value?.querySelector<HTMLElement>('.cat-select__trigger');
  if (!trigger) return;
  const rect = trigger.getBoundingClientRect();
  const vw = window.innerWidth;
  const vh = window.innerHeight;
  const width = Math.min(Math.max(rect.width, 240), Math.min(400, vw - 16));
  const left = Math.min(Math.max(8, rect.left), vw - width - 8);
  const below = vh - rect.bottom - 10;
  const above = rect.top - 10;
  const openUp = below < 200 && above > below;
  const maxH = Math.max(140, Math.min(300, openUp ? above : below));
  panelStyle.value = openUp
    ? { left: `${left}px`, width: `${width}px`, bottom: `${vh - rect.top + 4}px`, top: 'auto', maxHeight: `${maxH}px` }
    : { left: `${left}px`, width: `${width}px`, top: `${rect.bottom + 4}px`, bottom: 'auto', maxHeight: `${maxH}px` };
}

function cleanupListeners() {
  if (outsideHandler) {
    document.removeEventListener('pointerdown', outsideHandler, true);
    outsideHandler = null;
  }
  window.removeEventListener('resize', placePanel);
  document.removeEventListener('scroll', placePanel, true);
}

function close(returnFocus = false) {
  open.value = false;
  query.value = '';
  cleanupListeners();
  if (returnFocus) rootEl.value?.querySelector<HTMLButtonElement>('.cat-select__trigger')?.focus();
}

function openPanel() {
  if (props.disabled) return;
  detectTheme();
  open.value = true;
  query.value = '';
  activeIndex.value = Math.max(0, props.options.findIndex((option) => option.value === model.value));
  cleanupListeners();
  outsideHandler = (event: PointerEvent) => {
    const target = event.target as Node;
    if (rootEl.value?.contains(target) || panelEl.value?.contains(target)) return;
    close();
  };
  document.addEventListener('pointerdown', outsideHandler, true);
  window.addEventListener('resize', placePanel);
  document.addEventListener('scroll', placePanel, true);
  nextTick(() => {
    placePanel();
    if (showSearch.value) searchEl.value?.focus();
    scrollActiveIntoView();
  });
}

function toggle() {
  if (open.value) close();
  else openPanel();
}

function choose(option: CatSelectOption) {
  model.value = option.value;
  close(true);
}

function onKey(event: KeyboardEvent) {
  if (props.disabled) return;
  if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
    event.preventDefault();
    if (!open.value) openPanel();
    else if (filtered.value.length) {
      const delta = event.key === 'ArrowDown' ? 1 : -1;
      activeIndex.value = nextActiveIndex(activeIndex.value, filtered.value.length, delta);
      nextTick(scrollActiveIntoView);
    }
  } else if (event.key === 'Enter') {
    event.preventDefault();
    if (!open.value) openPanel();
    else if (filtered.value[activeIndex.value]) choose(filtered.value[activeIndex.value]);
  } else if (event.key === 'Escape') {
    event.preventDefault();
    close(true);
  } else if (event.key === ' ' && !open.value) {
    event.preventDefault();
    openPanel();
  } else if (event.key.length === 1 && showSearch.value && !open.value) {
    event.preventDefault();
    openPanel();
    query.value = event.key;
  }
}

watch(query, () => {
  activeIndex.value = 0;
  nextTick(scrollActiveIntoView);
});

onBeforeUnmount(cleanupListeners);
</script>

<template>
  <div ref="rootEl" class="cat-field" :class="{ 'is-disabled': disabled, 'has-error': !!error }">
    <label v-if="label" :for="id" class="cat-field__label">{{ label }}</label>
    <button
      :id="id"
      type="button"
      class="cat-select__trigger"
      :class="[`cat-select__trigger--${size}`, { 'cat-select__trigger--compact': compact, 'is-open': open }]"
      role="combobox"
      aria-haspopup="listbox"
      :aria-label="label || title || placeholder || t('selectValue')"
      :title="title || selected?.hint || undefined"
      :aria-expanded="open"
      :aria-controls="listId"
      :aria-activedescendant="open ? activeOptionId : undefined"
      :aria-describedby="describedBy"
      :aria-errormessage="error ? errorId : undefined"
      :disabled="disabled"
      @click="toggle"
      @keydown="onKey"
    >
      <span class="cat-select__value" :class="{ 'is-placeholder': !selected }">
        {{ selected ? selected.label : (placeholder ?? t('selectValue')) }}
      </span>
      <span v-if="selected?.hint" class="cat-select__hint ds-mono">{{ selected.hint }}</span>
      <CatIcon name="chevron-down" :size="13" class="cat-select__caret" />
    </button>
    <p v-if="error" :id="errorId" class="cat-field__error">{{ error }}</p>
    <p v-else-if="hint" :id="hintId" class="cat-field__hint">{{ hint }}</p>
    <Teleport :to="teleportTarget">
      <div
        v-if="open"
        ref="panelEl"
        class="cat-select__panel ds-scope"
        :data-ds-theme="inheritedTheme"
        :style="panelStyle"
        @keydown="onKey"
      >
        <div v-if="showSearch" class="cat-select__search-wrap">
          <CatIcon name="search" :size="13" class="cat-select__search-ico" />
          <input
            ref="searchEl"
            v-model="query"
            type="text"
            class="cat-select__search"
            :placeholder="searchPlaceholder ?? t('filter')"
            :aria-label="`${t('searchLabel')}: ${label || title || placeholder || t('selectValue')}`"
            :aria-controls="listId"
            :aria-activedescendant="activeOptionId"
            autocomplete="off"
            spellcheck="false"
          />
        </div>
        <div
          :id="listId"
          ref="listEl"
          class="cat-select__list"
          role="listbox"
          :aria-label="label || title || placeholder || t('selectValue')"
        >
          <template v-for="(group, gIdx) in grouped" :key="group.name ?? gIdx">
            <div v-if="group.name" class="cat-select__group">{{ group.name }}</div>
            <button
              v-for="{ option, index } in group.items"
              :id="`${id}-option-${index}`"
              :key="option.value"
              :data-option-index="index"
              type="button"
              role="option"
              tabindex="-1"
              class="cat-select__opt"
              :class="{ 'is-active': index === activeIndex, 'is-selected': option.value === model }"
              :aria-selected="option.value === model"
              @mouseenter="activeIndex = index"
              @click="choose(option)"
            >
              <span class="cat-select__opt-label">{{ option.label }}</span>
              <span v-if="option.hint" class="cat-select__opt-hint ds-mono">{{ option.hint }}</span>
              <CatIcon v-if="option.value === model" name="check" :size="13" class="cat-select__opt-check" />
            </button>
          </template>
          <div v-if="filtered.length === 0" class="cat-select__empty">{{ t('noResults') }}</div>
        </div>
      </div>
    </Teleport>
  </div>
</template>

<style scoped>
.cat-field {
  display: flex;
  flex-direction: column;
  gap: 5px;
  min-width: 0;
}

.cat-field__label {
  font-size: var(--ds-text-xs);
  font-weight: 500;
  color: var(--ds-text-dim);
}

.cat-select__trigger {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  padding: 0 9px;
  border-radius: var(--ds-radius-md);
  border: 1px solid transparent;
  background: var(--ds-bg-panel);
  color: var(--ds-text);
  text-align: left;
  cursor: pointer;
  transition: border-color var(--ds-dur-fast) var(--ds-ease), background-color var(--ds-dur-fast) var(--ds-ease);
}

.cat-select__trigger--sm {
  height: var(--ds-ctrl-sm);
  font-size: var(--ds-text-sm);
}

.cat-select__trigger--md {
  height: var(--ds-ctrl-md);
  font-size: var(--ds-text-base);
}
.cat-select__trigger--compact {
  height: var(--ds-ctrl-xs);
  padding-inline: 7px;
  font-size: var(--ds-text-sm);
}

.cat-select__trigger:hover:not(:disabled) {
  border-color: var(--ds-border-subtle);
  background: var(--ds-bg-hover);
}

.cat-select__trigger.is-open,
.cat-select__trigger:focus-visible {
  border-color: var(--ds-border-focus);
  background: var(--ds-bg);
}

.has-error .cat-select__trigger {
  border-color: var(--ds-err);
}

.cat-select__trigger:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.cat-select__value {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.cat-select__value.is-placeholder {
  color: var(--ds-text-dim);
}

.cat-select__hint {
  font-size: var(--ds-text-xs);
  color: var(--ds-text-dim);
  flex: none;
}

.cat-select__caret {
  color: var(--ds-text-dim);
  flex: none;
  transition: transform var(--ds-dur-fast) var(--ds-ease);
}

.is-open .cat-select__caret {
  transform: rotate(180deg);
}

.cat-field__hint {
  margin: 0;
  font-size: var(--ds-text-xs);
  color: var(--ds-text-dim);
}

.cat-field__error {
  margin: 0;
  font-size: var(--ds-text-xs);
  color: var(--ds-err);
}
</style>

<style>
.cat-select__panel {
  position: fixed;
  z-index: 2000;
  display: flex;
  flex-direction: column;
  border-radius: var(--ds-radius-lg);
  border: 1px solid var(--ds-border-strong);
  background: var(--ds-bg-elev);
  box-shadow: var(--ds-shadow-popover);
  overflow: hidden;
}

.cat-select__search-wrap {
  display: flex;
  align-items: center;
  gap: 7px;
  padding: 7px 10px;
  border-bottom: 1px solid var(--ds-border);
  background: var(--ds-bg-panel);
}

.cat-select__search-ico {
  color: var(--ds-text-dim);
}

.cat-select__search {
  flex: 1;
  min-width: 0;
  border: 0;
  background: transparent;
  color: var(--ds-text);
  font-size: var(--ds-text-sm);
  outline: none;
}

.cat-select__panel .cat-select__search:focus,
.cat-select__panel .cat-select__search:focus-visible {
  outline: none;
}

.cat-select__search::placeholder {
  color: var(--ds-text-dim);
}

.cat-select__list {
  overflow-y: auto;
  padding: 4px;
  display: flex;
  flex-direction: column;
  gap: 1px;
}

.cat-select__group {
  padding: 6px 8px 3px;
  font-size: var(--ds-text-xs);
  font-weight: 600;
  color: var(--ds-text-dim);
}

.cat-select__opt {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  padding: 6px 8px;
  border: 0;
  border-radius: var(--ds-radius-sm);
  background: transparent;
  color: var(--ds-text-muted);
  font-size: var(--ds-text-sm);
  text-align: left;
  cursor: pointer;
}

.cat-select__opt.is-active {
  background: var(--ds-bg-hover);
  color: var(--ds-text);
}

.cat-select__opt.is-selected {
  color: var(--ds-text);
  font-weight: 500;
}

.cat-select__opt-label {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.cat-select__opt-hint {
  font-size: var(--ds-text-xs);
  color: var(--ds-text-dim);
  flex: none;
}

.cat-select__opt-check {
  color: var(--ds-accent);
  flex: none;
}

.cat-select__empty {
  padding: 12px 8px;
  text-align: center;
  font-size: var(--ds-text-sm);
  color: var(--ds-text-dim);
}
</style>
