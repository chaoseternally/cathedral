<script setup lang="ts">
import { t } from '../i18n/index.ts';
import { computed, ref, watch } from 'vue';
import { api } from '../api';
import { useWorkspace } from '../context';
import { useBuiltinEnabled } from '../plugins/context';
import { errorMessage } from '../lib/errors';
import type { WorktreeActionResult, WorktreeStatus } from '../types';
import {
  buildMergePayload,
  discardNeedsForce,
  isWorktreeSession,
  parseWorktreeActionError,
  withoutWorktree,
  worktreeStatusLabel,
  type MergeFormState,
} from '../worktree';
import { CatBadge, CatButton, CatCallout, CatIcon, CatInput, CatModal, CatSelect, CatSwitch } from '../ui';
import type { CatSelectOption } from '../ui';

const props = defineProps<{ sessionId: string }>();
const workspace = useWorkspace();

const session = computed(() => workspace.sessions.value.find((s) => s.id === props.sessionId) ?? null);
/** Worktree controls belong to `cathedral-worktree` (which requires `cathedral-git`). */
const worktreePluginEnabled = useBuiltinEnabled('cathedral-worktree');
const enabled = computed(() => worktreePluginEnabled.value && isWorktreeSession(session.value));
const branch = computed(() => session.value?.worktree_branch || '');

const status = ref<WorktreeStatus | null>(null);
const statusError = ref('');
const loading = ref(false);

async function loadStatus() {
  if (!enabled.value) {
    status.value = null;
    return;
  }
  loading.value = true;
  statusError.value = '';
  try {
    status.value = await api.worktreeStatus(props.sessionId);
  } catch (err) {
    statusError.value = errorMessage(err);
  } finally {
    loading.value = false;
  }
}

watch(
  () => [props.sessionId, enabled.value] as const,
  () => void loadStatus(),
  { immediate: true },
);

const statusLabel = computed(() => worktreeStatusLabel(status.value));

/* Merge modal */
const mergeOpen = ref(false);
const mergeForm = ref<MergeFormState>({ strategy: 'merge', commitMessage: '', autoCommit: false });
const mergeBusy = ref(false);
const mergeError = ref<WorktreeActionResult | null>(null);
const mergeErrorText = ref('');

const strategyOptions: CatSelectOption[] = [
  { value: 'merge', label: 'Merge', get hint() { return t('mergePreservingCommits'); } },
  { value: 'squash', label: 'Squash', get hint() { return t('squashBranchChangesIntoASingle'); } },
];
const dirty = computed(() => (status.value?.dirty_files ?? 0) > 0);

function openMerge() {
  mergeForm.value = {
    strategy: 'merge',
    commitMessage: dirty.value ? 'Cathedral: worktree changes' : '',
    autoCommit: false,
  };
  mergeError.value = null;
  mergeErrorText.value = '';
  void loadStatus();
  mergeOpen.value = true;
}

async function submitMerge() {
  mergeBusy.value = true;
  mergeError.value = null;
  mergeErrorText.value = '';
  try {
    const result = await api.mergeWorktree(props.sessionId, buildMergePayload(mergeForm.value));
    mergeOpen.value = false;
    workspace.showNotice(result.message || t('worktreeMerged'));
    await loadStatus();
  } catch (err) {
    const parsed = parseWorktreeActionError(err);
    if (parsed) mergeError.value = parsed;
    else mergeErrorText.value = errorMessage(err);
    await loadStatus();
  } finally {
    mergeBusy.value = false;
  }
}

/* Discard modal */
const discardOpen = ref(false);
const discardBusy = ref(false);
const discardError = ref<WorktreeActionResult | null>(null);
const discardErrorText = ref('');
const needsForce = computed(() => discardNeedsForce(status.value) || Boolean(discardError.value?.requires_force));

function openDiscard() {
  discardError.value = null;
  discardErrorText.value = '';
  void loadStatus();
  discardOpen.value = true;
}

async function submitDiscard(force: boolean) {
  discardBusy.value = true;
  discardError.value = null;
  discardErrorText.value = '';
  try {
    const result = await api.discardWorktree(props.sessionId, force);
    discardOpen.value = false;
    if (session.value) workspace.patchSession(props.sessionId, withoutWorktree(session.value));
    workspace.showNotice(result.message || t('worktreeRemoved'));
    status.value = null;
  } catch (err) {
    const parsed = parseWorktreeActionError(err);
    if (parsed) discardError.value = parsed;
    else discardErrorText.value = errorMessage(err);
  } finally {
    discardBusy.value = false;
  }
}
</script>

<template>
  <div v-if="enabled" class="worktree-bar">
    <CatIcon name="branch" :size="13" />
    <CatBadge tone="branch" mono>{{ branch }}</CatBadge>
    <span v-if="statusLabel" class="worktree-bar__counts">{{ statusLabel }}</span>
    <span v-else-if="statusError" class="worktree-bar__error">{{ statusError }}</span>
    <span class="worktree-bar__spacer" />
    <CatButton size="xs" variant="ghost" :loading="loading" @click="loadStatus">
      <CatIcon name="refresh" :size="12" />
      {{ t('refresh') }}
    </CatButton>
    <CatButton size="xs" @click="openMerge">
      <CatIcon name="git" :size="12" />
      Merge
    </CatButton>
    <CatButton size="xs" variant="ghost" @click="openDiscard">
      <CatIcon name="trash" :size="12" />
      Discard
    </CatButton>

    <CatModal :open="mergeOpen" @close="mergeOpen = false" :title="t('mergeWorktree')" :subtitle="branch">
      <div class="worktree-form">
        <CatSelect v-model="mergeForm.strategy" :options="strategyOptions" :label="t('strategy')" />
        <template v-if="dirty">
          <CatSwitch
            v-model="mergeForm.autoCommit"
            :label="t('autoCommitUncommittedChanges')"
            :description="status ? `${status.dirty_files} ${t('uncommittedFiles')}` : ''"
          />
          <CatInput
            v-if="mergeForm.autoCommit"
            v-model="mergeForm.commitMessage"
            :label="t('commitMessage')"
            placeholder="Cathedral: worktree changes"
          />
        </template>
        <CatInput
          v-else
          v-model="mergeForm.commitMessage"
          :label="t('mergeCommitMessageOptional')"
          :placeholder="t('default')"
        />
        <CatCallout v-if="mergeError" tone="err" :title="t('mergeFailed')">
          <span>{{ mergeError.message }}</span>
          <ul v-if="mergeError.conflict_files.length" class="worktree-files">
            <li v-for="f in mergeError.conflict_files" :key="f">{{ f }}</li>
          </ul>
          <span v-if="mergeError.conflicts_hint" class="worktree-hint">{{ mergeError.conflicts_hint }}</span>
        </CatCallout>
        <CatCallout v-else-if="mergeErrorText" tone="err">{{ mergeErrorText }}</CatCallout>
      </div>
      <template #footer>
        <CatButton variant="ghost" @click="mergeOpen = false">{{ t('cancel') }}</CatButton>
        <CatButton :loading="mergeBusy" @click="submitMerge">{{ t('mergeInto') }} {{ session?.base_branch || t('baseBranch') }}</CatButton>
      </template>
    </CatModal>

    <CatModal :open="discardOpen" @close="discardOpen = false" :title="t('discardWorktree')" :subtitle="branch">
      <div class="worktree-form">
        <CatCallout v-if="needsForce || discardError" tone="warn" :title="t('unsavedChanges')">
          <span v-if="status">
            {{ t('changedFiles') }} {{ status.dirty_files }}{{ t('unmergedCommits') }} {{ status.ahead_commits }}{{ t('discardWithoutForceWillRemoveThe') }}
          </span>
          <span v-else>{{ t('theWorktreeAndUnsavedChangesWill') }}</span>
        </CatCallout>
        <p v-else class="worktree-text">
          {{ t('worktreeAndBranch') }} <span class="ds-mono">{{ branch }}</span> {{ t('willBeDeletedTheSessionWill') }}
        </p>
        <CatCallout v-if="discardErrorText" tone="err">{{ discardErrorText }}</CatCallout>
      </div>
      <template #footer>
        <CatButton variant="ghost" @click="discardOpen = false">{{ t('cancel') }}</CatButton>
        <CatButton v-if="needsForce" variant="danger" :loading="discardBusy" @click="submitDiscard(true)">
          {{ t('forceDiscard') }}
        </CatButton>
        <CatButton v-else variant="danger" :loading="discardBusy" @click="submitDiscard(false)">
          {{ t('discardWorktree') }}
        </CatButton>
      </template>
    </CatModal>
  </div>
</template>

<style scoped>
.worktree-bar {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 12px;
  border-bottom: 1px solid var(--ds-border);
  background: var(--ds-bg-panel);
  color: var(--ds-text-muted);
  font-size: var(--ds-text-xs);
}
.worktree-bar__counts {
  color: var(--ds-text-muted);
}
.worktree-bar__error {
  color: var(--ds-danger, var(--ds-text-muted));
}
.worktree-bar__spacer {
  flex: 1;
}
.worktree-form {
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.worktree-files {
  margin: 6px 0 0;
  padding-left: 16px;
}
.worktree-hint {
  display: block;
  margin-top: 6px;
  color: var(--ds-text-muted);
}
.worktree-text {
  margin: 0;
  color: var(--ds-text-muted);
}
</style>
