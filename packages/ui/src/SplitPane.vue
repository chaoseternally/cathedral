<script setup lang="ts">
import { computed, onBeforeUnmount, ref, useTemplateRef } from 'vue';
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
      @pointerdown="(e) => startSplitResize(e, node)"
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
    <div class="tab-strip">
      <div
        v-for="tab in node.tabs"
        :key="tab.id"
        class="ed-tab"
        :class="{ active: node.activeTabId === tab.id }"
        draggable="true"
        @click="selectTab(node.id, tab.id)"
        @dragstart="(e) => onDragStart(e, node.id, tab.id)"
        @dragend="(dragTab = null)"
      >
        <span>{{ tab.title }}</span>
        <button type="button" class="tab-close" @click.stop="closeTab(node.id, tab.id)">×</button>
      </div>
    </div>

    <PaneView v-if="activeTab" :tab="activeTab" />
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
