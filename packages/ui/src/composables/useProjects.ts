import { t } from '../i18n/index.ts';
import { computed, nextTick, ref, shallowRef, type Ref } from 'vue';
import { api } from '../api';
import { errorMessage } from '../lib/errors';
import { collectLeaves, type LayoutNode } from '../layout';
import { parseWorkspaceLayout, serializeWorkspaceLayout } from '../projectLayout';
import type { FsDir, Project, Session } from '../types';

export interface ProjectsDeps {
  showNotice(text: string): void;
  layout: {
    layoutRoot: Ref<LayoutNode>;
    activePaneId: Ref<string>;
    restoreLayout(node: LayoutNode): void;
    resetLayout(): void;
  };
  shell: { leftOpen: Ref<boolean>; leftWidth: Ref<number>; leftTab: Ref<string> };
  sessions: {
    setSessions(list: Session[]): void;
    syncSessionMessages(sessionId: string): Promise<void>;
    refreshSubagentTasks(sessionId?: string): Promise<void>;
    loadSessions(projectId?: string): Promise<unknown>;
    createNewChat(): Promise<void>;
    openChatTab(session: Session): Promise<void>;
  };
  files: {
    resetCaches(): void;
    ensureTreeIcons(): void;
    loadTreeDir(path?: string, force?: boolean): Promise<void>;
    fetchCode(projectId: string, path: string): Promise<void>;
    loadDiff(projectId: string, scope: string, path: string, opts?: { silent?: boolean }): Promise<void>;
    loadFullDiff(opts?: { silent?: boolean }): Promise<void>;
    loadCommitDiff(projectId: string, sha: string, opts?: { silent?: boolean }): Promise<void>;
  };
  git: { refreshGitStatus(): Promise<void>; reset(): void };
  terminals: {
    loadTerminalConfig(force?: boolean): Promise<void>;
    restoreRunningTerminals(projectId: string, isCurrent: () => boolean): Promise<void>;
  };
}

const PROJECT_STORAGE_KEY = 'cathedral.project';

export function useProjects(deps: ProjectsDeps) {
  const projects = shallowRef<Project[]>([]);
  const activeProject = ref<Project | null>(null);
  const pickerOpen = ref(false);
  const pickerFilter = ref('');
  const pickerIndex = ref(0);
  const pickerError = ref('');
  const pickerPath = ref('');
  const pickerBusy = ref(false);
  const fsPath = ref('');
  const fsParent = ref('');
  const fsDirs = shallowRef<FsDir[]>([]);
  const fsLoading = ref(false);
  const fsError = ref('');

  let layoutTimer: number | undefined;
  let lastSavedLayout = '';
  let layoutReady = false;
  let projectActivation = 0;

  function projectIdFromUrl(): string {
    const queryId = new URLSearchParams(location.search).get('project');
    if (queryId) return queryId;
    const match = location.pathname.match(/^\/p\/([^/]+)\/?$/);
    return match ? decodeURIComponent(match[1]) : '';
  }

  function setProjectInUrl(id: string) {
    const url = new URL(location.href);
    url.pathname = '/';
    if (id) {
      url.searchParams.set('project', id);
      sessionStorage.setItem(PROJECT_STORAGE_KEY, id);
    } else {
      url.searchParams.delete('project');
      sessionStorage.removeItem(PROJECT_STORAGE_KEY);
    }
    history.replaceState(null, '', url.toString());
  }

  async function refreshWorkspaceData() {
    const gitStatus = deps.git.refreshGitStatus();
    if (deps.shell.leftTab.value === 'files') {
      deps.files.ensureTreeIcons();
      void deps.files.loadTreeDir();
    }
    await gitStatus;
  }

  async function loadSessionsForLayout() {
    const sessionIds = new Set<string>();
    for (const leaf of collectLeaves(deps.layout.layoutRoot.value)) {
      for (const tab of leaf.tabs) {
        if (tab.kind === 'chat' && tab.sessionId) sessionIds.add(tab.sessionId);
      }
    }
    await Promise.all(
      [...sessionIds].map(async (sessionId) => {
        try {
          // syncSessionMessages also re-attaches the active turn: after an F5
          // the restored tab must resume the streaming draft, not just history.
          await deps.sessions.syncSessionMessages(sessionId);
          deps.sessions.refreshSubagentTasks(sessionId).catch(() => {});
        } catch {
          // a tab may reference a deleted session; leave it empty
        }
      }),
    );
  }

  // Restored code/diff/full-diff tabs carry no cached payload after a reload,
  // so fetch each of them again once the project is activated.
  async function loadWorkspaceTabsForLayout() {
    const project = activeProject.value;
    if (!project) return;
    const seen = new Set<string>();
    for (const leaf of collectLeaves(deps.layout.layoutRoot.value)) {
      for (const tab of leaf.tabs) {
        if (tab.kind === 'code' && tab.filePath) {
          const key = 'code:' + tab.filePath;
          if (seen.has(key)) continue;
          seen.add(key);
          void deps.files.fetchCode(project.id, tab.filePath);
        } else if (tab.kind === 'diff' && tab.filePath) {
          const key = 'diff:' + (tab.scope || 'unstaged') + ':' + tab.filePath;
          if (seen.has(key)) continue;
          seen.add(key);
          void deps.files.loadDiff(project.id, tab.scope || 'unstaged', tab.filePath, { silent: true });
        } else if (tab.kind === 'full-diff' && !seen.has('full-diff')) {
          seen.add('full-diff');
          void deps.files.loadFullDiff({ silent: true });
        } else if (tab.kind === 'commit-diff' && tab.commitSha) {
          const key = 'commit-diff:' + tab.commitSha;
          if (seen.has(key)) continue;
          seen.add(key);
          void deps.files.loadCommitDiff(project.id, tab.commitSha, { silent: true });
        }
      }
    }
  }

  async function activateProject(project: Project, opts: { updateUrl?: boolean } = {}): Promise<boolean> {
    if (layoutReady && activeProject.value?.id === project.id) {
      closeProjectPicker();
      return true;
    }
    window.clearTimeout(layoutTimer);
    if (layoutReady) void persistLayout();
    const activation = ++projectActivation;
    layoutReady = false;
    activeProject.value = project;
    lastSavedLayout = project.layout_json;
    if (opts.updateUrl !== false) setProjectInUrl(project.id);
    // Chats are workspace-scoped: the previous project's chat list must not
    // linger in the sidebar or in a branch selection while the new one loads.
    deps.sessions.setSessions([]);
    const parsed = parseWorkspaceLayout(project.layout_json);
    if (parsed) {
      const hasTerminal = collectLeaves(parsed.layout).some((leaf) =>
        leaf.tabs.some((tab) => tab.kind === 'terminal'),
      );
      if (hasTerminal) {
        await deps.terminals.loadTerminalConfig();
        if (activation !== projectActivation) return false;
      }
      deps.layout.restoreLayout(parsed.layout);
      const leaves = collectLeaves(parsed.layout);
      deps.layout.activePaneId.value = (leaves.find((pane) => pane.id === parsed.activePaneId) ?? leaves[0]).id;
      deps.shell.leftOpen.value = parsed.leftOpen;
      deps.shell.leftWidth.value = parsed.leftWidth;
      deps.shell.leftTab.value = parsed.leftTab;
    } else {
      deps.layout.resetLayout();
      lastSavedLayout = '';
    }
    deps.files.resetCaches();
    deps.git.reset();
    pickerOpen.value = false;
    pickerError.value = '';
    await nextTick();
    if (activation !== projectActivation) return false;
    layoutReady = true;
    void deps.terminals
      .restoreRunningTerminals(project.id, () => activation === projectActivation)
      .catch(() => {});
    void refreshWorkspaceData();
    const loaded = await deps.sessions.loadSessions(project.id);
    if (activation !== projectActivation) return false;
    await loadSessionsForLayout();
    void loadWorkspaceTabsForLayout();
    if (!parsed && Array.isArray(loaded)) {
      if (loaded.length === 0) {
        await deps.sessions.createNewChat();
      } else {
        await deps.sessions.openChatTab(loaded[0]);
      }
    }
    return Boolean(parsed);
  }

  async function restoreProject(): Promise<boolean> {
    const urlId = projectIdFromUrl();
    const storedId = sessionStorage.getItem(PROJECT_STORAGE_KEY) || '';
    const candidate =
      projects.value.find((project) => project.id === urlId) ||
      projects.value.find((project) => project.id === storedId) ||
      null;
    if (!candidate) {
      openProjectPicker();
      return false;
    }
    if (!candidate.exists) {
      activeProject.value = null;
      setProjectInUrl('');
      pickerError.value = t('projectFolderUnavailable') + ' ' + candidate.root_path;
      openProjectPicker();
      return false;
    }
    return activateProject(candidate);
  }

  function scheduleLayoutSave() {
    if (!layoutReady || !activeProject.value) return;
    window.clearTimeout(layoutTimer);
    layoutTimer = window.setTimeout(() => {
      void persistLayout();
    }, 500);
  }

  async function persistLayout() {
    const project = activeProject.value;
    if (!project) return;
    const raw = serializeWorkspaceLayout({
      layout: deps.layout.layoutRoot.value,
      activePaneId: deps.layout.activePaneId.value,
      leftOpen: deps.shell.leftOpen.value,
      leftWidth: deps.shell.leftWidth.value,
      leftTab: deps.shell.leftTab.value,
    });
    if (raw === lastSavedLayout) return;
    try {
      await api.saveProjectLayout(project.id, raw);
      if (activeProject.value?.id === project.id) lastSavedLayout = raw;
      project.layout_json = raw;
    } catch {
      // saving layout is best-effort; the next change retries
    }
  }

  const filteredProjects = computed(() => {
    const query = pickerFilter.value.trim().toLowerCase();
    if (!query) return projects.value;
    return projects.value.filter(
      (project) =>
        project.name.toLowerCase().includes(query) || project.root_path.toLowerCase().includes(query),
    );
  });

  async function refreshProjects() {
    try {
      projects.value = (await api.listProjects()).projects;
    } catch {
      // keep the last known list; the picker still works offline
    }
  }

  function openProjectPicker() {
    pickerOpen.value = true;
    pickerFilter.value = '';
    pickerIndex.value = 0;
    pickerPath.value = '';
    void refreshProjects();
    if (!fsPath.value) browseDirs('').catch(() => {});
  }

  function closeProjectPicker() {
    if (!activeProject.value) return;
    pickerOpen.value = false;
    pickerError.value = '';
  }

  async function chooseProject(project: Project) {
    if (!project.exists) {
      pickerError.value = t('folderUnavailable') + ' ' + project.root_path;
      return;
    }
    try {
      await activateProject(project);
    } catch (err) {
      pickerError.value = errorMessage(err);
    }
  }

  async function openProjectPath(raw: string) {
    const path = raw.trim();
    if (!path) return;
    pickerBusy.value = true;
    pickerError.value = '';
    try {
      const project = await api.openProject(path);
      projects.value = (await api.listProjects()).projects;
      await activateProject(project);
    } catch (err) {
      pickerError.value = errorMessage(err);
    } finally {
      pickerBusy.value = false;
    }
  }

  async function forgetProject(project: Project) {
    try {
      await api.deleteProject(project.id);
      projects.value = projects.value.filter((item) => item.id !== project.id);
      if (activeProject.value?.id === project.id) {
        activeProject.value = null;
        setProjectInUrl('');
        deps.sessions.setSessions([]);
        deps.files.resetCaches();
        deps.git.reset();
        openProjectPicker();
      }
    } catch (err) {
      pickerError.value = errorMessage(err);
    }
  }

  async function browseDirs(path: string) {
    fsLoading.value = true;
    fsError.value = '';
    try {
      const res = await api.fsDirs(path);
      fsPath.value = res.path;
      fsParent.value = res.parent;
      fsDirs.value = res.dirs;
    } catch (err) {
      fsError.value = errorMessage(err);
    } finally {
      fsLoading.value = false;
    }
  }

  function onPickerKey(event: KeyboardEvent) {
    if (event.key === 'Escape') {
      event.preventDefault();
      closeProjectPicker();
      return;
    }
    if (event.key === 'ArrowDown') {
      event.preventDefault();
      pickerIndex.value = Math.min(pickerIndex.value + 1, Math.max(filteredProjects.value.length - 1, 0));
      return;
    }
    if (event.key === 'ArrowUp') {
      event.preventDefault();
      pickerIndex.value = Math.max(pickerIndex.value - 1, 0);
      return;
    }
    if (event.key === 'Enter') {
      event.preventDefault();
      const project = filteredProjects.value[pickerIndex.value] || filteredProjects.value[0];
      if (project) void chooseProject(project);
    }
  }

  function dispose() {
    window.clearTimeout(layoutTimer);
  }

  return {
    projects,
    activeProject,
    pickerOpen,
    pickerFilter,
    pickerIndex,
    pickerError,
    pickerPath,
    pickerBusy,
    fsPath,
    fsParent,
    fsDirs,
    fsLoading,
    fsError,
    filteredProjects,
    activateProject,
    restoreProject,
    scheduleLayoutSave,
    persistLayout,
    refreshProjects,
    openProjectPicker,
    closeProjectPicker,
    chooseProject,
    openProjectPath,
    forgetProject,
    browseDirs,
    onPickerKey,
    refreshWorkspaceData,
    loadSessionsForLayout,
    loadWorkspaceTabsForLayout,
    dispose,
  };
}
