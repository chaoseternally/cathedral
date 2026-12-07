<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, useId, useTemplateRef } from 'vue';
import { useWorkspace } from './context';
import { activeTabOf, type LayoutNode } from './layout';
import PaneView from './panes/PaneView.vue';

const props = defineProps<{ node: LayoutNode }>();
const workspace = useWorkspace();
const { dragTab, selectTab, closeTab, onDropTab, onResizeSplit } = workspace;

type Zone = 'left' | 'right' | 'top' | 'bottom' | 'center';

const dropZone = ref<Zone | null>(null);
const splitEl = useTemplateRef<HTMLElement>('splitEl');
const activeTab = computed(() => activeTabOf(props.node));
const paneUid = useId();
const activeTabIndex = computed(() => {
  const node = props.node;
  if (node.type !== 'leaf') return -1;
  const activeTabId = node.activeTabId;
  return node.tabs.findIndex((tab) => tab.id === activeTabId);
});

const zoneLabel: Record<Zone, string> = {
  left: 'Сплит слева',
  right: 'Сплит справа',
  top: 'Сплит сверху',
  bottom: 'Сплит снизу',
  center: 'Переместить сюда',
};

function calcZone(e: DragEvent): Zone {
  const target = e.currentTarget as HTMLElement;
  const rect = target.getBoundingClientRect();
  const rx = (e.clientX - rect.left) / rect.width;
  const ry = (e.clientY - rect.top) / rect.height;
  const dists: Array<{ z: Exclude<Zone, 'center'>; d: number }> = [
    { z: 'left', d: rx },
    { z: 'right', d: 1 - rx },
    { z: 'top', d: ry },
    { z: 'bottom', d: 1 - ry },
  ];
  dists.sort((a, b) => a.d - b.d);
  return dists[0].d < 0.25 ? dists[0].z : 'center';
}

function onDragStart(e: DragEvent, paneId: string, tabId: string) {
  if (e.dataTransfer) {
    e.dataTransfer.effectAllowed = 'move';
    // Firefox requires setData() for HTML5 drag-and-drop to start; a custom
    // MIME type also prevents dropping tab IDs as text into chat textareas.
    e.dataTransfer.setData('application/x-cathedral-tab', tabId);
  }
  dragTab.value = { fromPaneId: paneId, tabId };
}

function onDragOver(e: DragEvent) {
  if (!dragTab.value) return;
  e.preventDefault();
  if (e.dataTransfer) e.dataTransfer.dropEffect = 'move';
  dropZone.value = calcZone(e);
}

function onDragLeave(e: DragEvent) {
  const current = e.currentTarget as HTMLElement | null;
  const next = e.relatedTarget as Node | null;
  if (current && next && current.contains(next)) return;
  dropZone.value = null;
}

function onDrop(e: DragEvent, paneId: string) {
  e.preventDefault();
  const zone = calcZone(e);
  dropZone.value = null;
  if (dragTab.value) onDropTab(paneId, zone);
}

let finishResize: (() => void) | undefined;

function startSplitResize(e: PointerEvent, split: LayoutNode) {
  if (split.type !== 'split' || finishResize) return;
  e.preventDefault();
  const el = splitEl.value;
  if (!el) return;
  const rect = el.getBoundingClientRect();
  const kindClass = split.dir === 'row' ? 'resizing-x' : 'resizing-y';
  document.body.classList.add(kindClass);
  const drag = new AbortController();
  const options = { signal: drag.signal };
  finishResize = () => {
    drag.abort();
    finishResize = undefined;
    document.body.classList.remove('resizing-x', 'resizing-y');
  };
  const onMove = (ev: PointerEvent) => {
    const raw = split.dir === 'row' ? (ev.clientX - rect.left) / rect.width : (ev.clientY - rect.top) / rect.height;
    onResizeSplit(split.id, Math.max(0.15, Math.min(0.85, raw)));
  };
  window.addEventListener('pointermove', onMove, options);
  window.addEventListener('pointerup', finishResize, options);
  window.addEventListener('pointercancel', finishResize, options);
}
function resizeSplitByKey(event: KeyboardEvent, split: LayoutNode) {
  if (split.type !== 'split') return;
  const horizontal = split.dir === 'row';
  const backward = horizontal ? event.key === 'ArrowLeft' : event.key === 'ArrowUp';
  const forward = horizontal ? event.key === 'ArrowRight' : event.key === 'ArrowDown';
  if (event.key === 'Home') onResizeSplit(split.id, 0.15);
  else if (event.key === 'End') onResizeSplit(split.id, 0.85);
  else if (backward || forward) {
    const step = event.shiftKey ? 0.1 : 0.02;
    onResizeSplit(split.id, Math.max(0.15, Math.min(0.85, split.ratio + (forward ? step : -step))));
  } else return;
  event.preventDefault();
}

function onTabKeydown(event: KeyboardEvent, paneId: string, tabs: { id: string }[], index: number) {
  const delta = event.key === 'ArrowRight' ? 1 : event.key === 'ArrowLeft' ? -1 : 0;
  const nextIndex = event.key === 'Home' ? 0 : event.key === 'End' ? tabs.length - 1 : (index + delta + tabs.length) % tabs.length;
  if (!delta && event.key !== 'Home' && event.key !== 'End') return;
  const tab = tabs[nextIndex];
  if (!tab) return;
  event.preventDefault();
  selectTab(paneId, tab.id);
  const tabList = (event.currentTarget as HTMLElement).closest('[role="tablist"]');
  nextTick(() => {
    const next = [...(tabList?.querySelectorAll<HTMLButtonElement>('[role="tab"]') ?? [])].find(
      (button) => Number(button.dataset.tabIndex) === nextIndex,
    );
    next?.focus();
  });
}


onBeforeUnmount(() => {
  finishResize?.();
  dropZone.value = null;
});
</script>

<template>
  <div v-if="node.type === 'split'" ref="splitEl" class="split-node" :class="'dir-' + node.dir">
    <div class="split-child" :style="{ flex: `${(node.ratio * 100).toFixed(2)} 1 0` }">
      <SplitPane :node="node.a" />
    </div>
    <div
      :class="node.dir === 'row' ? 'pane-divider-x' : 'pane-divider-y'"
      role="separator"
      :aria-label="node.dir === 'row' ? 'Изменить ширину панелей' : 'Изменить высоту панелей'"
      :aria-orientation="node.dir === 'row' ? 'vertical' : 'horizontal'"
      :aria-valuemin="15"
      :aria-valuemax="85"
      :aria-valuenow="Math.round(node.ratio * 100)"
      tabindex="0"
      @pointerdown="(e) => startSplitResize(e, node)"
      @keydown="(e) => resizeSplitByKey(e, node)"
    />
    <div class="split-child" :style="{ flex: `${((1 - node.ratio) * 100).toFixed(2)} 1 0` }">
      <SplitPane :node="node.b" />
    </div>
  </div>

  <section
    v-else
    class="editor-pane"
    @dragover="onDragOver"
    @dragleave="onDragLeave"
    @drop="(e) => onDrop(e, node.id)"
  >
    <div class="tab-strip" role="tablist" aria-label="Вкладки панели">
      <div
        v-for="(tab, tabIndex) in node.tabs"
        :key="tab.id"
        class="ed-tab"
        :class="{ active: node.activeTabId === tab.id }"
        draggable="true"
        @dragstart="(e) => onDragStart(e, node.id, tab.id)"
        @dragend="(dragTab = null)"
      >
        <button
          :id="`${paneUid}-tab-${tabIndex}`"
          type="button"
          role="tab"
          class="ed-tab-trigger"
          :data-tab-index="tabIndex"
          :tabindex="node.activeTabId === tab.id ? 0 : -1"
          :aria-selected="node.activeTabId === tab.id"
          :aria-controls="`${paneUid}-panel`"
          @click="selectTab(node.id, tab.id)"
          @keydown="onTabKeydown($event, node.id, node.tabs, tabIndex)"
        >
          <span class="ed-tab-title">{{ tab.title }}</span>
        </button>
        <button
          type="button"
          class="tab-close"
          :aria-label="`Закрыть вкладку ${tab.title}`"
          @click.stop="closeTab(node.id, tab.id)"
        >
          ×
        </button>
      </div>
    </div>

    <div
      v-if="activeTab"
      :id="`${paneUid}-panel`"
      class="ed-tabpanel"
      role="tabpanel"
      :aria-labelledby="`${paneUid}-tab-${activeTabIndex}`"
    >
      <PaneView :tab="activeTab" />
    </div>
    <div
      v-else
      style="flex: 1; display: flex; align-items: center; justify-content: center; color: var(--text-dim)"
    >
      Открой чат, файл или diff из левой панели
    </div>

    <div class="drop-overlay" :class="{ show: Boolean(dropZone) }">
      <div v-if="dropZone" class="drop-preview" :class="'zone-' + dropZone">{{ zoneLabel[dropZone] }}</div>
    </div>
  </section>
</template>
