import { computed, onBeforeUnmount, onMounted } from 'vue';
import { api } from './api';
import { collectLeaves, findLeaf } from './layout';
import { modelKey } from './lib/modelKey';
import { useFiles } from './composables/useFiles';
import { useGit } from './composables/useGit';
import { useLayout } from './composables/useLayout';
import { useLiveFeed } from './composables/useLiveFeed';
import { useNotices } from './composables/useNotices';
import { useProjects } from './composables/useProjects';
import { useSessions } from './composables/useSessions';
import { useSettings } from './composables/useSettings';
import { useTerminals } from './composables/useTerminals';
import { useUiShell } from './composables/useUiShell';
import type { WsEvent } from './types';

/**
 * Builds the single workspace store: one instance per app, provided through
 * `workspaceKey`. Domain composables own their state; this function only wires
 * cross-domain actions and lifecycle.
 */
export function createWorkspace() {
  const notices = useNotices();
  let saveLayout = () => {};
  const shell = useUiShell({ onChange: () => saveLayout() });

  let currentProjectId = () => '';
  let currentProjectRoot = () => '';
  const layout = useLayout({
    showNotice: notices.showNotice,
    closeTerminal: (terminalId) => terminals.closeTerminal(terminalId),
    scheduleSave: () => saveLayout(),
    focusTerminal: (request) => {
      terminals.terminalFocus.value = request;
    },
    currentProjectId: () => currentProjectId(),
  });

  const sessions = useSessions({
    showNotice: notices.showNotice,
    openTab: layout.openTab,
    closeTabsForSession: layout.closeTabsForSession,
    updateTabTitle: layout.updateTabTitle,
    hasChatTab: layout.hasChatTab,
    activeProjectRoot: () => currentProjectRoot(),
  });

  const files = useFiles({
    showNotice: notices.showNotice,
    openProjectPicker: () => projects.openProjectPicker(),
    openTab: layout.openTab,
    activeProjectId: () => currentProjectId(),
    sendMessage: sessions.sendMessage,
  });

  const git = useGit({
    showNotice: notices.showNotice,
    activeProject: () => projects.activeProject.value,
    refreshWorkspaceData: () => projects.refreshWorkspaceData(),
  });

  const terminals = useTerminals({
    showNotice: notices.showNotice,
    openProjectPicker: () => projects.openProjectPicker(),
    activeProject: () => projects.activeProject.value,
    layoutRoot: () => layout.layoutRoot.value,
    activePaneId: () => layout.activePaneId.value,
    openTab: layout.openTab,
  });

  const settings = useSettings({
    showNotice: notices.showNotice,
    refreshContextsForLoaded: sessions.refreshContextsForLoaded,
    loadTerminalConfig: () => terminals.loadTerminalConfig(),
    activeProjectId: () => currentProjectId(),
  });

  const projects = useProjects({
    showNotice: notices.showNotice,
    layout: {
      layoutRoot: layout.layoutRoot,
      activePaneId: layout.activePaneId,
      restoreLayout: layout.restoreLayout,
      resetLayout: layout.resetLayout,
    },
    shell: { leftOpen: shell.leftOpen, leftWidth: shell.leftWidth, leftTab: shell.leftTab },
    sessions,
    files,
    git,
    terminals,
  });

  saveLayout = projects.scheduleLayoutSave;
  currentProjectId = () => projects.activeProject.value?.id || '';
  currentProjectRoot = () => projects.activeProject.value?.root_path || '';

  let pluginEventSink: ((event: WsEvent) => void) | undefined;
  const feed = useLiveFeed({
    showNotice: notices.showNotice,
    streamingBySession: sessions.streamingBySession,
    approvals: sessions.approvals,
    setApprovalEntries: sessions.setApprovalEntries,
    refreshApprovals: () => {
      void sessions.refreshApprovals();
    },
    applySubagentTask: sessions.applySubagentTask,
    setMessages: sessions.setMessages,
    applyServerMessage: sessions.applyServerMessage,
    refreshSessionContext: sessions.refreshSessionContext,
    contextBySession: sessions.contextBySession,
    onPluginEvent: (event) => pluginEventSink?.(event),
  });

  /** App.vue wires this to the plugin host once it exists. */
  function setPluginEventSink(sink?: (event: WsEvent) => void) {
    pluginEventSink = sink;
  }

  sessions.bindFlushDeltas(feed.flushStreams);

  const defaultChatSessionId = computed(() => {
    const pane = findLeaf(layout.layoutRoot.value, layout.activePaneId.value);
    const active = pane?.tabs.find((tab) => tab.kind === 'chat' && tab.sessionId);
    if (active?.sessionId) return active.sessionId;
    for (const leaf of collectLeaves(layout.layoutRoot.value)) {
      const chat = leaf.tabs.find((tab) => tab.kind === 'chat' && tab.sessionId);
      if (chat?.sessionId) return chat.sessionId;
    }
    return sessions.sessions.value[0]?.id || '';
  });

  async function bootstrap() {
    const [providersRes, approvalsRes, projectsRes] = await Promise.all([
      api.providers(),
      api.listApprovals(),
      api.listProjects(),
    ]);
    settings.applyProviders(providersRes.providers);
    sessions.setApprovals(approvalsRes.approvals);
    projects.projects.value = projectsRes.projects;

    // Chats belong to a workspace, so the project has to be restored before
    // its chat list is requested; activation loads the project's chats itself.
    const restored = await projects.restoreProject();
    if (!projects.activeProject.value) {
      await sessions.loadSessions();
      await projects.refreshWorkspaceData();
    }
    if (sessions.sessions.value.length === 0) {
      sessions.addSession(
        await api.createSession('Новая сессия', projects.activeProject.value?.root_path || ''),
      );
    }
    if (!restored) {
      await sessions.openChatTab(sessions.sessions.value[0]);
    }
    try {
      const dm = await api.defaultModel();
      settings.defaultModelKey.value = modelKey(dm.provider, dm.model);
      if (settings.defaultModelKey.value) settings.selectedModelKey.value = settings.defaultModelKey.value;
    } catch {
      // Default model is optional; the composer stays without a model.
    }
    settings.refreshModels(false).catch(() => {});
  }

  const onKeydown = (e: KeyboardEvent) => {
    if (projects.pickerOpen.value) return;
    if (e.key === 'Escape' && files.ctxMenu.value) {
      files.closeTreeMenu();
    }
    if (e.key === 'Escape' && settings.settingsOpen.value) {
      e.preventDefault();
      settings.closeSettings();
      return;
    }
    if (e.altKey && e.key.toLowerCase() === 'b') {
      e.preventDefault();
      if (sessions.branchesOpen.value) sessions.branchesOpen.value = false;
      else void sessions.openBranchesModal();
    }
  };

  const onWindowClick = () => files.closeTreeMenu();

  function init() {
    shell.applyTheme(shell.theme.value);
    window.addEventListener('keydown', onKeydown);
    window.addEventListener('click', onWindowClick);
    feed.start();
    bootstrap().catch((err) => notices.showNotice('Ошибка загрузки: ' + String(err)));
  }

  function dispose() {
    window.removeEventListener('keydown', onKeydown);
    window.removeEventListener('click', onWindowClick);
    feed.stop();
    pluginEventSink = undefined;
    sessions.dispose();
    projects.dispose();
    shell.dispose();
    notices.dispose();
  }

  onMounted(init);
  onBeforeUnmount(dispose);

  return {
    ...notices,
    ...shell,
    ...layout,
    ...sessions,
    ...files,
    ...git,
    ...terminals,
    ...settings,
    ...projects,
    defaultChatSessionId,
    setPluginEventSink,
    init,
    dispose,
  };
}
