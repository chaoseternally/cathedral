<script setup lang="ts">
import { localizeSessionTitle, t } from './i18n/index.ts';
import { computed, nextTick, onBeforeUnmount, ref, useId, useTemplateRef, watch } from 'vue';
import { useWorkspace } from './context';
import { activeTabOf, collectLeaves, type LayoutNode, type TabItem } from './layout';
import { MIN_SPLIT_PANE_HEIGHT, MIN_SPLIT_PANE_WIDTH, pickCompactLeaf, shouldCompactSplit } from './responsive';
import { CatIcon, type CatIconName } from './ui';
import { terminalPluginEnabled } from './plugins/enabledFlags';
import PaneView from './panes/PaneView.vue';

const props = defineProps<{ node: LayoutNode }>();
const workspace = useWorkspace();
const { dragTab, selectTab, activatePane, closeTab, onDropTab, onResizeSplit, streamingBySession, pendingApprovals, subagentTasks, createNewChat, openTermTab, activePaneId } = workspace;

const pendingSessionIds = computed(() => {
  const ids = new Set<string>();
  for (const entry of pendingApprovals.value) {
    const task = subagentTasks.value.find((item) => item.id === entry.session_id);
    const sid = task?.session_id || entry.session_id;
    if (sid) ids.add(sid);
  }
  return ids;
});

function isTabWaitingApproval(tab: TabItem): boolean {
  return tab.kind === 'chat' && Boolean(tab.sessionId && pendingSessionIds.value.has(tab.sessionId));
}

function splitActiveRight(paneId: string, tabId: string | null) {
  if (!tabId) return;
  dragTab.value = { fromPaneId: paneId, tabId };
  onDropTab(paneId, 'right');
}

function tabIcon(kind: TabItem['kind']): CatIconName {
  if (kind === 'chat') return 'chat';
  if (kind === 'code') return 'file-code';
  if (kind === 'diff' || kind === 'full-diff') return 'git';
  if (kind === 'terminal') return 'terminal';
  if (kind === 'context') return 'layers';
  if (kind === 'acp-child') return 'bot';
  return 'file-text';
}

function isTabStreaming(tab: TabItem): boolean {
  return tab.kind === 'chat' && Boolean(tab.sessionId && streamingBySession.value[tab.sessionId]?.active);
}

type Zone = 'left' | 'right' | 'top' | 'bottom' | 'center';

const dropZone = ref<Zone | null>(null);
const splitEl = useTemplateRef<HTMLElement>('splitEl');
const splitSize = ref({ width: 0, height: 0 });
const compact = computed(
  () =>
    props.node.type === 'split' &&
    shouldCompactSplit(props.node.dir, splitSize.value.width, splitSize.value.height),
);
const compactLeaves = computed(() => (props.node.type === 'split' ? collectLeaves(props.node) : []));
const compactLeaf = computed(() =>
  props.node.type === 'split' && compact.value ? pickCompactLeaf(props.node, activePaneId.value) : null,
);

function leafTab(leaf: LayoutNode): TabItem | null {
  return activeTabOf(leaf);
}

function leafLabel(leaf: LayoutNode): string {
  const tab = leafTab(leaf);
  if (!tab) return t('emptyPane');
  return tab.kind === 'chat' ? localizeSessionTitle(tab.title) : tab.title;
}

function leafIcon(leaf: LayoutNode): CatIconName {
  const tab = leafTab(leaf);
  return tab ? tabIcon(tab.kind) : 'layers';
}

let splitObserver: ResizeObserver | undefined;
function measureSplit(el: HTMLElement) {
  const rect = el.getBoundingClientRect();
  splitSize.value = { width: rect.width, height: rect.height };
}
watch(
  splitEl,
  (el, prev) => {
    if (prev) splitObserver?.unobserve(prev);
    if (!el) return;
    if (!splitObserver && typeof ResizeObserver !== 'undefined') {
      splitObserver = new ResizeObserver((entries) => {
        const rect = entries[0]?.contentRect;
        if (!rect) return;
        splitSize.value = { width: rect.width, height: rect.height };
      });
    }
    splitObserver?.observe(el);
    measureSplit(el);
  },
  { flush: 'post' },
);
const activeTab = computed(() => activeTabOf(props.node));
const paneUid = useId();
const activeTabIndex = computed(() => {
  const node = props.node;
  if (node.type !== 'leaf') return -1;
  const activeTabId = node.activeTabId;
  return node.tabs.findIndex((tab) => tab.id === activeTabId);
});

const zoneLabel: Record<Zone, string> = {
  get left() { return t('splitLeft'); },
  get right() { return t('splitRight'); },
  get top() { return t('splitUp'); },
  get bottom() { return t('splitDown'); },
  get center() { return t('moveHere'); },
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

const insertion = ref<{ index: number; left: number } | null>(null);
watch(dragTab, () => {
  insertion.value = null;
  dropZone.value = null;
});

function tabSlot(e: DragEvent, list: HTMLElement) {
  const strip = (e.currentTarget as HTMLElement).getBoundingClientRect();
  const bounds = list.getBoundingClientRect();
  const pointer = Math.max(bounds.left, Math.min(bounds.right, e.clientX));
  let index = 0;
  let x = bounds.left;
  for (const el of list.children) {
    const rect = el.getBoundingClientRect();
    if (pointer < rect.left + rect.width / 2) {
      x = rect.left;
      break;
    }
    x = rect.right;
    index++;
  }
  x = Math.max(bounds.left, Math.min(bounds.right, x));
  return { index, left: x - strip.left - 1 };
}

function onStripOver(e: DragEvent) {
  const list = tabListEl.value;
  if (!dragTab.value || !list) return;
  e.preventDefault();
  if (e.dataTransfer) e.dataTransfer.dropEffect = 'move';
  dropZone.value = null;
  const rect = list.getBoundingClientRect();
  if (e.clientX < rect.left + 24) list.scrollLeft -= 20;
  else if (e.clientX > rect.right - 24) list.scrollLeft += 20;
  insertion.value = tabSlot(e, list);
}

function onStripDrop(e: DragEvent) {
  const list = tabListEl.value;
  if (!dragTab.value || !list) return;
  e.preventDefault();
  onDropTab(props.node.id, 'center', tabSlot(e, list).index);
}

function onDragOver(e: DragEvent) {
  insertion.value = null;
  if (!dragTab.value) return;
  e.preventDefault();
  if (e.dataTransfer) e.dataTransfer.dropEffect = 'move';
  dropZone.value = calcZone(e);
}

function onDragLeave(e: DragEvent) {
  const current = e.currentTarget as HTMLElement | null;
  const next = e.relatedTarget as Node | null;
  if (current && next && current.contains(next)) return;
  insertion.value = null;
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


const tabListEl = useTemplateRef<HTMLElement>('tabListEl');

function onTabWheel(event: WheelEvent) {
  const el = tabListEl.value;
  if (!el || el.scrollWidth <= el.clientWidth) return;
  if (Math.abs(event.deltaY) > Math.abs(event.deltaX)) {
    el.scrollLeft += event.deltaY;
  }
}

onBeforeUnmount(() => {
  finishResize?.();
  splitObserver?.disconnect();
  splitObserver = undefined;
  dropZone.value = null;
});
</script>

<template>
  <div
    v-if="node.type === 'split'"
    ref="splitEl"
    :style="{ '--pane-min': (node.dir === 'row' ? MIN_SPLIT_PANE_WIDTH : MIN_SPLIT_PANE_HEIGHT) + 'px' }"
    class="split-node"
    :class="['dir-' + node.dir, { 'split-node--compact': compact }]"
  >
    <template v-if="compact">
      <div class="pane-switcher" role="group" :aria-label="t('paneTabs')">
        <button
          v-for="leaf in compactLeaves"
          :key="leaf.id"
          type="button"
          class="pane-switcher-btn"
          :class="{ active: compactLeaf?.id === leaf.id }"
          :aria-pressed="compactLeaf?.id === leaf.id"
          :title="leafLabel(leaf)"
          @click="activatePane(leaf.id)"
        >
          <CatIcon :name="leafIcon(leaf)" :size="12" />
          <span class="pane-switcher-label">{{ leafLabel(leaf) }}</span>
        </button>
      </div>
      <div class="split-compact-body">
        <SplitPane v-if="compactLeaf" :node="compactLeaf" />
      </div>
    </template>
    <template v-else>
      <div class="split-child" :style="{ flex: `${(node.ratio * 100).toFixed(2)} 1 0` }">
        <SplitPane :node="node.a" />
      </div>
      <div
        :class="node.dir === 'row' ? 'pane-divider-x' : 'pane-divider-y'"
        role="separator"
        :aria-label="node.dir === 'row' ? t('resizePaneWidth') : t('resizePaneHeight')"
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
    </template>
  </div>

  <section
    v-else
    class="editor-pane"
    @dragover="onDragOver"
    @dragleave="onDragLeave"
    @drop="(e) => onDrop(e, node.id)"
  >
    <div
      class="tab-strip"
      @dragover.stop="onStripOver"
      @dragleave="onDragLeave"
      @drop.stop="onStripDrop"
    >
      <span v-if="insertion" class="tab-insertion" :style="{ left: insertion.left + 'px' }" aria-hidden="true" />
      <div ref="tabListEl" class="tab-strip-list" role="tablist" :aria-label="t('paneTabs')" @wheel.passive="onTabWheel">
        <div
          v-for="(tab, tabIndex) in node.tabs"
          :key="tab.id"
          class="ed-tab"
          :class="{ active: node.activeTabId === tab.id, dragging: dragTab?.tabId === tab.id }"
          :title="tab.kind === 'chat' ? localizeSessionTitle(tab.title) : tab.title"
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
            <span v-if="isTabWaitingApproval(tab)" class="ed-tab-warn" :title="t('awaitingApproval')" aria-hidden="true" />
            <span v-else-if="isTabStreaming(tab)" class="ed-tab-live" aria-hidden="true" />
            <CatIcon v-else :name="tabIcon(tab.kind)" :size="12" class="ed-tab-ico" />
            <span class="ed-tab-title">{{ tab.kind === 'chat' ? localizeSessionTitle(tab.title) : tab.title }}</span>
          </button>
          <button
            type="button"
            class="tab-close"
            :aria-label="`${t('closeTab')} ${tab.kind === 'chat' ? localizeSessionTitle(tab.title) : tab.title}`"
            @click.stop="closeTab(node.id, tab.id)"
          >
            <CatIcon name="close" :size="11" />
          </button>
        </div>
      </div>
      <div class="tab-strip-actions">
        <button
          v-if="node.tabs.length > 1 && node.activeTabId"
          type="button"
          class="tab-strip-btn"
          :title="t('openCurrentTabInARight')"
          :aria-label="t('openCurrentTabOnTheRight')"
          @click="splitActiveRight(node.id, node.activeTabId)"
        >
          <CatIcon name="split" :size="13" />
        </button>
        <button type="button" class="tab-strip-btn" :title="t('newChat')" :aria-label="t('newChat')" @click="createNewChat">
          <CatIcon name="plus" :size="13" />
        </button>
        <button v-if="terminalPluginEnabled" type="button" class="tab-strip-btn" :title="t('newTerminal')" :aria-label="t('newTerminal')" @click="openTermTab">
          <CatIcon name="terminal" :size="13" />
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
    <div v-else class="pane-empty">
      <span class="pane-empty__icon"><CatIcon name="layers" :size="18" /></span>
      <strong>{{ t('emptyPane') }}</strong>
      <span>{{ t('openAChatFileOrDiff') }}</span>
    </div>

    <div class="drop-overlay" :class="{ show: Boolean(dropZone) }">
      <div v-if="dropZone" class="drop-preview" :class="'zone-' + dropZone">{{ zoneLabel[dropZone] }}</div>
    </div>
  </section>
</template>
