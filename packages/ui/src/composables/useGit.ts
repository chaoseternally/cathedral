import { t } from '../i18n/index.ts';
import { computed, ref, shallowRef } from 'vue';
import { api } from '../api';
import { errorMessage } from '../lib/errors';
import type { GitStatus, Project } from '../types';

export interface GitDeps {
  showNotice(text: string): void;
  activeProject(): Project | null;
  refreshWorkspaceData(): Promise<void>;
}

/** Index/working-tree status and commit actions for the active project. */
export function useGit(deps: GitDeps) {
  const gitStatus = shallowRef<GitStatus | null>(null);
  const isGitRepo = ref(true);
  const gitCommitMessage = ref('');
  const gitError = ref('');
  const gitBusy = ref(false);
  const gitHead = ref('');

  const stagedFiles = computed(() => gitStatus.value?.staged || []);
  const unstagedFiles = computed(() => gitStatus.value?.unstaged || []);
  const gitChangeCount = computed(() => stagedFiles.value.length + unstagedFiles.value.length);
  const canCommit = computed(
    () => stagedFiles.value.length > 0 && gitCommitMessage.value.trim().length > 0 && !gitBusy.value,
  );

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
      isGitRepo.value = res.is_git;
      gitError.value = '';
    } catch (err) {
      if (opts.silent) return;
      gitStatus.value = null;
      isGitRepo.value = false;
      deps.showNotice(t('gitError') + ' ' + errorMessage(err));
    }
  }

  function applyGitAction(head: string, staged: GitStatus['staged'], unstaged: GitStatus['unstaged']) {
    gitStatus.value = {
      root: gitStatus.value?.root || deps.activeProject()?.root_path || '',
      is_git: true,
      head,
      staged,
      unstaged,
    };
    gitHead.value = head;
  }

  async function stageFile(path: string) {
    const project = deps.activeProject();
    if (!project || gitBusy.value) return;
    gitBusy.value = true;
    gitError.value = '';
    try {
      const res = await api.projectStage(project.id, path);
      applyGitAction(res.head, res.staged, res.unstaged);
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
    try {
      const res = await api.projectUnstage(project.id, path);
      applyGitAction(res.head, res.staged, res.unstaged);
    } catch (err) {
      gitError.value = errorMessage(err);
    } finally {
      gitBusy.value = false;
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
    gitHead.value = '';
  }

  return {
    gitStatus,
    isGitRepo,
    gitCommitMessage,
    gitError,
    gitBusy,
    gitHead,
    stagedFiles,
    unstagedFiles,
    gitChangeCount,
    canCommit,
    refreshGitStatus,
    stageFile,
    unstageFile,
    commitStaged,
    reset,
  };
}
