<script setup lang="ts">
import { t } from '../i18n/index.ts';
import { computed, ref, watch } from 'vue';
import { api } from '../api';
import { useWorkspace } from '../context';
import { useBuiltinEnabled } from '../plugins/context';
import { errorMessage } from '../lib/errors';
import { branchOptions, canEnableWorktree, isWorktreeSession } from '../worktree';
import { CatCallout, CatSelect, CatSwitch } from '../ui';
import type { CatSelectOption } from '../ui';

const props = defineProps<{ sessionId: string }>();
const workspace = useWorkspace();

const session = computed(() => workspace.sessions.value.find((s) => s.id === props.sessionId) ?? null);
const project = computed(() => workspace.activeProject.value ?? null);
/** The enable toggle belongs to `cathedral-worktree` (which requires `cathedral-git`). */
const worktreePluginEnabled = useBuiltinEnabled('cathedral-worktree');
const visible = computed(
  () =>
    worktreePluginEnabled.value &&
    Boolean(project.value?.is_git) &&
    canEnableWorktree(session.value) &&
    !isWorktreeSession(session.value),
);

const enabledToggle = ref(false);
const branches = ref<string[]>([]);
const current = ref('');
const baseBranch = ref('');
const busy = ref(false);
const error = ref('');

const baseOptions = computed<CatSelectOption[]>(() =>
  branchOptions(branches.value, current.value).map((b) => ({
    value: b,
    label: b === current.value ? `${b} (${t('current')})` : b,
  })),
);

watch(
  () => [props.sessionId, visible.value] as const,
  async ([, isVisible]) => {
    enabledToggle.value = false;
    error.value = '';
    if (!isVisible || !project.value) return;
    try {
      const data = await api.projectBranches(project.value.id);
      branches.value = data.branches;
      current.value = data.current;
      baseBranch.value = data.current;
    } catch (err) {
      error.value = errorMessage(err);
    }
  },
  { immediate: true },
);

async function apply() {
  if (!enabledToggle.value || busy.value || !session.value) return;
  busy.value = true;
  error.value = '';
  try {
    const updated = await api.enableWorktree(props.sessionId, baseBranch.value);
    workspace.patchSession(props.sessionId, updated);
    workspace.showNotice(`Worktree ${updated.worktree_branch} ${t('createdStatus')}`);
  } catch (err) {
    error.value = errorMessage(err);
    enabledToggle.value = false;
  } finally {
    busy.value = false;
  }
}
</script>

<template>
  <div v-if="visible" class="worktree-enable" :title="t('agentChangesStayOutsideTheMain')">
    <div class="worktree-enable__row">
      <CatSwitch
        v-model="enabledToggle"
        :label="t('isolateInWorktree')"
        :disabled="busy"
        @update:model-value="apply"
      />
      <div v-if="enabledToggle" class="worktree-enable__base">
        <CatSelect
          v-model="baseBranch"
          :options="baseOptions"
          :label="t('baseBranchLabel')"
          size="sm"
          compact
          :disabled="busy"
        />
      </div>
    </div>
    <CatCallout v-if="error" tone="err">{{ error }}</CatCallout>
  </div>
</template>

<style scoped>
.worktree-enable {
  display: flex;
  flex-direction: column;
  gap: 6px;
  max-width: 72ch;
  margin: 0 auto 8px;
}
.worktree-enable__row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  flex-wrap: wrap;
}
.worktree-enable__row :deep(.cat-switch) {
  padding: 0 2px;
  border: 0;
  background: transparent;
}
.worktree-enable__row :deep(.cat-switch-label) {
  font-size: 12px;
  color: var(--ds-text-muted);
}
.worktree-enable__base {
  min-width: 160px;
}
</style>
