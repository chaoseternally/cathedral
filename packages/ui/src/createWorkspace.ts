import { t } from './i18n/index.ts';
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { api } from './api';
import { collectLeaves, findLeaf } from './layout';
import { modelKey } from './lib/modelKey';
import { useFiles } from './composables/useFiles';
import { useGit } from './composables/useGit';
import { useLayout } from './composables/useLayout';
import { useBtw } from './composables/useBtw';
import { useCrons } from './composables/useCrons';
import { useLiveFeed } from './composables/useLiveFeed';
import { useNotices } from './composables/useNotices';
import { usePluginJobs } from './composables/usePluginJobs';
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

  const btw = useBtw({ showNotice: notices.showNotice });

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
    hasTab: layout.hasTab,
    activeProjectId: () => currentProjectId(),
    activeProjectRoot: () => currentProjectRoot(),
    sendMessage: sessions.sendMessage,
  });

  const git = useGit({
    showNotice: notices.showNotice,
    activeProject: () => projects.activeProject.value,
    refreshWorkspaceData: () => projects.refreshWorkspaceData(),
    refreshOpenDiffs: () => refreshOpenTabsSilent({ refreshCode: false, refreshDiffs: true }),
    onScopeChanged: (from, to, path) => files.migrateDiffCollapsedScope(from, to, path),
    activeSessionId: () => defaultChatSessionId.value,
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

  const cronsState = useCrons({ showNotice: notices.showNotice });

  const pluginJobsState = usePluginJobs({ showNotice: notices.showNotice });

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

  function openWorkspaceFileTargets(): string[] {
    const seen = new Set<string>();
    for (const leaf of collectLeaves(layout.layoutRoot.value)) {
      for (const tab of leaf.tabs) {
        if ((tab.kind === 'code' || tab.kind === 'diff') && tab.filePath) {
          seen.add(tab.filePath);
        }
      }
    }
    return [...seen].sort();
  }

  function refreshExpandedTreeDirs(targetDirs?: string[]) {
    const dirs = targetDirs
      ? targetDirs.filter((d) => d === '' || files.expandedDirs.value.has(d))
      : ['', ...files.expandedDirs.value];
    for (const dir of dirs) {
      if (Array.isArray(files.treeChildren.value[dir]) || (dir === '' && shell.leftTab.value === 'files')) {
        void files.loadTreeDir(dir, true, { silent: true });
      }
    }
  }

  function refreshOpenTabsSilent(opts: {
    refreshCode: boolean;
    refreshDiffs: boolean;
    changedFiles?: Set<string>;
  }) {
    const projectId = currentProjectId();
    if (!projectId) return;
    const seen = new Set<string>();
    for (const leaf of collectLeaves(layout.layoutRoot.value)) {
      for (const tab of leaf.tabs) {
        if (tab.kind === 'code' && tab.filePath && opts.refreshCode) {
          if (opts.changedFiles && !opts.changedFiles.has(tab.filePath)) continue;
          const key = 'code:' + tab.filePath;
          if (seen.has(key)) continue;
          seen.add(key);
          void files.fetchCode(projectId, tab.filePath, { silent: true });
        } else if (tab.kind === 'diff' && tab.filePath && opts.refreshDiffs) {
          if (opts.changedFiles && !opts.changedFiles.has(tab.filePath)) continue;
          const scope = tab.scope || 'unstaged';
          const key = 'diff:' + scope + ':' + tab.filePath;
          if (seen.has(key)) continue;
          seen.add(key);
          void files.loadDiff(projectId, scope, tab.filePath, { silent: true });
        } else if (tab.kind === 'full-diff' && opts.refreshDiffs && !seen.has('full-diff')) {
          seen.add('full-diff');
          void files.loadFullDiff({ silent: true });
        }
      }
    }
  }

  let watchTimer: number | undefined;
  let lastFocusRefreshAt = 0;

  function sendWorkspaceWatch() {
    const projectId = currentProjectId();
    if (!projectId) {
      feed.send({ type: 'watch_workspace', project_id: '', dirs: [], files: [] });
      return;
    }
    const dirs = ['', ...files.expandedDirs.value].sort();
    const watchedFiles = openWorkspaceFileTargets();
    feed.send({
      type: 'watch_workspace',
      project_id: projectId,
      dirs,
      files: watchedFiles,
    });
  }

  function scheduleWorkspaceWatch() {
    window.clearTimeout(watchTimer);
    watchTimer = window.setTimeout(sendWorkspaceWatch, 50);
  }

  function handleWorkspaceChanged(ev: WsEvent) {
    if (!ev.project_id || ev.project_id !== currentProjectId()) return;
    if (ev.git_changed) {
      void git.refreshGitStatus({ silent: true });
      if (git.gitBranches.value.length > 0) void git.refreshBranches({ silent: true });
      if (git.gitCommits.value.length > 0) void git.refreshCommits({ silent: true });
    }
    if (Array.isArray(ev.dirs) && ev.dirs.length > 0) {
      refreshExpandedTreeDirs(ev.dirs);
    }
    const changedFiles = Array.isArray(ev.files) && ev.files.length > 0 ? new Set(ev.files) : undefined;
    if (changedFiles) {
      refreshOpenTabsSilent({
        refreshCode: true,
        refreshDiffs: false,
        changedFiles,
      });
    }
    if (ev.git_changed || changedFiles) {
      refreshOpenTabsSilent({
        refreshCode: false,
        refreshDiffs: true,
        changedFiles: ev.git_changed ? undefined : changedFiles,
      });
    }
  }

  function refreshAllOpenWorkspaceSilent(includeCode: boolean) {
    if (!currentProjectId()) return;
    void git.refreshGitStatus({ silent: true });
    refreshExpandedTreeDirs();
    refreshOpenTabsSilent({ refreshCode: includeCode, refreshDiffs: true });
  }

  const watchSignature = computed(() => {
    const projectId = currentProjectId();
    if (!projectId) return '';
    return JSON.stringify({
      projectId,
      dirs: ['', ...files.expandedDirs.value].sort(),
      files: openWorkspaceFileTargets(),
    });
  });

  watch(watchSignature, () => scheduleWorkspaceWatch());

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
    applyAcpChild: sessions.applyAcpChild,
    applyAcpCommands: sessions.applyAcpCommands,
    applyAcpControls: sessions.applyAcpControls,
    applyAcpMode: sessions.applyAcpMode,
    applyAcpPlan: sessions.applyAcpPlan,
    applyAcpContext: settings.applyAcpContext,
    applyAcpRetry: settings.applyAcpRetry,
    applyAcpElicitationCreated: sessions.applyAcpElicitationCreated,
    applyAcpElicitationResolved: sessions.applyAcpElicitationResolved,
    setMessages: sessions.setMessages,
    applyServerMessage: sessions.applyServerMessage,
    refreshSessionContext: sessions.refreshSessionContext,
    contextBySession: sessions.contextBySession,
    acpChildrenBySession: sessions.acpChildrenBySession,
    syncSessionMessages: sessions.syncSessionMessages,
    onPluginEvent: (event) => pluginEventSink?.(event),
    onBtwEvent: (event) => btw.applyBtwWsEvent(event),
    onConnected: () => {
      sendWorkspaceWatch();
      // Turns run detached on the daemon, so a reconnect must re-attach
      // every open chat to its active turn (or notice it already settled).
      const seen = new Set<string>();
      for (const leaf of collectLeaves(layout.layoutRoot.value)) {
        for (const tab of leaf.tabs) {
          if (tab.kind === 'chat' && tab.sessionId && !seen.has(tab.sessionId)) {
            seen.add(tab.sessionId);
            void sessions.syncSessionMessages(tab.sessionId).catch(() => {});
            void sessions.refreshAcpControls(tab.sessionId).catch(() => {});
          }
        }
      }
    },
    onWorkspaceChanged: handleWorkspaceChanged,
    onTurnDone: (ev) => {
      // A settled turn may have added a sibling reply to the tree.
      if (ev.session_id) void sessions.refreshBranchNodes(ev.session_id);
      refreshAllOpenWorkspaceSilent(true);
    },
    onQueueUpdated: (event) => {
      if (event.session_id) sessions.applyQueueUpdated(event.session_id, event.items);
    },
    onCronRunUpdated: (run) => cronsState.applyCronRun(run),
    onPluginJobUpdated: (job) => pluginJobsState.applyPluginJob(job),
    onPluginAskRequested: (ask) => pluginJobsState.applyPluginAskRequested(ask),
    onPluginAskResolved: (askId) => pluginJobsState.applyPluginAskResolved(askId),
    onScopeGrantRequested: (req) => pluginJobsState.applyScopeGrantRequested(req),
    onScopeGrantResolved: (reqId) => pluginJobsState.applyScopeGrantResolved(reqId),
  });

  /** App.vue wires this to the plugin host once it exists. */
  function setPluginEventSink(sink?: (event: WsEvent) => void) {
    pluginEventSink = sink;
  }

  sessions.bindFlushDeltas(feed.flushStreams);
  sessions.bindStreamControls(feed.bindStreamTurn, feed.clearStreamBuffer);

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

  const projectResolved = ref(false);

  function reportLoadError(err: unknown) {
    notices.showNotice(t('loadError') + ' ' + String(err));
  }

  async function bootstrap() {
    const projectList = api.listProjects();
    void api.listApprovals().then(({ approvals }) => sessions.setApprovals(approvals)).catch(reportLoadError);
    void loadModels().catch(reportLoadError);

    // restoreProject selects the project synchronously before fetching its chats.
    projects.projects.value = (await projectList).projects;
    const restoration = projects.restoreProject();
    projectResolved.value = true;
    const restored = await restoration;
    if (projects.activeProject.value) {
      if (sessions.sessions.value.length === 0) {
        sessions.addSession(
          await api.createSession(t('newSession'), projects.activeProject.value.root_path),
        );
      }
      if (!restored) {
        await sessions.openChatTab(sessions.sessions.value[0]);
      }
    }
  }

  async function loadModels() {
    settings.applyProviders((await api.providers()).providers);
    try {
      const dm = await api.defaultModel();
      settings.defaultModelKey.value = modelKey(dm.provider, dm.model);
      settings.defaultThinking.value = dm.thinking || '';
      if (settings.defaultModelKey.value) settings.selectedModelKey.value = settings.defaultModelKey.value;
    } catch {
      // Default model is optional; the composer stays without a model.
    }
    settings.refreshModels(false).catch(() => {});
  }

  const commandPaletteOpen = ref(false);

  function openCommandPalette() {
    commandPaletteOpen.value = true;
  }

  function closeCommandPalette() {
    commandPaletteOpen.value = false;
  }

  const onKeydown = (e: KeyboardEvent) => {
    if (projects.pickerOpen.value && !projects.activeProject.value) return;
    if ((e.ctrlKey || e.metaKey) && !e.altKey && !e.shiftKey && e.key.toLowerCase() === 'k') {
      e.preventDefault();
      commandPaletteOpen.value = !commandPaletteOpen.value;
      return;
    }
    if (projects.pickerOpen.value) return;
    if (e.key === 'Escape' && commandPaletteOpen.value) {
      e.preventDefault();
      commandPaletteOpen.value = false;
      return;
    }
    if (e.key === 'Escape' && files.ctxMenu.value) {
      files.closeTreeMenu();
    }
    if (e.key === 'Escape' && settings.settingsOpen.value) {
      e.preventDefault();
      settings.closeSettings();
      return;
    }
    if (e.key === 'Escape' && shell.leftOpen.value && shell.sidebarOverlay.value) {
      e.preventDefault();
      shell.closeLeftIfOverlay();
      return;
    }
    if (e.altKey && e.key.toLowerCase() === 'b') {
      e.preventDefault();
      if (sessions.branchesOpen.value) sessions.branchesOpen.value = false;
      else void sessions.openBranchesModal();
    }
  };

  const onWindowClick = () => files.closeTreeMenu();
  const onFocusOrVisible = () => {
    if (document.visibilityState === 'hidden') return;
    const now = Date.now();
    if (now - lastFocusRefreshAt < 2000) return;
    lastFocusRefreshAt = now;
    refreshAllOpenWorkspaceSilent(true);
  };

  function init() {
    shell.applyTheme(shell.theme.value);
    window.addEventListener('keydown', onKeydown);
    window.addEventListener('click', onWindowClick);
    window.addEventListener('focus', onFocusOrVisible);
    document.addEventListener('visibilitychange', onFocusOrVisible);
    feed.start();
    bootstrap().catch((err) => {
      projectResolved.value = true;
      reportLoadError(err);
    });
  }

  function dispose() {
    window.clearTimeout(watchTimer);
    window.removeEventListener('keydown', onKeydown);
    window.removeEventListener('click', onWindowClick);
    window.removeEventListener('focus', onFocusOrVisible);
    document.removeEventListener('visibilitychange', onFocusOrVisible);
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
    ...btw,
    ...sessions,
    ...files,
    ...git,
    ...terminals,
    ...settings,
    ...cronsState,
    ...pluginJobsState,
    ...projects,
    defaultChatSessionId,
    commandPaletteOpen,
    openCommandPalette,
    closeCommandPalette,
    projectResolved,
    setPluginEventSink,
    init,
    dispose,
  };
}
