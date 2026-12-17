import { t } from '../i18n/index.ts';
import { computed, reactive, ref, shallowRef } from 'vue';
import { api } from '../api';
import { errorMessage } from '../lib/errors';
import { collectLeaves, findLeaf, type LayoutNode, type TabItem } from '../layout';
import type { Project } from '../types';
import type { TerminalFocusRequest } from '../terminalFocus';
import type { ITerminalOptions } from 'ghostty-web';
import { parseTerminalConfig } from '../terminalConfig';

export interface TerminalsDeps {
  showNotice(text: string): void;
  openProjectPicker(): void;
  activeProject(): Project | null;
  layoutRoot(): LayoutNode;
  activePaneId(): string;
  openTab(tab: TabItem, opts?: { focusOrigin?: Element | null }): void;
}

/** PTY tabs, their teleport slots and the saved Ghostty appearance. */
export function useTerminals(deps: TerminalsDeps) {
  let termSeq = 1;
  const terminalFocus = shallowRef<TerminalFocusRequest>();
  const terminalSlotMap = reactive(new Map<string, HTMLElement>());

  const terminalSlots = {
    register(tabId: string, el: HTMLElement) {
      terminalSlotMap.set(tabId, el);
    },
    unregister(tabId: string, el: HTMLElement) {
      if (terminalSlotMap.get(tabId) === el) terminalSlotMap.delete(tabId);
    },
  };

  const terminalConfigRaw = ref('');
  const terminalConfigLoading = ref(false);
  const terminalConfigError = ref('');
  let terminalConfigLoaded = false;
  let terminalConfigInFlight: Promise<void> | null = null;

  const terminalConfigOptions = computed<ITerminalOptions>(() => {
    const result = parseTerminalConfig(terminalConfigRaw.value);
    return result.issues.some((issue) => issue.severity === 'error') ? {} : result.options;
  });

  const openTerminalTabs = computed<TabItem[]>(() => {
    const seen = new Set<string>();
    const tabs: TabItem[] = [];
    for (const leaf of collectLeaves(deps.layoutRoot())) {
      for (const tab of leaf.tabs) {
        if (tab.kind === 'terminal' && !seen.has(tab.id)) {
          seen.add(tab.id);
          tabs.push(tab);
        }
      }
    }
    return tabs;
  });

  async function loadTerminalConfig(force = false) {
    if (terminalConfigLoaded && !force) return;
    if (terminalConfigInFlight && !force) return terminalConfigInFlight;
    const req = (async () => {
      terminalConfigLoading.value = true;
      terminalConfigError.value = '';
      try {
        const res = await api.terminalConfig();
        terminalConfigRaw.value = res.config;
        terminalConfigLoaded = true;
      } catch (err) {
        terminalConfigError.value = t('couldNotLoadTerminalConfig') + ' ' + errorMessage(err);
      } finally {
        terminalConfigLoading.value = false;
      }
    })();
    terminalConfigInFlight = req;
    void req.finally(() => {
      if (terminalConfigInFlight === req) terminalConfigInFlight = null;
    });
    return req;
  }

  function onTerminalConfigApplied(config: string) {
    terminalConfigRaw.value = config;
    terminalConfigLoaded = true;
    terminalConfigError.value = '';
  }

  function terminalTab(terminalId: string): TabItem {
    return { id: 'term:' + terminalId, kind: 'terminal', title: 'Terminal #' + termSeq++, terminalId };
  }

  async function openTermTab() {
    const project = deps.activeProject();
    if (!project) {
      deps.showNotice(t('selectAProjectToOpenThe'));
      deps.openProjectPicker();
      return;
    }
    const origin = document.activeElement;
    try {
      const [term] = await Promise.all([api.createTerminal(project.id), loadTerminalConfig()]);
      if (deps.activeProject()?.id === project.id) {
        deps.openTab(terminalTab(term.terminal_id), { focusOrigin: origin });
      }
    } catch (err) {
      deps.showNotice(t('couldNotStartTerminal') + ' ' + errorMessage(err));
    }
  }

  async function restoreRunningTerminals(projectId: string, isCurrent: () => boolean) {
    const [{ terminals }] = await Promise.all([api.listTerminals(projectId), loadTerminalConfig()]);
    if (!isCurrent()) return;
    const root = deps.layoutRoot();
    const leaves = collectLeaves(root);
    const pane = findLeaf(root, deps.activePaneId()) ?? leaves[0];
    const existing = new Set(leaves.flatMap((leaf) => leaf.tabs.map((tab) => tab.terminalId)));
    for (const terminal of terminals) {
      if (existing.has(terminal.terminal_id)) continue;
      const tab = terminalTab(terminal.terminal_id);
      pane.tabs.push(tab);
      pane.activeTabId ??= tab.id;
    }
  }

  /** Returns false when the daemon refused to close the PTY. */
  async function closeTerminal(terminalId: string): Promise<boolean> {
    try {
      await api.closeTerminal(terminalId);
      return true;
    } catch (err) {
      const msg = errorMessage(err);
      if (msg === 'terminal not found') return true;
      deps.showNotice(t('couldNotStopTerminal') + ' ' + msg);
      return false;
    }
  }

  function focusTerminal(request: TerminalFocusRequest | undefined) {
    terminalFocus.value = request;
  }

  return {
    terminalFocus,
    terminalSlotMap,
    terminalSlots,
    terminalConfigRaw,
    terminalConfigLoading,
    terminalConfigError,
    terminalConfigOptions,
    openTerminalTabs,
    loadTerminalConfig,
    onTerminalConfigApplied,
    openTermTab,
    restoreRunningTerminals,
    closeTerminal,
    focusTerminal,
  };
}
