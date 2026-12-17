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
  <div v-if="visible" class="worktree-enable">
    <CatSwitch
      v-model="enabledToggle"
      :label="t('isolateInWorktree')"
      :description="t('agentChangesStayOutsideTheMain')"
      :disabled="busy"
      @update:model-value="apply"
    />
    <div v-if="enabledToggle" class="worktree-enable__base">
      <CatSelect
        v-model="baseBranch"
        :options="baseOptions"
        :label="t('baseBranchLabel')"
        size="sm"
        :disabled="busy"
      />
    </div>
    <CatCallout v-if="error" tone="err">{{ error }}</CatCallout>
  </div>
</template>

<style scoped>
.worktree-enable {
  display: flex;
  flex-direction: column;
  gap: 8px;
  width: 100%;
  max-width: 440px;
  margin-top: 14px;
}
.worktree-enable__base {
  width: 100%;
}
</style>
