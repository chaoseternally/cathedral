<script setup lang="ts">
import { t } from '../i18n/index.ts';
import { computed, nextTick, onBeforeUnmount, ref, useTemplateRef, watch } from 'vue';
import { useWorkspace } from '../context';
import { useBuiltinEnabled } from '../plugins/context';
import { buildGitFileTree, flattenGitFileTree } from '../lib/gitFileTree';
import { CatButton, CatIcon, CatTextarea } from '../ui';

const workspace = useWorkspace();
/** The whole Git surface belongs to `cathedral-git`; hiding it follows the plugin toggle. */
const gitEnabled = useBuiltinEnabled('cathedral-git');
const {
  activeProject,
  isGitRepo,
  gitChangeCount,
  stagedFiles,
  unstagedFiles,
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
  canCommit,
  openFullDiffTab,
  openOrJumpToDiff,
  openCommitDiffTab,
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
} = workspace;

const BRANCHES_HEIGHT_KEY = 'cathedral.git.branchesHeight';
const COMMITS_HEIGHT_KEY = 'cathedral.git.commitsHeight';
const VIEW_MODE_KEY = 'cathedral.git.viewMode';
const MIN_PANE_HEIGHT = 80;
const MAX_PANE_HEIGHT = 520;

function readSavedViewMode(): 'flat' | 'tree' {
  try {
    return window.localStorage.getItem(VIEW_MODE_KEY) === 'flat' ? 'flat' : 'tree';
  } catch {
    return 'tree';
  }
}

const fileViewMode = ref<'flat' | 'tree'>(readSavedViewMode());
const collapsedStagedDirs = ref<Record<string, boolean>>({});
const collapsedUnstagedDirs = ref<Record<string, boolean>>({});

function statusGlyph(status: string): string {
  if (status === '??') return 'U';
  return status;
}

function statusTone(status: string): string {
  if (status === 'A' || status === '??') return 'is-add';
  if (status === 'D') return 'is-del';
  return 'is-mod';
}

function toggleFileViewMode() {
  const next = fileViewMode.value === 'flat' ? 'tree' : 'flat';
  fileViewMode.value = next;
  try {
    window.localStorage.setItem(VIEW_MODE_KEY, next);
  } catch {
    // ignore storage errors
  }
}

function toggleTreeDir(scope: 'staged' | 'unstaged', dirPath: string) {
  if (scope === 'staged') {
    collapsedStagedDirs.value = {
      ...collapsedStagedDirs.value,
      [dirPath]: !collapsedStagedDirs.value[dirPath],
    };
  } else {
    collapsedUnstagedDirs.value = {
      ...collapsedUnstagedDirs.value,
      [dirPath]: !collapsedUnstagedDirs.value[dirPath],
    };
  }
}

const stagedTreeRows = computed(() =>
  flattenGitFileTree(buildGitFileTree(stagedFiles.value), collapsedStagedDirs.value, 'staged'),
);
const unstagedTreeRows = computed(() =>
  flattenGitFileTree(buildGitFileTree(unstagedFiles.value), collapsedUnstagedDirs.value, 'unstaged'),
);

function readSavedHeight(key: string, fallback: number): number {
  try {
    const raw = Number(window.localStorage.getItem(key));
    if (Number.isFinite(raw) && raw >= MIN_PANE_HEIGHT && raw <= MAX_PANE_HEIGHT) return raw;
  } catch {
    // ignore storage errors
  }
  return fallback;
}

function saveHeight(key: string, value: number) {
  try {
    window.localStorage.setItem(key, String(Math.round(value)));
  } catch {
    // ignore storage errors
  }
}

const rootEl = useTemplateRef<HTMLElement>('rootEl');
const newBranchInput = useTemplateRef<HTMLInputElement>('newBranchInput');

// VS Code-style bottom accordion panes: initially collapsed, resizable via top sash.
const branchesOpen = ref(false);
const commitsOpen = ref(false);
const branchesHeight = ref(readSavedHeight(BRANCHES_HEIGHT_KEY, 180));
const commitsHeight = ref(readSavedHeight(COMMITS_HEIGHT_KEY, 240));

const creatingBranch = ref(false);
const newBranchName = ref('');
const pendingDeleteBranch = ref<string | null>(null);
const pendingDiscardPath = ref<string | null>(null);

type ResizeTarget = 'branches' | 'commits';
let activeResize: {
  target: ResizeTarget;
  startY: number;
  startHeight: number;
} | null = null;

function maxAllowedHeight(): number {
  const containerH = rootEl.value?.clientHeight || 640;
  return Math.max(MIN_PANE_HEIGHT, Math.min(MAX_PANE_HEIGHT, Math.floor(containerH * 0.65)));
}

function startResize(target: ResizeTarget, event: PointerEvent) {
  event.preventDefault();
  activeResize = {
    target,
    startY: event.clientY,
    startHeight: target === 'branches' ? branchesHeight.value : commitsHeight.value,
  };
  window.addEventListener('pointermove', onResizeMove);
  window.addEventListener('pointerup', stopResize);
  window.addEventListener('pointercancel', stopResize);
  document.body.style.cursor = 'ns-resize';
  document.body.style.userSelect = 'none';
}

function onResizeMove(event: PointerEvent) {
  if (!activeResize) return;
  const delta = activeResize.startY - event.clientY;
  const next = Math.max(MIN_PANE_HEIGHT, Math.min(maxAllowedHeight(), activeResize.startHeight + delta));
  if (activeResize.target === 'branches') {
    branchesHeight.value = next;
  } else {
    commitsHeight.value = next;
  }
}

function stopResize() {
  if (!activeResize) return;
  if (activeResize.target === 'branches') {
    saveHeight(BRANCHES_HEIGHT_KEY, branchesHeight.value);
  } else {
    saveHeight(COMMITS_HEIGHT_KEY, commitsHeight.value);
  }
  activeResize = null;
  window.removeEventListener('pointermove', onResizeMove);
  window.removeEventListener('pointerup', stopResize);
  window.removeEventListener('pointercancel', stopResize);
  document.body.style.cursor = '';
  document.body.style.userSelect = '';
}

onBeforeUnmount(() => {
  stopResize();
});

function toggleBranches() {
  branchesOpen.value = !branchesOpen.value;
  if (branchesOpen.value) {
    void refreshBranches({ silent: gitBranches.value.length > 0 });
  }
}

function toggleCommits() {
  commitsOpen.value = !commitsOpen.value;
  if (commitsOpen.value) {
    void refreshCommits({ silent: gitCommits.value.length > 0 });
  }
}

async function openCreateBranch() {
  if (!branchesOpen.value) {
    branchesOpen.value = true;
    void refreshBranches({ silent: gitBranches.value.length > 0 });
  }
  creatingBranch.value = true;
  newBranchName.value = '';
  await nextTick();
  newBranchInput.value?.focus();
}

function cancelCreateBranch() {
  creatingBranch.value = false;
  newBranchName.value = '';
}

async function submitCreateBranch() {
  const name = newBranchName.value.trim();
  if (!name) return;
  const ok = await checkoutBranch(name, true);
  if (ok) {
    creatingBranch.value = false;
    newBranchName.value = '';
  }
}

async function onSelectBranch(name: string) {
  if (name === gitBranch.value || gitBusy.value) return;
  pendingDeleteBranch.value = null;
  await checkoutBranch(name, false);
}

async function confirmDeleteBranch(name: string, force = false) {
  const ok = await deleteBranch(name, force);
  if (ok) pendingDeleteBranch.value = null;
}

async function confirmDiscard(path: string) {
  pendingDiscardPath.value = null;
  await discardFile(path);
}

function refreshAll() {
  void refreshGitStatus();
  if (branchesOpen.value) void refreshBranches();
  if (commitsOpen.value) void refreshCommits();
}

function relativeTime(iso: string): string {
  if (!iso) return '';
  const ts = Date.parse(iso);
  if (Number.isNaN(ts)) return '';
  const diffSec = Math.max(0, Math.floor((Date.now() - ts) / 1000));
  if (diffSec < 60) return `${diffSec}s`;
  const diffMin = Math.floor(diffSec / 60);
  if (diffMin < 60) return `${diffMin}m`;
  const diffHr = Math.floor(diffMin / 60);
  if (diffHr < 24) return `${diffHr}h`;
  const diffDay = Math.floor(diffHr / 24);
  if (diffDay < 30) return `${diffDay}d`;
  const diffMon = Math.floor(diffDay / 30);
  if (diffMon < 12) return `${diffMon}mo`;
  return `${Math.floor(diffMon / 12)}y`;
}

watch(
  () => activeProject.value?.id,
  () => {
    creatingBranch.value = false;
    pendingDeleteBranch.value = null;
    pendingDiscardPath.value = null;
    if (branchesOpen.value) void refreshBranches();
    if (commitsOpen.value) void refreshCommits();
  },
);
</script>

<template>
  <div v-if="gitEnabled && !activeProject" class="git-empty git-empty-pad">
    <strong>{{ t('gitInProject') }}</strong>
    <span class="mono">{{ t('openAProjectFolderToSee') }}</span>
  </div>
  <div v-else-if="gitEnabled && activeProject && !isGitRepo" class="git-empty git-empty-pad">
    <strong>{{ t('repositoryMissing') }}</strong>
    <span class="mono">{{ activeProject.root_path }}</span>
  </div>
  <div v-else-if="gitEnabled" ref="rootEl" class="git-sidebar-root">
    <!-- Top scrollable Changes & Commit section -->
    <div
      class="git-changes-pane"
      :class="{ 'is-compact': !branchesOpen && !commitsOpen && gitChangeCount === 0 && !gitCommitMessage.trim() && !gitError }"
    >
      <div class="git-head-bar">
        <span class="git-branch-pill mono" :title="gitBranch ? `${gitBranch}${gitHead ? ` · ${gitHead}` : ''}` : gitHead">
          <CatIcon name="branch" :size="12" />
          <span class="git-branch-name">{{ gitBranch || (gitHead ? `HEAD · ${gitHead}` : 'HEAD') }}</span>
          <span v-if="gitAhead > 0" class="git-sync-badge" :title="t('commitsAhead')">↑{{ gitAhead }}</span>
          <span v-if="gitBehind > 0" class="git-sync-badge" :title="t('commitsBehind')">↓{{ gitBehind }}</span>
          <span v-if="gitBranch && gitHead" class="git-head-sha">{{ gitHead }}</span>
        </span>
        <div class="git-head-actions">
          <button
            v-if="gitChangeCount > 0"
            type="button"
            class="git-icon-btn"
            :class="{ active: fileViewMode === 'tree' }"
            :title="fileViewMode === 'tree' ? t('gitViewFlat') : t('gitViewTree')"
            :aria-label="fileViewMode === 'tree' ? t('gitViewFlat') : t('gitViewTree')"
            @click="toggleFileViewMode"
          >
            <CatIcon :name="fileViewMode === 'tree' ? 'layers' : 'folder'" :size="12" />
          </button>
          <button
            type="button"
            class="git-icon-btn"
            :disabled="gitBusy"
            :title="t('refresh')"
            :aria-label="t('refresh')"
            @click="refreshAll"
          >
            <CatIcon name="refresh" :size="12" />
          </button>
        </div>
      </div>

      <div v-if="gitChangeCount > 0" class="git-top-action">
        <CatButton variant="ghost" size="sm" block class="git-diff-btn" @click="openFullDiffTab">
          <CatIcon name="git" :size="13" />
          {{ t('fullDiff') }}{{ gitChangeCount }})
        </CatButton>
      </div>

      <div v-if="gitChangeCount === 0 && !gitCommitMessage.trim() && !gitError" class="git-clean-state">
        <CatIcon name="check" :size="12" />
        <span>{{ t('noWorkingTreeChanges') }}</span>
      </div>

      <div v-if="stagedFiles.length" class="git-group">
        <div class="git-group-head">
          <span>{{ t('stagedHeading') }} <span class="mono">{{ stagedFiles.length }}</span></span>
          <button
            type="button"
            class="git-group-btn"
            :disabled="gitBusy"
            :title="t('unstageAllFiles')"
            @click="unstageAllFiles"
          >
            {{ t('unstageAll') }}
          </button>
        </div>
        <template v-if="fileViewMode === 'tree'">
          <template v-for="row in stagedTreeRows" :key="row.key">
            <div v-if="row.kind === 'dir'" class="git-tree-dir-row">
              <span v-if="row.depth > 0" class="git-tree-guides" aria-hidden="true">
                <span v-for="n in row.depth" :key="n" class="git-tree-guide" />
              </span>
              <button
                type="button"
                class="git-tree-dir"
                :class="{ collapsed: row.collapsed }"
                :title="row.path"
                @click="toggleTreeDir('staged', row.path)"
              >
                <CatIcon name="folder" :size="12" class="git-tree-folder-icon" />
                <span class="git-tree-dir-label mono">{{ row.label }}</span>
                <span v-if="row.collapsed" class="git-tree-dir-count mono">{{ row.fileCount }}</span>
              </button>
              <div class="git-row-actions">
                <button
                  type="button"
                  class="git-action git-action-compact"
                  :disabled="gitBusy"
                  :title="t('unstage')"
                  :aria-label="t('unstage')"
                  @click="unstageFile(row.path)"
                >
                  −
                </button>
              </div>
            </div>
            <div v-else class="git-file-row git-tree-file-row">
              <span v-if="row.depth > 0" class="git-tree-guides" aria-hidden="true">
                <span v-for="n in row.depth" :key="n" class="git-tree-guide" />
              </span>
              <button
                type="button"
                class="git-file-main"
                :title="row.change.old_path ? row.change.old_path + ' → ' + row.change.path : row.change.path"
                @click="openOrJumpToDiff(row.change.path, 'staged')"
              >
                <span class="mono git-status-tag" :class="statusTone(row.change.status)">{{ statusGlyph(row.change.status) }}</span>
                <span class="git-file-path mono">{{ row.name }}</span>
              </button>
              <div class="git-row-actions">
                <button
                  type="button"
                  class="git-action git-action-compact"
                  :disabled="gitBusy"
                  :title="t('unstage')"
                  :aria-label="t('unstage')"
                  @click="unstageFile(row.change.path)"
                >
                  −
                </button>
              </div>
            </div>
          </template>
        </template>
        <template v-else>
          <div v-for="change in stagedFiles" :key="'staged:' + change.path + ':' + (change.old_path || '')" class="git-file-row">
            <button
              type="button"
              class="git-file-main"
              :title="change.old_path ? change.old_path + ' → ' + change.path : change.path"
              @click="openOrJumpToDiff(change.path, 'staged')"
            >
              <span class="mono git-status-tag" :class="statusTone(change.status)">{{ statusGlyph(change.status) }}</span>
              <span class="git-file-path mono">{{ change.path }}</span>
              <span v-if="change.old_path" class="git-file-old mono">← {{ change.old_path }}</span>
            </button>
            <div class="git-row-actions">
              <button
                type="button"
                class="git-action git-action-compact"
                :disabled="gitBusy"
                :title="t('unstage')"
                :aria-label="t('unstage')"
                @click="unstageFile(change.path)"
              >
                −
              </button>
            </div>
          </div>
        </template>
      </div>

      <div v-if="unstagedFiles.length" class="git-group">
        <div class="git-group-head">
          <span>{{ t('changesHeading') }} <span class="mono">{{ unstagedFiles.length }}</span></span>
          <button
            type="button"
            class="git-group-btn"
            :disabled="gitBusy"
            :title="t('stageAllFiles')"
            @click="stageAllFiles"
          >
            {{ t('stageAll') }}
          </button>
        </div>
        <template v-if="fileViewMode === 'tree'">
          <template v-for="row in unstagedTreeRows" :key="row.key">
            <div v-if="row.kind === 'dir'" class="git-tree-dir-row">
              <span v-if="row.depth > 0" class="git-tree-guides" aria-hidden="true">
                <span v-for="n in row.depth" :key="n" class="git-tree-guide" />
              </span>
              <button
                type="button"
                class="git-tree-dir"
                :class="{ collapsed: row.collapsed }"
                :title="row.path"
                @click="toggleTreeDir('unstaged', row.path)"
              >
                <CatIcon name="folder" :size="12" class="git-tree-folder-icon" />
                <span class="git-tree-dir-label mono">{{ row.label }}</span>
                <span v-if="row.collapsed" class="git-tree-dir-count mono">{{ row.fileCount }}</span>
              </button>
              <div class="git-row-actions">
                <button
                  type="button"
                  class="git-action git-action-compact"
                  :disabled="gitBusy"
                  :title="t('stage')"
                  :aria-label="t('stage')"
                  @click="stageFile(row.path)"
                >
                  <CatIcon name="plus" :size="11" />
                </button>
              </div>
            </div>
            <div
              v-else
              class="git-file-row git-tree-file-row"
              :class="{ 'has-confirm': pendingDiscardPath === row.change.path }"
            >
              <span v-if="row.depth > 0" class="git-tree-guides" aria-hidden="true">
                <span v-for="n in row.depth" :key="n" class="git-tree-guide" />
              </span>
              <button
                type="button"
                class="git-file-main"
                :title="row.change.old_path ? row.change.old_path + ' → ' + row.change.path : row.change.path"
                @click="openOrJumpToDiff(row.change.path, 'unstaged')"
              >
                <span class="mono git-status-tag" :class="statusTone(row.change.status)">{{ statusGlyph(row.change.status) }}</span>
                <span class="git-file-path mono">{{ row.name }}</span>
              </button>
              <div class="git-row-actions">
                <template v-if="pendingDiscardPath === row.change.path">
                  <button
                    type="button"
                    class="git-action git-action-compact git-action-danger"
                    :disabled="gitBusy"
                    :title="t('confirmDiscard')"
                    @click="confirmDiscard(row.change.path)"
                  >
                    <CatIcon name="check" :size="11" />
                  </button>
                  <button
                    type="button"
                    class="git-action git-action-compact"
                    :title="t('cancel')"
                    @click="pendingDiscardPath = null"
                  >
                    <CatIcon name="close" :size="11" />
                  </button>
                </template>
                <template v-else>
                  <button
                    type="button"
                    class="git-action git-action-compact git-hover-only"
                    :disabled="gitBusy"
                    :title="t('discardChanges')"
                    :aria-label="t('discardChanges')"
                    @click="pendingDiscardPath = row.change.path"
                  >
                    <CatIcon name="trash" :size="11" />
                  </button>
                  <button
                    type="button"
                    class="git-action git-action-compact"
                    :disabled="gitBusy"
                    :title="t('stage')"
                    :aria-label="t('stage')"
                    @click="stageFile(row.change.path)"
                  >
                    <CatIcon name="plus" :size="11" />
                  </button>
                </template>
              </div>
            </div>
          </template>
        </template>
        <template v-else>
          <div
            v-for="change in unstagedFiles"
            :key="'unstaged:' + change.path + ':' + (change.old_path || '')"
            class="git-file-row"
            :class="{ 'has-confirm': pendingDiscardPath === change.path }"
          >
            <button
              type="button"
              class="git-file-main"
              :title="change.old_path ? change.old_path + ' → ' + change.path : change.path"
              @click="openOrJumpToDiff(change.path, 'unstaged')"
            >
              <span class="mono git-status-tag" :class="statusTone(change.status)">{{ statusGlyph(change.status) }}</span>
              <span class="git-file-path mono">{{ change.path }}</span>
              <span v-if="change.old_path" class="git-file-old mono">← {{ change.old_path }}</span>
            </button>
            <div class="git-row-actions">
              <template v-if="pendingDiscardPath === change.path">
                <button
                  type="button"
                  class="git-action git-action-compact git-action-danger"
                  :disabled="gitBusy"
                  :title="t('confirmDiscard')"
                  @click="confirmDiscard(change.path)"
                >
                  <CatIcon name="check" :size="11" />
                </button>
                <button
                  type="button"
                  class="git-action git-action-compact"
                  :title="t('cancel')"
                  @click="pendingDiscardPath = null"
                >
                  <CatIcon name="close" :size="11" />
                </button>
              </template>
              <template v-else>
                <button
                  type="button"
                  class="git-action git-action-compact git-hover-only"
                  :disabled="gitBusy"
                  :title="t('discardChanges')"
                  :aria-label="t('discardChanges')"
                  @click="pendingDiscardPath = change.path"
                >
                  <CatIcon name="trash" :size="11" />
                </button>
                <button
                  type="button"
                  class="git-action git-action-compact"
                  :disabled="gitBusy"
                  :title="t('stage')"
                  :aria-label="t('stage')"
                  @click="stageFile(change.path)"
                >
                  <CatIcon name="plus" :size="11" />
                </button>
              </template>
            </div>
          </div>
        </template>
      </div>

      <div v-if="gitChangeCount > 0 || gitCommitMessage.trim() || gitError" class="commit-box">
        <CatTextarea
          v-model="gitCommitMessage"
          :rows="3"
          :placeholder="t('commitMessageCtrlEnter')"
          @keydown.ctrl.enter.prevent="commitStaged"
        />
        <div class="commit-actions-row">
          <CatButton
            variant="secondary"
            size="sm"
            :disabled="stagedFiles.length === 0 || gitBusy || generatingCommitMessage"
            :loading="generatingCommitMessage"
            :title="t('generateCommitMessage')"
            :aria-label="t('generateCommitMessage')"
            @click="generateCommitMessage"
          >
            <CatIcon name="sparkles" :size="12" />
          </CatButton>
          <CatButton
            :variant="canCommit ? 'primary' : 'secondary'"
            size="sm"
            class="commit-submit-btn"
            :disabled="!canCommit || generatingCommitMessage"
            :loading="gitBusy"
            @click="commitStaged"
          >
            {{ t('commit') }}{{ stagedFiles.length }})
          </CatButton>
        </div>
        <div v-if="gitError" class="git-error mono">{{ gitError }}</div>
      </div>
    </div>

    <!-- Bottom VS Code-style collapsible & resizable Branches pane -->
    <section class="git-accordion-pane">
      <div
        v-if="branchesOpen"
        class="git-pane-sash"
        role="separator"
        aria-orientation="horizontal"
        @pointerdown="startResize('branches', $event)"
      />
      <div class="git-accordion-head">
        <button type="button" class="git-accordion-toggle" @click="toggleBranches">
          <CatIcon :name="branchesOpen ? 'chevron-down' : 'chevron-right'" :size="12" />
          <CatIcon name="branch" :size="12" />
          <span>{{ t('gitBranches') }}</span>
          <span v-if="gitBranches.length" class="git-accordion-count mono">{{ gitBranches.length }}</span>
        </button>
        <div class="git-accordion-actions">
          <button
            type="button"
            class="git-icon-btn"
            :disabled="gitBusy"
            :title="t('newBranch')"
            :aria-label="t('newBranch')"
            @click.stop="openCreateBranch"
          >
            <CatIcon name="plus" :size="12" />
          </button>
          <button
            type="button"
            class="git-icon-btn"
            :disabled="gitBranchesLoading"
            :title="t('refresh')"
            :aria-label="t('refresh')"
            @click.stop="refreshBranches()"
          >
            <CatIcon name="refresh" :size="11" />
          </button>
        </div>
      </div>

      <div v-if="branchesOpen" class="git-accordion-body" :style="{ height: branchesHeight + 'px' }">
        <form v-if="creatingBranch" class="git-new-branch-form" @submit.prevent="submitCreateBranch">
          <input
            ref="newBranchInput"
            v-model="newBranchName"
            type="text"
            class="git-new-branch-input mono"
            :placeholder="t('newBranchPlaceholder')"
            :disabled="gitBusy"
            @keydown.escape.prevent="cancelCreateBranch"
          />
          <button type="submit" class="git-action" :disabled="gitBusy || !newBranchName.trim()" :title="t('create')">
            <CatIcon name="check" :size="11" />
          </button>
          <button type="button" class="git-action" :title="t('cancel')" @click="cancelCreateBranch">
            <CatIcon name="close" :size="11" />
          </button>
        </form>

        <div v-if="gitBranchesError" class="git-error mono git-pane-err">{{ gitBranchesError }}</div>
        <div v-if="gitBranchesLoading && !gitBranches.length" class="git-empty-note">{{ t('loading') }}</div>
        <div v-else-if="!gitBranches.length" class="git-empty-note">{{ t('noBranches') }}</div>
        <div v-else class="git-branch-list">
          <div
            v-for="name in gitBranches"
            :key="name"
            class="git-branch-row"
            :class="{ current: name === gitBranch }"
          >
            <button
              type="button"
              class="git-branch-main mono"
              :disabled="gitBusy"
              :title="name === gitBranch ? t('currentBranch') : `${t('switchToBranch')} ${name}`"
              @click="onSelectBranch(name)"
            >
              <CatIcon v-if="name === gitBranch" name="check" :size="11" class="git-branch-check" />
              <span v-else class="git-branch-spacer" />
              <span class="git-branch-label">{{ name }}</span>
            </button>
            <template v-if="name !== gitBranch">
              <template v-if="pendingDeleteBranch === name">
                <button
                  type="button"
                  class="git-action git-action-danger"
                  :disabled="gitBusy"
                  :title="t('deleteBranch')"
                  @click="confirmDeleteBranch(name, false)"
                >
                  <CatIcon name="check" :size="11" />
                </button>
                <button
                  type="button"
                  class="git-action"
                  :title="t('cancel')"
                  @click="pendingDeleteBranch = null"
                >
                  <CatIcon name="close" :size="11" />
                </button>
              </template>
              <button
                v-else
                type="button"
                class="git-action git-action-subtle git-row-hover-action"
                :disabled="gitBusy"
                :title="t('deleteBranch')"
                :aria-label="t('deleteBranch')"
                @click="pendingDeleteBranch = name"
              >
                <CatIcon name="trash" :size="11" />
              </button>
            </template>
          </div>
        </div>
      </div>
    </section>

    <!-- Bottom VS Code-style collapsible & resizable Commits pane -->
    <section class="git-accordion-pane">
      <div
        v-if="commitsOpen"
        class="git-pane-sash"
        role="separator"
        aria-orientation="horizontal"
        @pointerdown="startResize('commits', $event)"
      />
      <div class="git-accordion-head">
        <button type="button" class="git-accordion-toggle" @click="toggleCommits">
          <CatIcon :name="commitsOpen ? 'chevron-down' : 'chevron-right'" :size="12" />
          <CatIcon name="history" :size="12" />
          <span>{{ t('gitCommits') }}</span>
          <span v-if="gitCommits.length" class="git-accordion-count mono">{{ gitCommits.length }}</span>
        </button>
        <div class="git-accordion-actions">
          <button
            type="button"
            class="git-icon-btn"
            :disabled="gitCommitsLoading"
            :title="t('refresh')"
            :aria-label="t('refresh')"
            @click.stop="refreshCommits()"
          >
            <CatIcon name="refresh" :size="11" />
          </button>
        </div>
      </div>

      <div v-if="commitsOpen" class="git-accordion-body" :style="{ height: commitsHeight + 'px' }">
        <div v-if="gitCommitsError" class="git-error mono git-pane-err">{{ gitCommitsError }}</div>
        <div v-if="gitCommitsLoading && !gitCommits.length" class="git-empty-note">{{ t('loading') }}</div>
        <div v-else-if="!gitCommits.length" class="git-empty-note">{{ t('noCommits') }}</div>
        <div v-else class="git-commit-list">
          <button
            v-for="commit in gitCommits"
            :key="commit.sha"
            type="button"
            class="git-commit-row"
            :title="`${commit.short_sha} — ${commit.subject}\n${commit.author}`"
            @click="openCommitDiffTab(commit)"
          >
            <div class="git-commit-top">
              <span class="git-commit-subject">{{ commit.subject }}</span>
            </div>
            <div class="git-commit-meta mono">
              <span class="git-commit-sha">{{ commit.short_sha }}</span>
              <span class="git-commit-author">{{ commit.author }}</span>
              <span v-if="commit.date" class="git-commit-date">{{ relativeTime(commit.date) }}</span>
            </div>
            <div v-if="commit.refs.length" class="git-commit-refs">
              <span v-for="refName in commit.refs.slice(0, 3)" :key="refName" class="git-commit-ref mono">
                {{ refName }}
              </span>
            </div>
          </button>
          <div v-if="gitCommitsHasMore" class="git-load-more">
            <CatButton variant="ghost" size="xs" block :loading="gitCommitsLoading" @click="loadMoreCommits">
              {{ t('loadMoreCommits') }}
            </CatButton>
          </div>
        </div>
      </div>
    </section>
  </div>
</template>

<style scoped>
.git-empty-pad {
  padding: 10px;
}

.git-sidebar-root {
  flex: 1;
  min-height: 0;
  height: 100%;
  display: flex;
  flex-direction: column;
  overflow: hidden;
}

.git-changes-pane {
  flex: 1 1 0;
  min-height: 80px;
  overflow-y: auto;
  padding: 8px 6px;
  overscroll-behavior: contain;
}

.git-changes-pane.is-compact {
  flex: 0 0 auto;
  min-height: 0;
  padding-bottom: 10px;
}

.git-head-sha {
  flex: none;
  font-size: 10.5px;
  color: var(--text-dim);
  opacity: 0.85;
}

.git-clean-state {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 4px 4px 2px;
  font-size: 11.5px;
  color: var(--text-dim);
}

.git-diff-btn {
  background: var(--bg-hover);
}

.commit-box :deep(.cat-textarea) {
  resize: none;
  border-color: var(--border);
}

.git-head-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  padding: 0 2px 8px;
}

.git-branch-pill {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  min-width: 0;
  font-size: 11.5px;
  color: var(--text);
}

.git-branch-name {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-weight: 600;
}

.git-sync-badge {
  flex: none;
  font-size: 10px;
  color: var(--accent);
  background: var(--bg-hover);
  padding: 0 4px;
  border-radius: 3px;
}

.git-icon-btn {
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 22px;
  padding: 0;
  border: 0;
  border-radius: 4px;
  background: transparent;
  color: var(--text-muted);
  cursor: pointer;
}

.git-icon-btn:hover:not(:disabled) {
  color: var(--text);
  background: var(--bg-hover);
}

.git-head-actions {
  display: inline-flex;
  align-items: center;
  gap: 2px;
}

.git-icon-btn.active {
  color: var(--accent);
  background: var(--bg-hover);
}

.git-tree-guides {
  display: inline-flex;
  align-items: stretch;
  align-self: stretch;
  flex: none;
}

.git-tree-guide {
  width: 11px;
  flex: none;
  position: relative;
}

.git-tree-guide::before {
  content: '';
  position: absolute;
  top: 0;
  bottom: 0;
  left: 5px;
  width: 1px;
  background: color-mix(in srgb, var(--border) 85%, transparent);
}

.git-tree-dir-row {
  display: flex;
  align-items: center;
  height: 24px;
  padding: 0 2px 0 4px;
  gap: 2px;
  border-radius: var(--radius);
}

.git-tree-dir-row:hover {
  background: var(--bg-hover);
}

.git-tree-dir {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: 5px;
  height: 24px;
  border: 0;
  background: transparent;
  color: var(--text);
  padding: 0 3px;
  text-align: left;
  cursor: pointer;
}

.git-tree-dir.collapsed {
  color: var(--text-muted);
}

.git-tree-folder-icon {
  flex: none;
  color: var(--text-muted);
}

.git-tree-dir-label {
  flex: 1;
  min-width: 0;
  font-size: 11.5px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.git-tree-dir-count {
  flex: none;
  font-size: 10px;
  color: var(--text-dim);
  padding: 0 2px;
}

.git-tree-file-row {
  height: 24px;
  padding: 0 2px 0 4px;
  gap: 2px;
  border-radius: var(--radius);
}

.git-tree-file-row:hover {
  background: var(--bg-hover);
}

.git-tree-file-row .git-file-main {
  padding: 2px 3px;
  gap: 5px;
}

.git-tree-file-row .git-file-main:hover {
  background: transparent;
}

.git-status-tag {
  flex: none;
  width: 14px;
  height: 14px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  font-size: 10px;
  font-weight: 600;
  border-radius: var(--ds-radius-xs);
  border: 0;
  line-height: 1;
}

.git-status-tag.is-add {
  color: var(--ds-ok);
  background: var(--ds-ok-soft);
}

.git-status-tag.is-mod {
  color: var(--ds-warn);
  background: var(--ds-warn-soft);
}

.git-status-tag.is-del {
  color: var(--ds-err);
  background: var(--ds-err-soft);
}

.git-row-actions {
  flex: none;
  display: inline-flex;
  align-items: center;
  gap: 2px;
}

.git-action-compact {
  width: 18px;
  height: 18px;
  border-color: transparent;
  color: var(--text-dim);
}

.git-action-compact:hover:not(:disabled) {
  color: var(--text);
  border-color: var(--border);
  background: var(--bg-panel);
}

.git-hover-only {
  display: none;
}

.git-file-row:hover .git-hover-only,
.git-file-row.has-confirm .git-hover-only,
.git-hover-only:focus-visible {
  display: inline-flex;
}

.commit-actions-row {
  display: flex;
  align-items: center;
  gap: 6px;
}

.commit-submit-btn {
  flex: 1;
}

.git-top-action {
  padding: 2px 2px 10px;
}

.git-group-btn {
  border: 0;
  background: transparent;
  padding: 0 4px;
  font-size: 10.5px;
  color: var(--ds-text-dim);
  cursor: pointer;
}

.git-group-btn:hover:not(:disabled) {
  color: var(--ds-accent);
}

.git-action {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 22px;
  padding: 0;
}

.git-action-subtle {
  border-color: transparent;
  opacity: 0.7;
}

.git-action-subtle:hover:not(:disabled) {
  opacity: 1;
}

.git-action-danger {
  color: var(--ds-err, var(--err));
  border-color: var(--ds-err, var(--err));
}

/* VS Code-style bottom collapsible & resizable accordion panes */
.git-accordion-pane {
  flex: 0 0 auto;
  display: flex;
  flex-direction: column;
  border-top: 1px solid var(--border);
  background: var(--bg-panel);
  position: relative;
}

.git-pane-sash {
  position: absolute;
  top: -3px;
  left: 0;
  right: 0;
  height: 6px;
  cursor: ns-resize;
  z-index: 3;
}

.git-pane-sash:hover,
.git-pane-sash:active {
  background: color-mix(in srgb, var(--accent) 45%, transparent);
}

.git-accordion-head {
  height: 28px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 0 6px;
  user-select: none;
  background: var(--bg-panel);
}

.git-accordion-head:hover {
  background: var(--bg-hover);
}

.git-accordion-toggle {
  flex: 1;
  min-width: 0;
  height: 100%;
  display: flex;
  align-items: center;
  gap: 5px;
  border: 0;
  background: transparent;
  color: var(--ds-text-dim);
  font-size: var(--ds-text-xs);
  font-weight: 500;
  padding: 0 4px;
  cursor: pointer;
  text-align: left;
}

.git-accordion-toggle:hover {
  color: var(--text);
}

.git-accordion-count {
  font-weight: 500;
  color: var(--text-dim);
  margin-left: 2px;
}

.git-accordion-actions {
  display: inline-flex;
  align-items: center;
  gap: 2px;
}

.git-accordion-body {
  overflow-y: auto;
  overscroll-behavior: contain;
  border-top: 1px solid color-mix(in srgb, var(--border) 60%, transparent);
  padding: 4px 6px 6px;
  background: var(--bg);
}

.git-pane-err {
  margin: 4px 2px 6px;
  padding: 4px 6px;
}

.git-new-branch-form {
  display: flex;
  align-items: center;
  gap: 4px;
  padding: 2px 0 6px;
}

.git-new-branch-input {
  flex: 1;
  min-width: 0;
  height: 26px;
  padding: 0 8px;
  font-size: var(--ds-text-xs);
  color: var(--ds-text);
  background: var(--ds-bg-panel);
  border: 1px solid transparent;
  border-radius: var(--ds-radius-sm);
  transition: border-color var(--ds-dur-fast) var(--ds-ease), background-color var(--ds-dur-fast) var(--ds-ease);
}

.git-new-branch-input:hover {
  border-color: var(--ds-border-subtle);
  background: var(--ds-bg-hover);
}

.git-new-branch-input:focus {
  outline: none;
  border-color: var(--ds-border-focus);
  background: var(--ds-bg);
}

.git-branch-list,
.git-commit-list {
  display: flex;
  flex-direction: column;
  gap: 1px;
}

.git-branch-row {
  display: flex;
  align-items: center;
  gap: 4px;
  border-radius: var(--radius);
}

.git-branch-row:hover {
  background: var(--bg-hover);
}

.git-branch-row.current .git-branch-main {
  color: var(--accent);
  font-weight: 600;
}

.git-branch-main {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: 5px;
  border: 0;
  background: transparent;
  color: var(--text);
  padding: 4px 4px;
  font-size: 11px;
  text-align: left;
  cursor: pointer;
}

.git-branch-check,
.git-branch-spacer {
  flex: none;
  width: 11px;
}

.git-branch-label {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.git-row-hover-action {
  opacity: 0;
}

.git-branch-row:hover .git-row-hover-action,
.git-row-hover-action:focus-visible {
  opacity: 1;
}

.git-commit-row {
  display: flex;
  flex-direction: column;
  gap: 2px;
  width: 100%;
  border: 0;
  background: transparent;
  color: var(--text);
  padding: 5px 6px;
  border-radius: var(--radius);
  text-align: left;
  cursor: pointer;
}

.git-commit-row:hover {
  background: var(--bg-hover);
}

.git-commit-top {
  display: flex;
  align-items: center;
  min-width: 0;
}

.git-commit-subject {
  font-size: 11.5px;
  line-height: 1.3;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.git-commit-meta {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 10px;
  color: var(--text-dim);
  min-width: 0;
}

.git-commit-sha {
  flex: none;
  color: var(--text-muted);
}

.git-commit-author {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.git-commit-date {
  flex: none;
}

.git-commit-refs {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
  margin-top: 1px;
}

.git-commit-ref {
  font-size: 10px;
  padding: 0 5px;
  border-radius: var(--ds-radius-pill);
  border: 0;
  color: var(--ds-accent);
  background: var(--ds-accent-soft);
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.git-load-more {
  padding: 6px 2px 2px;
}
</style>
