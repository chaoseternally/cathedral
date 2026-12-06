<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, useTemplateRef, watch } from 'vue';
import { filterSelectOptions, nextActiveIndex } from './selectMenu';

export interface SelectOption {
  value: string;
  label: string;
  hint?: string;
  /** Options sharing a group are rendered under one category header. */
  group?: string;
}

const props = withDefaults(
  defineProps<{
    options: SelectOption[];
    placeholder?: string;
    disabled?: boolean;
    title?: string;
  searchPlaceholder?: string;
  searchable?: boolean;
  compact?: boolean;
  /** Overrides the selected option's hint in the closed trigger. */
  triggerHint?: string;
}>(),
{
  placeholder: 'Выберите',
  disabled: false,
  title: '',
  searchPlaceholder: 'Поиск…',
  searchable: false,
  compact: false,
  triggerHint: '',
},
);

const model = defineModel<string>({ required: true });

const open = ref(false);
const query = ref('');
const active = ref(0);
const rootEl = useTemplateRef<HTMLElement>('rootEl');
const panelEl = useTemplateRef<HTMLElement>('panelEl');
const searchEl = useTemplateRef<HTMLInputElement>('searchEl');
const listEl = useTemplateRef<HTMLElement>('listEl');
const panelStyle = ref<Record<string, string>>({});
const listMaxHeight = ref(260);
let outsideHandler: ((event: PointerEvent) => void) | null = null;

const showSearch = computed(() => props.searchable || props.options.length > 8);
const selected = computed(() => props.options.find((option) => option.value === model.value) || null);
const hint = computed(() => props.triggerHint || selected.value?.hint || '');
const filtered = computed(() => filterSelectOptions(props.options, query.value));

interface OptionGroup {
  name: string | null;
  items: { option: SelectOption; index: number }[];
}

/** Options grouped by category, keeping the flat index for keyboard navigation. */
const grouped = computed<OptionGroup[]>(() => {
  const groups: OptionGroup[] = [];
  filtered.value.forEach((option, index) => {
    const name = option.group || null;
    const last = groups[groups.length - 1];
    if (!last || last.name !== name) groups.push({ name, items: [] });
    groups[groups.length - 1].items.push({ option, index });
  });
  return groups;
});

function removeOutside() {
  if (outsideHandler) {
    document.removeEventListener('pointerdown', outsideHandler, true);
    outsideHandler = null;
  }
  window.removeEventListener('resize', placePanel);
  document.removeEventListener('scroll', placePanel, true);
}

function addOutside() {
  removeOutside();
  outsideHandler = (event: PointerEvent) => {
    const target = event.target as Node;
    if (rootEl.value?.contains(target) || panelEl.value?.contains(target)) return;
    close();
  };
  document.addEventListener('pointerdown', outsideHandler, true);
  window.addEventListener('resize', placePanel);
  document.addEventListener('scroll', placePanel, true);
}

// The panel is teleported to <body>, so it floats above the split tree, panes
// and composers instead of being clipped by an overflow-hidden ancestor.
function placePanel() {
  const trigger = rootEl.value?.querySelector<HTMLElement>('.cm-trigger');
  if (!trigger) return;
  const rect = trigger.getBoundingClientRect();
  const viewportW = window.innerWidth;
  const viewportH = window.innerHeight;
  const width = Math.min(Math.max(rect.width, 260), Math.min(420, viewportW - 16));
  const left = Math.min(Math.max(8, rect.left), viewportW - width - 8);
  const spaceBelow = viewportH - rect.bottom - 8;
  const spaceAbove = rect.top - 8;
  const openUp = spaceAbove > spaceBelow || spaceBelow < 180;
  const available = Math.max(140, openUp ? spaceAbove : spaceBelow);
  listMaxHeight.value = Math.min(300, Math.max(96, available - 44));
  panelStyle.value = openUp
    ? { left: left + 'px', width: width + 'px', bottom: viewportH - rect.top + 4 + 'px', top: 'auto', maxHeight: available + 'px' }
    : { left: left + 'px', width: width + 'px', top: rect.bottom + 4 + 'px', bottom: 'auto', maxHeight: available + 'px' };
}

function openPanel() {
  if (props.disabled) return;
  open.value = true;
  query.value = '';
  const index = Math.max(0, filtered.value.findIndex((option) => option.value === model.value));
  active.value = index;
  addOutside();
  nextTick(() => {
    placePanel();
    if (showSearch.value) searchEl.value?.focus();
    scrollActiveIntoView();
  });
}

function close() {
  open.value = false;
  query.value = '';
  removeOutside();
}

function toggle() {
  if (open.value) close();
  else openPanel();
}

function choose(option: SelectOption) {
  model.value = option.value;
  close();
}

function move(delta: number) {
  if (!open.value) {
    openPanel();
    return;
  }
  if (filtered.value.length === 0) return;
  active.value = nextActiveIndex(active.value, filtered.value.length, delta);
  nextTick(scrollActiveIntoView);
}

function scrollActiveIntoView() {
  const host = listEl.value;
  if (!host) return;
  const node = host.querySelector<HTMLElement>(`.cm-option[data-index="${active.value}"]`);
  node?.scrollIntoView({ block: 'nearest' });
}

function onTriggerKey(event: KeyboardEvent) {
  if (props.disabled) return;
  if (event.key === 'ArrowDown') {
    event.preventDefault();
    move(1);
  } else if (event.key === 'ArrowUp') {
    event.preventDefault();
    move(-1);
  } else if (event.key === 'Enter' || event.key === ' ') {
    event.preventDefault();
    if (!open.value) openPanel();
    else if (filtered.value[active.value]) choose(filtered.value[active.value]);
  } else if (event.key === 'Escape') {
    event.preventDefault();
    close();
  } else if (event.key.length === 1 && showSearch.value && !open.value) {
    event.preventDefault();
    openPanel();
    query.value = event.key;
  }
}

function onSearchKey(event: KeyboardEvent) {
  if (event.key === 'ArrowDown') {
    event.preventDefault();
    move(1);
  } else if (event.key === 'ArrowUp') {
    event.preventDefault();
    move(-1);
  } else if (event.key === 'Enter') {
    event.preventDefault();
    if (filtered.value[active.value]) choose(filtered.value[active.value]);
  } else if (event.key === 'Escape') {
    event.preventDefault();
    close();
    rootEl.value?.querySelector<HTMLElement>('.cm-trigger')?.focus();
  }
}

watch(query, () => {
  active.value = 0;
});

watch(
  () => props.disabled,
  (disabled) => {
    if (disabled) close();
  },
);

onBeforeUnmount(removeOutside);
</script>

<template>
  <div ref="rootEl" class="cm-select" :class="{ open, compact, disabled }">
    <button
      type="button"
      class="cm-trigger"
      role="combobox"
      aria-haspopup="listbox"
      :aria-expanded="open"
      :disabled="disabled"
      :title="title || hint || ''"
      @click="toggle"
      @keydown="onTriggerKey"
    >
      <span class="cm-label">{{ selected ? selected.label : placeholder }}</span>
      <span v-if="hint" class="cm-hint">{{ hint }}</span>
      <span class="cm-caret" aria-hidden="true">▾</span>
    </button>
    <Teleport to="body">
      <div
        v-if="open"
        ref="panelEl"
        class="cm-panel cm-panel-floating"
        :style="panelStyle"
        @keydown.esc.prevent="close"
      >
        <slot name="header" />
        <input
          v-if="showSearch"
          ref="searchEl"
          v-model="query"
          class="cm-search"
          type="text"
          :placeholder="searchPlaceholder"
          autocomplete="off"
          spellcheck="false"
          @keydown="onSearchKey"
        />
        <div ref="listEl" class="cm-list" :style="{ maxHeight: listMaxHeight + 'px' }" role="listbox">
          <template v-for="(group, groupIndex) in grouped" :key="group.name ?? groupIndex">
            <div v-if="group.name" class="cm-group" role="presentation">{{ group.name }}</div>
            <button
              v-for="{ option, index } in group.items"
              :key="option.value"
              type="button"
              class="cm-option"
              :data-index="index"
              :class="{ active: index === active, selected: option.value === model }"
              role="option"
              :aria-selected="option.value === model"
              @mouseenter="active = index"
              @click="choose(option)"
            >
              <span class="cm-option-label">{{ option.label }}</span>
              <span v-if="option.hint" class="cm-option-hint">{{ option.hint }}</span>
            </button>
          </template>
          <div v-if="filtered.length === 0" class="cm-empty">Ничего не найдено</div>
        </div>
      </div>
    </Teleport>
  </div>
</template>
