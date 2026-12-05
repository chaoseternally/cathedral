<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, useId, watch } from 'vue';
import CatIcon from './CatIcon.vue';

export interface CatSelectOption {
  value: string;
  label: string;
  hint?: string;
  group?: string;
}

const props = withDefaults(
  defineProps<{
    modelValue: string;
    options: CatSelectOption[];
    label?: string;
    placeholder?: string;
    hint?: string;
    error?: string;
    size?: 'sm' | 'md';
    searchable?: boolean;
    searchPlaceholder?: string;
    disabled?: boolean;
  }>(),
  {
    label: '',
    placeholder: 'Выберите значение',
    hint: '',
    error: '',
    size: 'md',
    searchable: false,
    searchPlaceholder: 'Фильтр…',
    disabled: false,
  },
);

const emit = defineEmits<{
  (e: 'update:modelValue', value: string): void;
}>();

const id = useId();
const open = ref(false);
const query = ref('');
const activeIndex = ref(0);
const rootEl = ref<HTMLElement | null>(null);
const panelEl = ref<HTMLElement | null>(null);
const searchEl = ref<HTMLInputElement | null>(null);
const panelStyle = ref<Record<string, string>>({});
const inheritedTheme = ref<string>('blooming-dark');
let outsideHandler: ((event: PointerEvent) => void) | null = null;

const showSearch = computed(() => props.searchable || props.options.length > 7);
const selected = computed(() => props.options.find((opt) => opt.value === props.modelValue) || null);

const filtered = computed(() => {
  const q = query.value.trim().toLowerCase();
  if (!q) return props.options;
  return props.options.filter(
    (opt) =>
      opt.label.toLowerCase().includes(q) ||
      (opt.hint && opt.hint.toLowerCase().includes(q)) ||
      (opt.group && opt.group.toLowerCase().includes(q)),
  );
});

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

function close() {
  open.value = false;
  query.value = '';
  cleanupListeners();
}

function openPanel() {
  if (props.disabled) return;
  detectTheme();
  open.value = true;
  query.value = '';
  activeIndex.value = Math.max(0, props.options.findIndex((o) => o.value === props.modelValue));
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
  });
}

function toggle() {
  if (open.value) close();
  else openPanel();
}

function choose(opt: CatSelectOption) {
  emit('update:modelValue', opt.value);
  close();
}

function onKey(event: KeyboardEvent) {
  if (props.disabled) return;
  if (event.key === 'ArrowDown') {
    event.preventDefault();
    if (!open.value) openPanel();
    else if (filtered.value.length) activeIndex.value = (activeIndex.value + 1) % filtered.value.length;
  } else if (event.key === 'ArrowUp') {
    event.preventDefault();
    if (!open.value) openPanel();
    else if (filtered.value.length) activeIndex.value = (activeIndex.value - 1 + filtered.value.length) % filtered.value.length;
  } else if (event.key === 'Enter') {
    event.preventDefault();
    if (!open.value) openPanel();
    else if (filtered.value[activeIndex.value]) choose(filtered.value[activeIndex.value]);
  } else if (event.key === 'Escape') {
    event.preventDefault();
    close();
  }
}

watch(query, () => {
  activeIndex.value = 0;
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
      :class="[`cat-select__trigger--${size}`, { 'is-open': open }]"
      role="combobox"
      aria-haspopup="listbox"
      :aria-expanded="open"
      :disabled="disabled"
      @click="toggle"
      @keydown="onKey"
    >
      <span class="cat-select__value" :class="{ 'is-placeholder': !selected }">
        {{ selected ? selected.label : placeholder }}
      </span>
      <span v-if="selected?.hint" class="cat-select__hint ds-mono">{{ selected.hint }}</span>
      <CatIcon name="chevron-down" :size="13" class="cat-select__caret" />
    </button>
    <p v-if="error" class="cat-field__error">{{ error }}</p>
    <p v-else-if="hint" class="cat-field__hint">{{ hint }}</p>

    <Teleport to="body">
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
            :placeholder="searchPlaceholder"
            autocomplete="off"
            spellcheck="false"
          />
        </div>
        <div class="cat-select__list" role="listbox">
          <template v-for="(group, gIdx) in grouped" :key="group.name ?? gIdx">
            <div v-if="group.name" class="cat-select__group">{{ group.name }}</div>
            <button
              v-for="{ option, index } in group.items"
              :key="option.value"
              type="button"
              role="option"
              class="cat-select__opt"
              :class="{ 'is-active': index === activeIndex, 'is-selected': option.value === modelValue }"
              :aria-selected="option.value === modelValue"
              @mouseenter="activeIndex = index"
              @click="choose(option)"
            >
              <span class="cat-select__opt-label">{{ option.label }}</span>
              <span v-if="option.hint" class="cat-select__opt-hint ds-mono">{{ option.hint }}</span>
              <CatIcon v-if="option.value === modelValue" name="check" :size="13" class="cat-select__opt-check" />
            </button>
          </template>
          <div v-if="filtered.length === 0" class="cat-select__empty">Ничего не найдено</div>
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
  font-size: var(--ds-text-sm);
  font-weight: 500;
  color: var(--ds-text-muted);
}

.cat-select__trigger {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  padding: 0 9px;
  border-radius: var(--ds-radius-md);
  border: 1px solid var(--ds-border-strong);
  background: var(--ds-bg-elev);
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

.cat-select__trigger:hover:not(:disabled) {
  border-color: var(--ds-text-dim);
  background: var(--ds-bg-hover);
}

.cat-select__trigger.is-open {
  border-color: var(--ds-border-focus);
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
