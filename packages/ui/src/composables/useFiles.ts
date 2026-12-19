import { t } from '../i18n/index.ts';
import { computed, ref, shallowRef } from 'vue';
import { api } from '../api';
import { loadWorkspaceFiles } from '../composerResources';
import { errorMessage } from '../lib/errors';
import { codeTabItem, type TabItem } from '../layout';
import { resolveFileCitationPath } from '../markdown';
import { loadTreeIcons, treeIconUrl, type PreparedManifest } from '../treeIcons';
import type { DiffComment, DiffFile, DiffJumpRequest, DiffViewState, FileView, GitCommitDiffResponse, TreeNode } from '../types';

export type TreeViewRow =
  | { type: 'node'; node: TreeNode; depth: number; key: string; icon: string; caret: string; expanded: boolean }
  | { type: 'loading' | 'empty' | 'error'; depth: number; dirPath: string; message?: string; key: string };

export interface FilesDeps {
  showNotice(text: string): void;
  openProjectPicker(): void;
  openTab(tab: TabItem): void;
  hasTab?(tabId: string): boolean;
  activeProjectId(): string;
  activeProjectRoot(): string;
  sendMessage(sessionId: string, text: string): Promise<boolean>;
}

const EXPAND_ALL_LIMIT = 2000;

/** File tree, code viewer data and git diff data for the active project. */
export function useFiles(deps: FilesDeps) {
  const treeChildren = shallowRef<Record<string, TreeNode[]>>({});
  const treeLoading = ref<Record<string, boolean>>({});
  const treeError = ref<Record<string, string>>({});
  const expandedDirs = shallowRef<Set<string>>(new Set());
  const treeStatus = ref('');
  const ctxMenu = shallowRef<{
    x: number;
    y: number;
    target: { kind: 'panel' | 'dir' | 'file'; path: string } | null;
  } | null>(null);
  const iconManifest = shallowRef<PreparedManifest | null>(null);
  const iconCache = new Map<string, string>();
  let iconsRequested = false;

  const fileViews = shallowRef<Record<string, FileView>>({});
  const fileLoading = ref<Record<string, boolean>>({});
  const fileErrors = ref<Record<string, string>>({});
  const diffFiles = shallowRef<Record<string, DiffFile[]>>({});
  const diffLoading = ref<Record<string, boolean>>({});
  const diffErrors = ref<Record<string, string>>({});
  const diffTruncated = ref<Record<string, boolean>>({});
  const fullDiffFiles = shallowRef<DiffFile[]>([]);
  const fullDiffLoading = ref(false);
  const fullDiffError = ref('');
  const fullDiffTruncated = ref(false);
  const commitDiffs = shallowRef<Record<string, GitCommitDiffResponse>>({});
  const commitDiffLoading = ref<Record<string, boolean>>({});
  const commitDiffErrors = ref<Record<string, string>>({});
  const diffViewStates = ref<Record<string, DiffViewState>>({});
  const diffJumpRequest = shallowRef<DiffJumpRequest | null>(null);
  let jumpSeq = 0;
  const diffComments = ref<DiffComment[]>([]);

  function getDiffViewState(tabId: string): DiffViewState {
    return (
      diffViewStates.value[tabId] || {
        collapsedFiles: {},
        viewedFiles: {},
        scrollTop: 0,
        scopeFilter: 'all',
      }
    );
  }

  function updateDiffViewState(tabId: string, patch: Partial<DiffViewState>) {
    const prev = getDiffViewState(tabId);
    diffViewStates.value = {
      ...diffViewStates.value,
      [tabId]: {
        collapsedFiles: patch.collapsedFiles !== undefined ? patch.collapsedFiles : prev.collapsedFiles,
        viewedFiles: patch.viewedFiles !== undefined ? patch.viewedFiles : prev.viewedFiles,
        scrollTop: patch.scrollTop !== undefined ? patch.scrollTop : prev.scrollTop,
        scopeFilter: patch.scopeFilter !== undefined ? patch.scopeFilter : prev.scopeFilter,
      },
    };
  }

  function migrateScopeRecord(
    prevMap: Record<string, boolean>,
    prefix: string,
    targetPrefix: string,
    path?: string,
  ): { nextMap: Record<string, boolean>; changed: boolean } {
    let changed = false;
    const nextMap: Record<string, boolean> = { ...prevMap };
    if (path !== undefined) {
      const dirPrefix = prefix + path + '/';
      for (const [key, val] of Object.entries(prevMap)) {
        if (key !== prefix + path && !key.startsWith(dirPrefix)) continue;
        const rel = key.slice(prefix.length);
        const toKey = targetPrefix + rel;
        if (val && !nextMap[toKey]) {
          nextMap[toKey] = true;
          changed = true;
        } else if (!val && nextMap[toKey]) {
          delete nextMap[toKey];
          changed = true;
        }
      }
      const fromKey = prefix + path;
      const toKey = targetPrefix + path;
      if (!prevMap[fromKey] && nextMap[toKey]) {
        delete nextMap[toKey];
        changed = true;
      }
    } else {
      for (const [key, val] of Object.entries(prevMap)) {
        if (!key.startsWith(prefix)) continue;
        const rel = key.slice(prefix.length);
        const toKey = targetPrefix + rel;
        if (val && !nextMap[toKey]) {
          nextMap[toKey] = true;
          changed = true;
        } else if (!val && nextMap[toKey]) {
          delete nextMap[toKey];
          changed = true;
        }
      }
    }
    return { nextMap, changed };
  }

  function migrateDiffCollapsedScope(fromScope: string, toScope: string, path?: string) {
    const prefix = fromScope + ':';
    const targetPrefix = toScope + ':';
    let changed = false;
    const nextStates: Record<string, DiffViewState> = {};
    for (const [tabId, state] of Object.entries(diffViewStates.value)) {
      const collapsed = migrateScopeRecord(state.collapsedFiles, prefix, targetPrefix, path);
      const viewed = migrateScopeRecord(state.viewedFiles, prefix, targetPrefix, path);
      if (collapsed.changed || viewed.changed) {
        changed = true;
        nextStates[tabId] = {
          ...state,
          collapsedFiles: collapsed.nextMap,
          viewedFiles: viewed.nextMap,
        };
      } else {
        nextStates[tabId] = state;
      }
    }
    if (changed) {
      diffViewStates.value = nextStates;
    }
  }

  function ensureTreeIcons() {
    if (iconsRequested) return;
    iconsRequested = true;
    loadTreeIcons().then((manifest) => {
      if (!manifest) return;
      iconCache.clear();
      iconManifest.value = manifest;
    });
  }

  function treeIcon(node: TreeNode): string {
    const expanded = node.kind === 'dir' && expandedDirs.value.has(node.path);
    const key = node.kind + '|' + node.name + '|' + (expanded ? '1' : '0');
    let url = iconCache.get(key);
    if (url === undefined) {
      url = treeIconUrl(node, expanded, iconManifest.value);
      iconCache.set(key, url);
    }
    return url;
  }

  async function loadTreeDir(dirPath = '', force = false, opts: { silent?: boolean } = {}) {
    const key = dirPath || '';
    if (!force && (treeChildren.value[key] || treeLoading.value[key])) return;
    const showLoading = !(opts.silent && Array.isArray(treeChildren.value[key]));
    if (showLoading) {
      treeLoading.value = { ...treeLoading.value, [key]: true };
    }
    const nextErrors = { ...treeError.value };
    delete nextErrors[key];
    treeError.value = nextErrors;
    try {
      const res = await api.workspaceTree(key, deps.activeProjectId());
      treeChildren.value = { ...treeChildren.value, [key]: res.nodes };
    } catch (err) {
      if (!opts.silent) {
        treeError.value = { ...treeError.value, [key]: errorMessage(err) };
      }
    } finally {
      if (showLoading) {
        const nextLoading = { ...treeLoading.value };
        delete nextLoading[key];
        treeLoading.value = nextLoading;
      }
    }
  }

  function setExpanded(path: string, expanded: boolean) {
    const next = new Set(expandedDirs.value);
    if (expanded) next.add(path);
    else next.delete(path);
    expandedDirs.value = next;
  }

  function toggleDir(node: TreeNode) {
    if (expandedDirs.value.has(node.path)) {
      setExpanded(node.path, false);
    } else {
      setExpanded(node.path, true);
      void loadTreeDir(node.path);
    }
  }

  const treeView = computed<TreeViewRow[]>(() => {
    const rows: TreeViewRow[] = [];
    const walk = (dirKey: string, depth: number) => {
      const cached = treeChildren.value[dirKey];
      if (!Array.isArray(cached)) {
        if (treeLoading.value[dirKey]) {
          rows.push({ type: 'loading', depth, dirPath: dirKey, key: 'loading:' + dirKey });
        } else if (treeError.value[dirKey]) {
          rows.push({
            type: 'error',
            depth,
            dirPath: dirKey,
            message: treeError.value[dirKey],
            key: 'error:' + dirKey,
          });
        }
        return;
      }
      if (cached.length === 0) {
        rows.push({ type: 'empty', depth, dirPath: dirKey, key: 'empty:' + dirKey });
        return;
      }
      for (const node of cached) {
        const expanded = node.kind === 'dir' && expandedDirs.value.has(node.path);
        rows.push({
          type: 'node',
          node,
          depth,
          key: 'node:' + node.path,
          icon: treeIcon(node),
          expanded,
          caret: node.kind === 'dir' ? (expanded ? '▾' : '▸') : node.kind === 'symlink' ? '↝' : '',
        });
        if (expanded) walk(node.path, depth + 1);
      }
    };
    walk('', 0);
    return rows;
  });

  function descendantExpandedDirs(rootPath: string): string[] {
    const out: string[] = [];
    const stack = [rootPath];
    while (stack.length) {
      const dir = stack.pop() as string;
      for (const node of treeChildren.value[dir] || []) {
        if (node.kind !== 'dir') continue;
        if (expandedDirs.value.has(node.path)) out.push(node.path);
        stack.push(node.path);
      }
    }
    return out;
  }

  function collapseAll(rootPath = '') {
    const next = new Set(expandedDirs.value);
    if (!rootPath) next.clear();
    else for (const path of [rootPath, ...descendantExpandedDirs(rootPath)]) next.delete(path);
    expandedDirs.value = next;
    treeStatus.value = '';
  }

  async function expandAll(rootPath = '') {
    treeStatus.value = '';
    if (rootPath) setExpanded(rootPath, true);
    if (!Array.isArray(treeChildren.value[rootPath])) {
      await loadTreeDir(rootPath);
      if (treeError.value[rootPath]) {
        treeStatus.value = t('accessError') + ' ' + treeError.value[rootPath];
        return;
      }
    }
    let loaded = (treeChildren.value[rootPath] || []).length;
    const queue: string[] = [rootPath];
    while (queue.length) {
      const dir = queue.shift() as string;
      for (const node of treeChildren.value[dir] || []) {
        if (node.kind !== 'dir' || expandedDirs.value.has(node.path)) continue;
        if (node.ignored) continue; // .git / gitignored are only expanded manually
        if (loaded >= EXPAND_ALL_LIMIT) {
          treeStatus.value = `${t('treeLimit')} ${loaded} ${t('nodeLimit')} ${EXPAND_ALL_LIMIT})`;
          return;
        }
        setExpanded(node.path, true);
        await loadTreeDir(node.path);
        if (treeError.value[node.path]) continue;
        loaded += (treeChildren.value[node.path] || []).length;
        queue.push(node.path);
      }
    }
  }

  function openTreeMenu(
    e: MouseEvent,
    target: { kind: 'panel' | 'dir' | 'file'; path: string } | null,
  ) {
    e.preventDefault();
    e.stopPropagation();
    const x = Math.min(e.clientX, window.innerWidth - 170);
    const y = Math.min(e.clientY, window.innerHeight - 90);
    ctxMenu.value = { x, y, target };
  }

  function closeTreeMenu() {
    ctxMenu.value = null;
  }

  async function copyTreePath(path: string) {
    try {
      await navigator.clipboard.writeText(path);
      treeStatus.value = t('copied') + ' ' + path;
    } catch {
      treeStatus.value = path;
    }
  }

  function requireProject(action: string): string | null {
    const projectId = deps.activeProjectId();
    if (!projectId) {
      deps.showNotice(`${t('openProjectTo')} ${action}.`);
      deps.openProjectPicker();
      return null;
    }
    return projectId;
  }

  async function fetchCode(projectId: string, path: string, opts: { silent?: boolean } = {}) {
    const showLoading = !(opts.silent && Boolean(fileViews.value[path]));
    if (showLoading) {
      fileLoading.value = { ...fileLoading.value, [path]: true };
    }
    fileErrors.value = { ...fileErrors.value, [path]: '' };
    try {
      const res = await api.projectFile(projectId, path);
      if (deps.activeProjectId() !== projectId) return;
      fileViews.value = { ...fileViews.value, [path]: res };
    } catch (err) {
      if (!opts.silent) {
        fileErrors.value = { ...fileErrors.value, [path]: errorMessage(err) };
      }
    } finally {
      if (showLoading) {
        const next = { ...fileLoading.value };
        delete next[path];
        fileLoading.value = next;
      }
    }
  }

  /**
   * The canonical path a file link opens: loose citations (bare names,
   * partial suffixes, absolute paths under the project root) resolve
   * against the cached workspace file list so the tab identity matches
   * tree/palette opens and the changed-file refresh; paths outside the
   * project pass through to the viewer read.
   */
  async function resolveTabPath(projectId: string, path: string): Promise<string> {
    const root = deps.activeProjectRoot();
    const outside = path.startsWith('/') || path.startsWith('~/') || path.startsWith('../') || path === '..';
    if (outside && !root) return path;
    if (outside) return resolveFileCitationPath(path, [], root);
    try {
      const files = await loadWorkspaceFiles(projectId);
      return resolveFileCitationPath(path, files, root);
    } catch {
      return resolveFileCitationPath(path, [], root);
    }
  }

  async function openCodeTab(path: string, line?: number) {
    const projectId = requireProject(t('viewFiles'));
    if (!projectId) return;
    const resolved = await resolveTabPath(projectId, path);
    deps.openTab(codeTabItem(resolved, line));
    await fetchCode(projectId, resolved);
  }

  async function loadDiff(projectId: string, scope: string, path: string, opts: { silent?: boolean } = {}) {
    const key = scope + ':' + path;
    const showLoading = !(opts.silent && Boolean(diffFiles.value[key]));
    if (showLoading) {
      diffLoading.value = { ...diffLoading.value, [key]: true };
    }
    diffErrors.value = { ...diffErrors.value, [key]: '' };
    try {
      const res = await api.projectGitDiff(projectId, scope, path);
      if (deps.activeProjectId() !== projectId) return;
      diffFiles.value = { ...diffFiles.value, [key]: res.files };
      diffTruncated.value = { ...diffTruncated.value, [key]: res.truncated };
    } catch (err) {
      if (!opts.silent) {
        diffErrors.value = { ...diffErrors.value, [key]: errorMessage(err) };
      }
    } finally {
      if (showLoading) {
        const next = { ...diffLoading.value };
        delete next[key];
        diffLoading.value = next;
      }
    }
  }

  async function openDiffTab(path: string, scope = 'unstaged') {
    const projectId = requireProject(t('viewDiff'));
    if (!projectId) return;
    const label = scope === 'staged' ? 'Staged' : 'Diff';
    deps.openTab({
      id: 'diff:' + scope + ':' + path,
      kind: 'diff',
      title: label + ' · ' + (path.split('/').pop() || path),
      filePath: path,
      scope,
    });
    await loadDiff(projectId, scope, path);
  }

  async function loadFullDiff(opts: { silent?: boolean } = {}) {
    const projectId = deps.activeProjectId();
    if (!projectId) return;
    const showLoading = !(opts.silent && fullDiffFiles.value.length > 0);
    if (showLoading) {
      fullDiffLoading.value = true;
    }
    fullDiffError.value = '';
    try {
      const res = await api.projectGitDiff(projectId, 'all');
      if (deps.activeProjectId() !== projectId) return;
      fullDiffFiles.value = res.files;
      fullDiffTruncated.value = res.truncated;
    } catch (err) {
      if (!opts.silent) {
        fullDiffError.value = errorMessage(err);
      }
    } finally {
      if (showLoading) {
        fullDiffLoading.value = false;
      }
    }
  }

  async function openFullDiffTab() {
    if (!requireProject(t('viewDiff'))) return;
    deps.openTab({ id: 'full-diff', kind: 'full-diff', title: 'Full Diff' });
    await loadFullDiff({ silent: fullDiffFiles.value.length > 0 });
  }

  async function openOrJumpToDiff(path: string, scope = 'unstaged') {
    if (deps.hasTab?.('full-diff')) {
      const state = getDiffViewState('full-diff');
      if (state.scopeFilter !== 'all' && state.scopeFilter !== scope) {
        updateDiffViewState('full-diff', { scopeFilter: 'all' });
      }
      deps.openTab({ id: 'full-diff', kind: 'full-diff', title: 'Full Diff' });
      diffJumpRequest.value = { path, scope, seq: ++jumpSeq };
      if (fullDiffFiles.value.length === 0) {
        await loadFullDiff();
      }
      return;
    }
    await openDiffTab(path, scope);
  }

  async function loadCommitDiff(projectId: string, sha: string, opts: { silent?: boolean } = {}) {
    const showLoading = !(opts.silent && Boolean(commitDiffs.value[sha]));
    if (showLoading) {
      commitDiffLoading.value = { ...commitDiffLoading.value, [sha]: true };
    }
    commitDiffErrors.value = { ...commitDiffErrors.value, [sha]: '' };
    try {
      const res = await api.projectGitCommitDiff(projectId, sha);
      if (deps.activeProjectId() !== projectId) return;
      commitDiffs.value = { ...commitDiffs.value, [sha]: res };
    } catch (err) {
      if (!opts.silent) {
        commitDiffErrors.value = { ...commitDiffErrors.value, [sha]: errorMessage(err) };
      }
    } finally {
      if (showLoading) {
        const next = { ...commitDiffLoading.value };
        delete next[sha];
        commitDiffLoading.value = next;
      }
    }
  }

  async function openCommitDiffTab(commit: { sha: string; short_sha?: string; subject?: string }) {
    const projectId = requireProject(t('viewDiff'));
    if (!projectId) return;
    const short = commit.short_sha || commit.sha.slice(0, 7);
    const title = commit.subject ? `${short} · ${commit.subject}` : short;
    deps.openTab({
      id: 'commit-diff:' + commit.sha,
      kind: 'commit-diff',
      title,
      commitSha: commit.sha,
    });
    await loadCommitDiff(projectId, commit.sha, { silent: Boolean(commitDiffs.value[commit.sha]) });
  }

  function saveDiffComment(comment: DiffComment) {
    diffComments.value = [...diffComments.value.filter((item) => item.id !== comment.id), comment];
  }

  function updateDiffComment(id: string, text: string) {
    diffComments.value = diffComments.value.map((item) => (item.id === id ? { ...item, text } : item));
  }

  function deleteDiffComment(id: string) {
    diffComments.value = diffComments.value.filter((item) => item.id !== id);
  }

  async function sendDiffComments(payload: { sessionId: string; text: string; commentIds: string[] }) {
    const sent = await deps.sendMessage(payload.sessionId, payload.text);
    if (!sent) return;
    diffComments.value = diffComments.value.filter((comment) => !payload.commentIds.includes(comment.id));
    deps.showNotice(t('diffCommentsSentToChat'));
  }

  function resetCaches() {
    treeChildren.value = {};
    treeLoading.value = {};
    treeError.value = {};
    expandedDirs.value = new Set();
    treeStatus.value = '';
    fileViews.value = {};
    fileLoading.value = {};
    fileErrors.value = {};
    diffFiles.value = {};
    diffLoading.value = {};
    diffErrors.value = {};
    diffTruncated.value = {};
    fullDiffFiles.value = [];
    fullDiffError.value = '';
    fullDiffTruncated.value = false;
    commitDiffs.value = {};
    commitDiffLoading.value = {};
    commitDiffErrors.value = {};
    diffViewStates.value = {};
    diffJumpRequest.value = null;
    diffComments.value = [];
  }

  return {
    treeChildren,
    treeLoading,
    treeError,
    expandedDirs,
    treeStatus,
    ctxMenu,
    treeView,
    fileViews,
    fileLoading,
    fileErrors,
    diffFiles,
    diffLoading,
    diffErrors,
    diffTruncated,
    fullDiffFiles,
    fullDiffLoading,
    fullDiffError,
    fullDiffTruncated,
    commitDiffs,
    commitDiffLoading,
    commitDiffErrors,
    diffViewStates,
    diffJumpRequest,
    getDiffViewState,
    updateDiffViewState,
    migrateDiffCollapsedScope,
    diffComments,
    ensureTreeIcons,
    treeIcon,
    loadTreeDir,
    toggleDir,
    collapseAll,
    expandAll,
    openTreeMenu,
    closeTreeMenu,
    copyTreePath,
    openCodeTab,
    fetchCode,
    loadDiff,
    openDiffTab,
    openOrJumpToDiff,
    loadFullDiff,
    openFullDiffTab,
    loadCommitDiff,
    openCommitDiffTab,
    saveDiffComment,
    updateDiffComment,
    deleteDiffComment,
    sendDiffComments,
    resetCaches,
  };
}
