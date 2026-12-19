import { t } from '../i18n/index.ts';
import { computed, ref, shallowRef } from 'vue';
import { api } from '../api';
import { errorMessage } from '../lib/errors';
import type { GitCommit, GitStatus, Project } from '../types';

export interface GitDeps {
  showNotice(text: string): void;
  activeProject(): Project | null;
  refreshWorkspaceData(): Promise<void>;
  refreshOpenDiffs?(): void;
  onScopeChanged?(fromScope: 'staged' | 'unstaged', toScope: 'staged' | 'unstaged', path?: string): void;
  activeSessionId?(): string;
}

const COMMITS_PAGE_SIZE = 30;

/** Index/working-tree status, branches, commits and git actions for the active project. */
export function useGit(deps: GitDeps) {
  const gitStatus = shallowRef<GitStatus | null>(null);
  const isGitRepo = ref(true);
  const gitCommitMessage = ref('');
  const generatingCommitMessage = ref(false);
  const gitError = ref('');
  const gitBusy = ref(false);
  const gitHead = ref('');
  const gitBranch = ref('');
  const gitAhead = ref(0);
  const gitBehind = ref(0);

  const gitBranches = shallowRef<string[]>([]);
  const gitBranchesLoading = ref(false);
  const gitBranchesError = ref('');

  const gitCommits = shallowRef<GitCommit[]>([]);
  const gitCommitsHasMore = ref(false);
  const gitCommitsLoading = ref(false);
  const gitCommitsError = ref('');

  const stagedFiles = computed(() => gitStatus.value?.staged || []);
  const unstagedFiles = computed(() => gitStatus.value?.unstaged || []);
  const gitChangeCount = computed(() => stagedFiles.value.length + unstagedFiles.value.length);
  const canCommit = computed(
    () => stagedFiles.value.length > 0 && gitCommitMessage.value.trim().length > 0 && !gitBusy.value,
  );

  function applyStatusMeta(res: {
    head: string;
    branch?: string;
    ahead?: number;
    behind?: number;
    staged: GitStatus['staged'];
    unstaged: GitStatus['unstaged'];
  }) {
    const branch = res.branch ?? gitBranch.value;
    const ahead = res.ahead ?? gitAhead.value;
    const behind = res.behind ?? gitBehind.value;
    gitStatus.value = {
      root: gitStatus.value?.root || deps.activeProject()?.root_path || '',
      is_git: true,
      head: res.head,
      branch,
      ahead,
      behind,
      staged: res.staged,
      unstaged: res.unstaged,
    };
    gitHead.value = res.head;
    gitBranch.value = branch;
    gitAhead.value = ahead;
    gitBehind.value = behind;
  }

  async function refreshGitStatus(opts: { silent?: boolean } = {}) {
    if (opts.silent && gitBusy.value) return;
    const project = deps.activeProject();
    if (!project) {
      gitStatus.value = null;
      isGitRepo.value = true;
      return;
    }
    try {
      const res = await api.projectGitStatus(project.id);
      if (deps.activeProject()?.id !== project.id) return;
      gitStatus.value = res;
      gitHead.value = res.head;
      gitBranch.value = res.branch || '';
      gitAhead.value = res.ahead || 0;
      gitBehind.value = res.behind || 0;
      isGitRepo.value = res.is_git;
      gitError.value = '';
    } catch (err) {
      if (opts.silent) return;
      gitStatus.value = null;
      isGitRepo.value = false;
      deps.showNotice(t('gitError') + ' ' + errorMessage(err));
    }
  }

  async function refreshBranches(opts: { silent?: boolean } = {}) {
    const project = deps.activeProject();
    if (!project || !isGitRepo.value) {
      gitBranches.value = [];
      return;
    }
    if (!opts.silent) gitBranchesLoading.value = true;
    gitBranchesError.value = '';
    try {
      const res = await api.projectGitBranches(project.id);
      if (deps.activeProject()?.id !== project.id) return;
      gitBranches.value = res.branches || [];
      if (res.current) gitBranch.value = res.current;
    } catch (err) {
      if (!opts.silent) {
        gitBranchesError.value = errorMessage(err);
      }
    } finally {
      if (!opts.silent) gitBranchesLoading.value = false;
    }
  }

  async function checkoutBranch(branch: string, create = false): Promise<boolean> {
    const project = deps.activeProject();
    const trimmed = branch.trim();
    if (!project || !trimmed || gitBusy.value) return false;
    gitBusy.value = true;
    gitError.value = '';
    gitBranchesError.value = '';
    try {
      const res = await api.projectGitCheckout(project.id, trimmed, create);
      if (deps.activeProject()?.id !== project.id) return false;
      gitBranches.value = res.branches || [];
      gitBranch.value = res.current || trimmed;
      await deps.refreshWorkspaceData();
      void refreshCommits({ silent: true });
      deps.refreshOpenDiffs?.();
      deps.showNotice((create ? t('branchCreated') : t('switchedToBranch')) + ' ' + trimmed);
      return true;
    } catch (err) {
      const msg = errorMessage(err);
      gitBranchesError.value = msg;
      gitError.value = msg;
      return false;
    } finally {
      gitBusy.value = false;
    }
  }

  async function deleteBranch(branch: string, force = false): Promise<boolean> {
    const project = deps.activeProject();
    const trimmed = branch.trim();
    if (!project || !trimmed || gitBusy.value) return false;
    gitBusy.value = true;
    gitBranchesError.value = '';
    try {
      const res = await api.projectGitDeleteBranch(project.id, trimmed, force);
      if (deps.activeProject()?.id !== project.id) return false;
      gitBranches.value = res.branches || [];
      if (res.current) gitBranch.value = res.current;
      deps.showNotice(t('branchDeleted') + ' ' + trimmed);
      return true;
    } catch (err) {
      gitBranchesError.value = errorMessage(err);
      return false;
    } finally {
      gitBusy.value = false;
    }
  }

  async function refreshCommits(opts: { silent?: boolean } = {}) {
    const project = deps.activeProject();
    if (!project || !isGitRepo.value) {
      gitCommits.value = [];
      gitCommitsHasMore.value = false;
      return;
    }
    if (!opts.silent) gitCommitsLoading.value = true;
    gitCommitsError.value = '';
    try {
      const res = await api.projectGitCommits(project.id, COMMITS_PAGE_SIZE, 0);
      if (deps.activeProject()?.id !== project.id) return;
      gitCommits.value = res.commits || [];
      gitCommitsHasMore.value = Boolean(res.has_more);
    } catch (err) {
      if (!opts.silent) {
        gitCommitsError.value = errorMessage(err);
      }
    } finally {
      if (!opts.silent) gitCommitsLoading.value = false;
    }
  }

  async function loadMoreCommits() {
    const project = deps.activeProject();
    if (!project || gitCommitsLoading.value || !gitCommitsHasMore.value) return;
    gitCommitsLoading.value = true;
    gitCommitsError.value = '';
    try {
      const res = await api.projectGitCommits(project.id, COMMITS_PAGE_SIZE, gitCommits.value.length);
      if (deps.activeProject()?.id !== project.id) return;
      gitCommits.value = [...gitCommits.value, ...(res.commits || [])];
      gitCommitsHasMore.value = Boolean(res.has_more);
    } catch (err) {
      gitCommitsError.value = errorMessage(err);
    } finally {
      gitCommitsLoading.value = false;
    }
  }

  async function stageFile(path: string) {
    const project = deps.activeProject();
    if (!project || gitBusy.value) return;
    gitBusy.value = true;
    gitError.value = '';
    deps.onScopeChanged?.('unstaged', 'staged', path);
    try {
      const res = await api.projectStage(project.id, path);
      applyStatusMeta(res);
      deps.refreshOpenDiffs?.();
    } catch (err) {
      gitError.value = errorMessage(err);
    } finally {
      gitBusy.value = false;
    }
  }

  async function unstageFile(path: string) {
    const project = deps.activeProject();
    if (!project || gitBusy.value) return;
    gitBusy.value = true;
    gitError.value = '';
    deps.onScopeChanged?.('staged', 'unstaged', path);
    try {
      const res = await api.projectUnstage(project.id, path);
      applyStatusMeta(res);
      deps.refreshOpenDiffs?.();
    } catch (err) {
      gitError.value = errorMessage(err);
    } finally {
      gitBusy.value = false;
    }
  }

  async function stageAllFiles() {
    const project = deps.activeProject();
    if (!project || gitBusy.value) return;
    gitBusy.value = true;
    gitError.value = '';
    deps.onScopeChanged?.('unstaged', 'staged');
    try {
      const res = await api.projectStageAll(project.id);
      applyStatusMeta(res);
      deps.refreshOpenDiffs?.();
    } catch (err) {
      gitError.value = errorMessage(err);
    } finally {
      gitBusy.value = false;
    }
  }

  async function unstageAllFiles() {
    const project = deps.activeProject();
    if (!project || gitBusy.value) return;
    gitBusy.value = true;
    gitError.value = '';
    deps.onScopeChanged?.('staged', 'unstaged');
    try {
      const res = await api.projectUnstageAll(project.id);
      applyStatusMeta(res);
      deps.refreshOpenDiffs?.();
    } catch (err) {
      gitError.value = errorMessage(err);
    } finally {
      gitBusy.value = false;
    }
  }

  async function discardFile(path: string) {
    const project = deps.activeProject();
    if (!project || gitBusy.value) return;
    gitBusy.value = true;
    gitError.value = '';
    try {
      const res = await api.projectDiscard(project.id, path);
      applyStatusMeta(res);
      deps.refreshOpenDiffs?.();
    } catch (err) {
      gitError.value = errorMessage(err);
    } finally {
      gitBusy.value = false;
    }
  }

  async function generateCommitMessage() {
    const project = deps.activeProject();
    if (!project || stagedFiles.value.length === 0 || generatingCommitMessage.value || gitBusy.value) return;
    generatingCommitMessage.value = true;
    gitError.value = '';
    try {
      const sessionId = deps.activeSessionId?.() || '';
      const res = await api.projectGenerateCommitMessage(project.id, sessionId ? { session_id: sessionId } : {});
      if (deps.activeProject()?.id !== project.id) return;
      if (res.message) {
        gitCommitMessage.value = res.message;
      }
    } catch (err) {
      gitError.value = errorMessage(err);
    } finally {
      generatingCommitMessage.value = false;
    }
  }

  async function commitStaged() {
    const project = deps.activeProject();
    if (!project || !canCommit.value) return;
    gitBusy.value = true;
    gitError.value = '';
    const message = gitCommitMessage.value;
    try {
      await api.projectCommit(project.id, message);
      gitCommitMessage.value = '';
      await deps.refreshWorkspaceData();
      if (gitCommits.value.length > 0) void refreshCommits({ silent: true });
      deps.showNotice(t('commitCreated'));
    } catch (err) {
      // Keep the message so a failed hook never costs the typed text.
      gitCommitMessage.value = message;
      gitError.value = errorMessage(err);
    } finally {
      gitBusy.value = false;
    }
  }

  function reset() {
    gitStatus.value = null;
    isGitRepo.value = true;
    gitError.value = '';
    gitCommitMessage.value = '';
    generatingCommitMessage.value = false;
    gitHead.value = '';
    gitBranch.value = '';
    gitAhead.value = 0;
    gitBehind.value = 0;
    gitBranches.value = [];
    gitBranchesLoading.value = false;
    gitBranchesError.value = '';
    gitCommits.value = [];
    gitCommitsHasMore.value = false;
    gitCommitsLoading.value = false;
    gitCommitsError.value = '';
  }

  return {
    gitStatus,
    isGitRepo,
    gitCommitMessage,
    generatingCommitMessage,
    gitError,
    gitBusy,
    gitHead,
    gitBranch,
    gitAhead,
    gitBehind,
    gitBranches,
    gitBranchesLoading,
    gitBranchesError,
    gitCommits,
    gitCommitsHasMore,
    gitCommitsLoading,
    gitCommitsError,
    stagedFiles,
    unstagedFiles,
    gitChangeCount,
    canCommit,
    refreshGitStatus,
    refreshBranches,
    checkoutBranch,
    deleteBranch,
    refreshCommits,
    loadMoreCommits,
    stageFile,
    unstageFile,
    stageAllFiles,
    unstageAllFiles,
    discardFile,
    generateCommitMessage,
    commitStaged,
    reset,
  };
}
