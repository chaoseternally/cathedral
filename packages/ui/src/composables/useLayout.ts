import { ref } from 'vue';
import {
  activeTabOf,
  collectLeaves,
  findLeaf,
  findSplit,
  hasNodeId,
  removeLeaf,
  replaceNode,
  type LayoutNode,
  type LeafNode,
  type TabItem,
} from '../layout.ts';
import { nextLayoutSeq } from '../projectLayout.ts';
import type { TerminalFocusRequest } from '../terminalFocus';

export interface LayoutDeps {
  showNotice(text: string): void;
  closeTerminal(terminalId: string): Promise<boolean>;
  scheduleSave(): void;
  focusTerminal(request: TerminalFocusRequest | undefined): void;
  currentProjectId(): string;
}

export type DropZone = 'left' | 'right' | 'top' | 'bottom' | 'center';

/** Pane tree mutations: tabs, splits and drag-and-drop. */
export function useLayout(deps: LayoutDeps) {
  let seq = 2;
  const layoutRoot = ref<LayoutNode>({ type: 'leaf', id: 'p1', activeTabId: null, tabs: [] });
  const activePaneId = ref('p1');
  const dragTab = ref<{ tabId: string; fromPaneId: string } | null>(null);

  function nextNodeId(prefix: 'p' | 'sp'): string {
    let id: string;
    do {
      id = prefix + seq++;
    } while (hasNodeId(layoutRoot.value, id));
    return id;
  }

  function restoreLayout(node: LayoutNode) {
    layoutRoot.value = node;
    seq = nextLayoutSeq(node);
  }

  function resetLayout() {
    layoutRoot.value = { type: 'leaf', id: 'p1', activeTabId: null, tabs: [] };
    activePaneId.value = 'p1';
    seq = 2;
  }

  function selectTab(paneId: string, tabId: string) {
    const pane = findLeaf(layoutRoot.value, paneId);
    const tab = pane?.tabs.find((item) => item.id === tabId);
    if (!pane || !tab) return;
    pane.activeTabId = tab.id;
    activePaneId.value = pane.id;
    deps.focusTerminal(
      tab.terminalId ? { terminalId: tab.terminalId, origin: document.activeElement } : undefined,
    );
    deps.scheduleSave();
  }

  function activatePane(paneId: string) {
    const pane = findLeaf(layoutRoot.value, paneId);
    if (!pane) return;
    activePaneId.value = pane.id;
    deps.scheduleSave();
  }

  function openTab(spec: TabItem, opts?: { focusOrigin?: Element | null }) {
    const origin = opts && 'focusOrigin' in opts ? (opts.focusOrigin ?? null) : document.activeElement;
    const leaves = collectLeaves(layoutRoot.value);
    for (const pane of leaves) {
      const existing = pane.tabs.find((tab) => tab.id === spec.id);
      if (existing) {
        // Re-opening a tab (e.g. another citation into the same file) retargets
        // it instead of silently keeping the first spec.
        if (spec.filePath) existing.filePath = spec.filePath;
        if (spec.sessionId) existing.sessionId = spec.sessionId;
        if (spec.scope) existing.scope = spec.scope;
        if (spec.line !== undefined) existing.line = spec.line;
        pane.activeTabId = existing.id;
        activePaneId.value = pane.id;
        deps.focusTerminal(existing.terminalId ? { terminalId: existing.terminalId, origin } : undefined);
        deps.scheduleSave();
        return;
      }
    }
    const pane = findLeaf(layoutRoot.value, activePaneId.value) || leaves[0];
    pane.tabs.push(spec);
    pane.activeTabId = spec.id;
    activePaneId.value = pane.id;
    deps.focusTerminal(spec.terminalId ? { terminalId: spec.terminalId, origin } : undefined);
    deps.scheduleSave();
  }

  function updateTabTitle(sessionId: string, title: string) {
    for (const leaf of collectLeaves(layoutRoot.value)) {
      const tab = leaf.tabs.find((item) => item.id === 'chat:' + sessionId);
      if (tab) tab.title = title;
    }
    deps.scheduleSave();
  }

  function removeTab(pane: LeafNode, idx: number) {
    const tabId = pane.tabs[idx].id;
    pane.tabs.splice(idx, 1);
    const leaves = collectLeaves(layoutRoot.value);
    if (pane.tabs.length === 0) {
      if (leaves.length > 1) {
        layoutRoot.value = removeLeaf(layoutRoot.value, pane.id);
        activePaneId.value = collectLeaves(layoutRoot.value)[0].id;
      } else {
        pane.activeTabId = null;
      }
    } else if (pane.activeTabId === tabId) {
      pane.activeTabId = pane.tabs[Math.max(0, idx - 1)].id;
    }
    deps.scheduleSave();
  }

  async function closeTab(paneId: string, tabId: string) {
    const pane = findLeaf(layoutRoot.value, paneId);
    if (!pane) return;
    const idx = pane.tabs.findIndex((tab) => tab.id === tabId);
    if (idx === -1) return;
    const closing = pane.tabs[idx];
    if (closing.kind !== 'terminal' || !closing.terminalId) {
      removeTab(pane, idx);
      return;
    }
    const projectId = deps.currentProjectId();
    const closed = await deps.closeTerminal(closing.terminalId);
    if (!closed) return;
    if (deps.currentProjectId() !== projectId) return;
    for (const leaf of collectLeaves(layoutRoot.value)) {
      const currentIdx = leaf.tabs.findIndex((tab) => tab.id === tabId);
      if (currentIdx !== -1) {
        removeTab(leaf, currentIdx);
        break;
      }
    }
  }

  function closeTabsForSession(sessionId: string) {
    const tabIds = new Set(['chat:' + sessionId, 'ctx:' + sessionId]);
    for (const leaf of collectLeaves(layoutRoot.value)) {
      for (const tab of [...leaf.tabs]) {
        if (tabIds.has(tab.id)) void closeTab(leaf.id, tab.id);
      }
    }
  }

  function onDropTab(targetPaneId: string, zone: DropZone, insertAt?: number) {
    if (!dragTab.value) return;
    const { fromPaneId, tabId } = dragTab.value;
    dragTab.value = null;
    const fromPane = findLeaf(layoutRoot.value, fromPaneId);
    const targetPane = findLeaf(layoutRoot.value, targetPaneId);
    if (!fromPane || !targetPane) return;
    if (fromPaneId === targetPaneId && fromPane.tabs.length === 1) return;
    const idx = fromPane.tabs.findIndex((tab) => tab.id === tabId);
    if (idx === -1) return;
    if (zone === 'center' && fromPane === targetPane && insertAt !== undefined) {
      // The slot is measured before removing the source tab.
      const dest = insertAt > idx ? insertAt - 1 : insertAt;
      if (dest === idx) return;
      const [moved] = fromPane.tabs.splice(idx, 1);
      fromPane.tabs.splice(dest, 0, moved);
      deps.scheduleSave();
      return;
    }
    const [tab] = fromPane.tabs.splice(idx, 1);
    if (fromPane.activeTabId === tab.id) {
      fromPane.activeTabId = fromPane.tabs[Math.max(0, idx - 1)]?.id || null;
    }
    if (zone === 'center') {
      targetPane.tabs.splice(insertAt ?? targetPane.tabs.length, 0, tab);
      targetPane.activeTabId = tab.id;
      activePaneId.value = targetPane.id;
    } else {
      const newLeaf: LayoutNode = { type: 'leaf', id: nextNodeId('p'), activeTabId: tab.id, tabs: [tab] };
      const dir = zone === 'left' || zone === 'right' ? 'row' : 'col';
      const first = zone === 'left' || zone === 'top' ? newLeaf : targetPane;
      const second = zone === 'left' || zone === 'top' ? targetPane : newLeaf;
      layoutRoot.value = replaceNode(layoutRoot.value, targetPaneId, {
        type: 'split',
        id: nextNodeId('sp'),
        dir,
        ratio: 0.5,
        a: first,
        b: second,
      });
      activePaneId.value = newLeaf.id;
    }
    if (fromPane.tabs.length === 0 && collectLeaves(layoutRoot.value).length > 1) {
      layoutRoot.value = removeLeaf(layoutRoot.value, fromPaneId);
    }
    deps.scheduleSave();
  }

  function onResizeSplit(splitId: string, ratio: number) {
    const split = findSplit(layoutRoot.value, splitId);
    if (split) split.ratio = ratio;
    deps.scheduleSave();
  }

  function hasChatTab(): boolean {
    return collectLeaves(layoutRoot.value).some((leaf) => leaf.tabs.some((tab) => tab.kind === 'chat'));
  }

  function hasTab(tabId: string): boolean {
    return collectLeaves(layoutRoot.value).some((leaf) => leaf.tabs.some((tab) => tab.id === tabId));
  }

  return {
    layoutRoot,
    activePaneId,
    dragTab,
    selectTab,
    activatePane,
    openTab,
    hasTab,
    closeTab,
    closeTabsForSession,
    updateTabTitle,
    onDropTab,
    onResizeSplit,
    hasChatTab,
    restoreLayout,
    resetLayout,
    activeTabOf,
    collectLeaves,
    findLeaf,
  };
}
