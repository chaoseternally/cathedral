<script setup lang="ts">
import { t } from '../i18n/index.ts';
import { computed, ref, watch } from 'vue';
import { useWorkspace } from '../context';
import {
  CRON_SCHEDULE_PRESETS,
  cronRunPreview,
  cronRunStatusLabel,
  cronTriggerLabel,
  formatCronDateTime,
  formatDurationMs,
  resolveCronRunParts,
  workspaceBasename,
} from '../crons';
import { errorMessage } from '../lib/errors';
import { modelKey, parseModelKey } from '../lib/modelKey';
import { buildModelOptions } from '../modelCatalog';
import TurnParts from '../panes/execution/TurnParts.vue';
import type { CronPermissionMode } from '../types';
import { CatBadge, CatButton, CatCallout, CatEmptyState, CatIcon, CatInput, CatModal, CatSelect, CatSwitch, CatTabs, CatTextarea } from '../ui';
import type { CatBadgeTone } from '../ui';

const workspace = useWorkspace();
const {
  crons,
  cronRunsByCronId,
  cronModalOpen,
  cronModalCronId,
  cronModalTab,
  selectedCronRunId,
  closeCronModal,
  loadCronRuns,
  loadRoles,
  refreshModels,
  saveCron,
  toggleCronEnabled,
  runCronNow,
  cancelCronRun,
  removeCron,
  selectCronRun,
  roles,
  projects,
  providers,
  availableModels,
} = workspace;

type ExecutorKind = 'role' | 'model';

const editingCron = computed(() => crons.value.find((cron) => cron.id === cronModalCronId.value) || null);
const isCreate = computed(() => !editingCron.value);

const name = ref('');
const schedule = ref('0 9 * * 1-5');
const prompt = ref('');
const workspacePath = ref('');
const executorKind = ref<ExecutorKind>('role');
const roleId = ref('');
const selectedModelKey = ref('');
const thinking = ref('');
const permissionMode = ref<CronPermissionMode>('read_only');
const formEnabled = ref(true);
const formError = ref('');
const saving = ref(false);
const deleteConfirm = ref(false);
const runPromptOpen = ref(false);

const runs = computed(() => (editingCron.value ? cronRunsByCronId.value[editingCron.value.id] || [] : []));
const selectedRun = computed(
  () => runs.value.find((run) => run.id === selectedCronRunId.value) || runs.value[0] || null,
);
const runParts = computed(() => (selectedRun.value ? resolveCronRunParts(selectedRun.value) : []));

const title = computed(() => editingCron.value?.name || t('newScheduledTask'));
const subtitle = computed(() => {
  const cron = editingCron.value;
  if (!cron) return t('runAnAgentOnASchedule');
  return cron.schedule;
});

const statusPill = computed<{ label: string; tone: CatBadgeTone } | null>(() => {
  const cron = editingCron.value;
  if (!cron) return null;
  if (cron.running_run_id || cron.last_run_status === 'running') return { label: t('runningStatus'), tone: 'accent' };
  if (!cron.enabled) return { label: t('paused'), tone: 'neutral' };
  if (cron.last_run_status === 'done') return { label: t('doneStatus'), tone: 'ok' };
  if (cron.last_run_status === 'failed') return { label: t('errorTitle'), tone: 'err' };
  if (cron.last_run_status === 'cancelled') return { label: t('stopped'), tone: 'warn' };
  return { label: t('noRuns'), tone: 'neutral' };
});

const tabItems = computed(() => [
  { id: 'runs', label: t('runHistory'), badge: runs.value.length || undefined },
  { id: 'settings', label: t('settings') },
]);

const workspaceOptions = computed(() => {
  const options = projects.value.map((project) => ({
    value: project.root_path,
    label: project.name || workspaceBasename(project.root_path) || project.root_path,
    hint: project.root_path,
  }));
  const current = workspacePath.value;
  if (current && !options.some((option) => option.value === current)) {
    options.push({
      value: current,
      label: workspaceBasename(current) || current,
      hint: current,
    });
  }
  return [{ value: '', label: t('currentWorkspaceByDefault') }, ...options];
});

const roleOptions = computed(() =>
  roles.value.map((role) => ({ value: role.id, label: role.name })),
);

const modelOptions = computed(() => buildModelOptions(availableModels.value, providers.value));

const thinkingOptions = computed(() => {
  const { provider, model } = parseModelKey(selectedModelKey.value);
  const found = availableModels.value.find((entry) => entry.provider === provider && entry.id === model);
  return [
    { value: '', label: t('noThinking') },
    ...(found?.thinking_modes ?? []).map((mode) => ({ value: mode, label: mode })),
  ];
});

const canSave = computed(() => {
  if (!name.value.trim() || !schedule.value.trim() || !prompt.value.trim()) return false;
  if (executorKind.value === 'role') return Boolean(roleId.value);
  return Boolean(selectedModelKey.value);
});

function syncForm() {
  const cron = editingCron.value;
  name.value = cron?.name || '';
  schedule.value = cron?.schedule || '0 9 * * 1-5';
  prompt.value = cron?.prompt || '';
  workspacePath.value = cron?.workspace || '';
  permissionMode.value = cron?.permission_mode === 'workspace_auto' ? 'workspace_auto' : 'read_only';
  formEnabled.value = cron?.enabled ?? true;
  thinking.value = cron?.thinking || '';
  if (cron?.role_id) {
    executorKind.value = 'role';
    roleId.value = cron.role_id;
    selectedModelKey.value = modelKey(cron.provider || '', cron.model || '');
  } else if (cron?.provider || cron?.model) {
    executorKind.value = 'model';
    selectedModelKey.value = modelKey(cron.provider || '', cron.model || '');
    roleId.value = roles.value[0]?.id || '';
  } else {
    executorKind.value = roles.value.length ? 'role' : 'model';
    roleId.value = roles.value[0]?.id || '';
    selectedModelKey.value = '';
  }
  formError.value = '';
  deleteConfirm.value = false;
  runPromptOpen.value = false;
}

watch(
  [cronModalOpen, cronModalCronId],
  ([open]) => {
    if (!open) return;
    syncForm();
    void loadRoles();
    if (!availableModels.value.length) void refreshModels(false).catch(() => {});
  },
  { immediate: true },
);

watch(roles, (next) => {
  if (
    cronModalOpen.value &&
    executorKind.value === 'role' &&
    !roleId.value &&
    next.length > 0
  ) {
    roleId.value = next[0].id;
  }
});

watch(cronModalTab, (tab) => {
  if (tab === 'runs' && editingCron.value) void loadCronRuns(editingCron.value.id).catch(() => {});
});

watch(
  () => editingCron.value?.enabled,
  (enabled) => {
    if (enabled !== undefined) formEnabled.value = enabled;
  },
);

watch(
  () => selectedRun.value?.id,
  () => {
    runPromptOpen.value = false;
  },
);

watch(selectedModelKey, (key) => {
  if (!key) return;
  if (!thinkingOptions.value.some((option) => option.value === thinking.value)) thinking.value = '';
});

async function submit() {
  formError.value = '';
  if (!canSave.value) {
    formError.value = t('enterANameScheduleAndPrompt');
    return;
  }
  const { provider, model } = parseModelKey(selectedModelKey.value);
  const payload = {
    name: name.value.trim(),
    schedule: schedule.value.trim(),
    prompt: prompt.value.trim(),
    workspace: workspacePath.value,
    permission_mode: permissionMode.value,
    enabled: formEnabled.value,
    role_id: executorKind.value === 'role' ? roleId.value : '',
    provider: executorKind.value === 'model' ? provider : '',
    model: executorKind.value === 'model' ? model : '',
    thinking: executorKind.value === 'model' ? thinking.value : '',
  };
  saving.value = true;
  try {
    await saveCron(payload, editingCron.value?.id || null);
  } catch (err) {
    formError.value = errorMessage(err);
  } finally {
    saving.value = false;
  }
}

async function onHeaderEnabledToggle() {
  const cron = editingCron.value;
  if (!cron) return;
  await toggleCronEnabled(cron);
}

function onRunButton() {
  const cron = editingCron.value;
  if (!cron) return;
  if (cron.running_run_id) void cancelCronRun(cron.id, cron.running_run_id);
  else void runCronNow(cron.id);
}

async function confirmDelete() {
  const cron = editingCron.value;
  if (!cron) return;
  await removeCron(cron.id);
}

function runMeta(run: NonNullable<typeof selectedRun.value>): string {
  const parts = [
    cronTriggerLabel(run.trigger),
    run.provider || run.model ? [run.provider, run.model].filter(Boolean).join(' / ') : '',
    workspaceBasename(run.workspace || ''),
    formatCronDateTime(run.started_at),
    run.status === 'running' ? t('inProgress') : formatDurationMs(run.duration_ms),
    `${run.input_tokens || 0} / ${run.output_tokens || 0} ${t('tokens')}`,
  ];
  return parts.filter(Boolean).join(' · ');
}
</script>

<template>
  <CatModal
    :open="cronModalOpen"
    size="lg"
    :title="title"
    :subtitle="subtitle"
    body-class="cron-modal-body"
    @close="closeCronModal"
  >
    <div class="cron-modal">
      <div v-if="editingCron" class="cron-toolbar">
        <CatBadge v-if="statusPill" :tone="statusPill.tone" dot>{{ statusPill.label }}</CatBadge>
        <span class="cron-toolbar__spacer" />
        <span class="cron-enabled" :title="editingCron.enabled ? t('scheduleEnabled') : t('scheduleDisabled')">
          <CatSwitch
            :model-value="editingCron.enabled"
            @update:model-value="onHeaderEnabledToggle"
          />
          <span class="cron-enabled__label">{{ editingCron.enabled ? t('enabled') : t('disabled') }}</span>
        </span>
        <CatButton
          v-if="editingCron.running_run_id"
          variant="danger"
          size="sm"
          @click="onRunButton"
        >
          {{ t('stopRun') }}
        </CatButton>
        <CatButton v-else variant="secondary" size="sm" @click="onRunButton">
          {{ t('runNow') }}
        </CatButton>
        <CatButton v-if="!deleteConfirm" variant="danger" size="sm" @click="deleteConfirm = true">
          {{ t('delete') }}
        </CatButton>
      </div>

      <div v-if="deleteConfirm" class="cron-delete-confirm" role="alert">
        <span>{{ t('deleteScheduledTask') }}{{ editingCron?.name }}{{ t('thisWillDeleteItsRunHistory') }}</span>
        <CatButton variant="danger" size="xs" @click="confirmDelete">{{ t('yesDelete') }}</CatButton>
        <CatButton variant="secondary" size="xs" @click="deleteConfirm = false">{{ t('cancel') }}</CatButton>
      </div>

      <CatTabs v-if="editingCron" v-model="cronModalTab" :items="tabItems" variant="underline" />

      <!-- Runs history -->
      <div v-if="editingCron && cronModalTab === 'runs'" class="runs-layout">
        <div class="runs-list">
          <CatEmptyState
            v-if="!runs.length"
            icon="clock"
            :title="t('noRunsYet')"
            :description="t('runTheTaskNowOrWait')"
          >
            <CatButton variant="primary" size="sm" @click="onRunButton">{{ t('runNow') }}</CatButton>
          </CatEmptyState>
          <button
            v-for="run in runs"
            :key="run.id"
            type="button"
            class="run-row"
            :class="{ active: selectedRun?.id === run.id }"
            @click="selectCronRun(run.id)"
          >
            <span class="run-row__top">
              <span
                class="run-dot"
                :class="{
                  running: run.status === 'running',
                  ok: run.status === 'done',
                  err: run.status === 'failed',
                  muted: run.status === 'cancelled',
                }"
                aria-hidden="true"
              />
              <span class="run-row__status">{{ cronRunStatusLabel(run.status) }}</span>
              <span class="run-row__trigger">{{ cronTriggerLabel(run.trigger) }}</span>
            </span>
            <span class="run-row__meta mono">
              {{ formatCronDateTime(run.started_at) }}
              <template v-if="run.status !== 'running'"> · {{ formatDurationMs(run.duration_ms) }}</template>
            </span>
            <span v-if="cronRunPreview(run)" class="run-row__preview">{{ cronRunPreview(run) }}</span>
          </button>
        </div>

        <div class="run-inspector">
          <CatEmptyState
            v-if="!selectedRun"
            icon="info"
            :title="t('noRunSelected')"
            :description="t('selectARunOnTheLeft')"
          />
          <template v-else>
            <div class="run-meta">
              <span class="run-meta__item">{{ cronRunStatusLabel(selectedRun.status) }}</span>
              <span class="run-meta__item">{{ runMeta(selectedRun) }}</span>
              <span class="run-meta__spacer" />
              <CatButton
                v-if="selectedRun.status === 'running'"
                variant="danger"
                size="xs"
                @click="cancelCronRun(editingCron.id, selectedRun.id)"
              >
                {{ t('stopRun') }}
              </CatButton>
            </div>

            <CatCallout v-if="selectedRun.error_text" tone="err" :title="t('runFailed')">
              {{ selectedRun.error_text }}
            </CatCallout>

            <div class="run-prompt">
              <button
                type="button"
                class="run-prompt__toggle"
                :aria-expanded="runPromptOpen"
                @click="runPromptOpen = !runPromptOpen"
              >
                <CatIcon :name="runPromptOpen ? 'chevron-down' : 'chevron-right'" :size="12" />
                {{ t('prompt') }}
              </button>
              <pre v-if="runPromptOpen" class="run-prompt__text">{{ selectedRun.prompt }}</pre>
            </div>

            <TurnParts
              v-if="runParts.length"
              :parts="runParts"
              :live="selectedRun.status === 'running'"
            />
            <p v-else class="run-empty">
              {{ selectedRun.status === 'running' ? t('runInProgress') : t('noOutputYet') }}
            </p>
          </template>
        </div>
      </div>

      <!-- Settings -->
      <form v-else class="cron-form" @submit.prevent="submit">
        <CatInput v-model="name" :label="t('name')" :placeholder="t('taskName')" />
        <div class="cron-field">
          <CatInput v-model="schedule" :label="t('scheduleCron')" mono placeholder="0 9 * * 1-5" />
          <div class="cron-presets">
            <button
              v-for="preset in CRON_SCHEDULE_PRESETS"
              :key="preset.schedule"
              type="button"
              class="cron-chip"
              :class="{ active: schedule === preset.schedule }"
              @click="schedule = preset.schedule"
            >
              {{ preset.label }}
            </button>
          </div>
          <p v-if="editingCron?.enabled && editingCron.next_run_at" class="cron-hint">
            {{ t('nextRun') }} {{ formatCronDateTime(editingCron.next_run_at) }}
          </p>
        </div>

        <CatSelect
          v-model="workspacePath"
          :label="t('projectWorkspace')"
          :options="workspaceOptions"
          searchable
        />

        <div class="cron-field">
          <span class="cron-field__label">{{ t('runAs') }}</span>
          <div class="cron-segmented" role="group" :aria-label="t('runAs')">
            <button
              type="button"
              class="cron-segmented__btn"
              :class="{ active: executorKind === 'role' }"
              :aria-pressed="executorKind === 'role'"
              @click="executorKind = 'role'"
            >
              {{ t('role') }}
            </button>
            <button
              type="button"
              class="cron-segmented__btn"
              :class="{ active: executorKind === 'model' }"
              :aria-pressed="executorKind === 'model'"
              @click="executorKind = 'model'"
            >
              {{ t('model') }}
            </button>
          </div>
          <CatSelect
            v-if="executorKind === 'role'"
            v-model="roleId"
            :options="roleOptions"
            :placeholder="t('chooseRole')"
            searchable
          />
          <template v-else>
            <CatSelect
              v-model="selectedModelKey"
              :options="modelOptions"
              :placeholder="t('chooseModel')"
              searchable
            />
            <CatSelect
              v-model="thinking"
              label="Thinking"
              :options="thinkingOptions"
            />
          </template>
        </div>

        <div class="cron-field">
          <span class="cron-field__label">{{ t('accessMode') }}</span>
          <div class="cron-permissions">
            <button
              type="button"
              class="cron-permission"
              :class="{ active: permissionMode === 'read_only' }"
              role="radio"
              :aria-checked="permissionMode === 'read_only'"
              @click="permissionMode = 'read_only'"
            >
              <span class="cron-permission__title">{{ t('readOnly') }}</span>
              <span class="cron-permission__desc">{{ t('allowsFsReadBlocksWritesAnd') }}</span>
            </button>
            <button
              type="button"
              class="cron-permission"
              :class="{ active: permissionMode === 'workspace_auto' }"
              role="radio"
              :aria-checked="permissionMode === 'workspace_auto'"
              @click="permissionMode = 'workspace_auto'"
            >
              <span class="cron-permission__title">{{ t('autoApproveInProject') }}</span>
              <span class="cron-permission__desc">{{ t('runWorkspaceToolsWithoutManualApproval') }}</span>
            </button>
          </div>
        </div>

        <CatTextarea v-model="prompt" :label="t('prompt')" :placeholder="t('taskPrompt')" :rows="7" />

        <CatCallout v-if="formError" tone="err" :title="t('couldNotSave')">
          {{ formError }}
        </CatCallout>

        <div class="cron-form__actions">
          <span
            v-if="!editingCron"
            class="cron-enabled cron-form__enabled"
            :title="formEnabled ? t('taskWillBeEnabledOnCreation') : t('taskWillBeDisabledOnCreation')"
          >
            <CatSwitch v-model="formEnabled" />
            <span class="cron-enabled__label">
              {{ formEnabled ? t('enableOnCreation') : t('disabled') }}
            </span>
          </span>
          <CatButton type="submit" variant="primary" size="md" :loading="saving" :disabled="!canSave">
            {{ editingCron ? t('save') : t('createScheduledTask') }}
          </CatButton>
        </div>
      </form>
    </div>
  </CatModal>
</template>

<style>
/* CronModal needs a wider lg dialog for the master-detail runs layout. */
dialog.cat-modal--lg:has(.cron-modal) {
  width: min(960px, calc(100vw - 32px));
}
</style>

<style scoped>
.cron-modal {
  display: flex;
  flex-direction: column;
  gap: 12px;
  min-width: 0;
}

.cron-toolbar {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.cron-toolbar__spacer {
  flex: 1;
}

.cron-enabled {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  color: var(--ds-text-muted);
  font-size: var(--ds-text-sm);
}

.cron-delete-confirm {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  padding: 9px 11px;
  border-radius: var(--ds-radius-md);
  border: 1px solid var(--ds-err-border);
  background: var(--ds-err-soft);
  color: var(--ds-text);
  font-size: var(--ds-text-sm);
}

.cron-form {
  display: flex;
  flex-direction: column;
  gap: 14px;
}

.cron-field {
  display: flex;
  flex-direction: column;
  gap: 7px;
  min-width: 0;
}

.cron-field__label {
  font-size: var(--ds-text-sm);
  font-weight: 500;
  color: var(--ds-text-muted);
}

.cron-presets {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.cron-chip {
  padding: 4px 10px;
  border-radius: var(--ds-radius-pill);
  border: 1px solid var(--ds-border);
  background: var(--ds-bg-panel);
  color: var(--ds-text-muted);
  font-size: var(--ds-text-xs);
  cursor: pointer;
  transition: border-color var(--ds-dur-fast) var(--ds-ease), color var(--ds-dur-fast) var(--ds-ease), background-color var(--ds-dur-fast) var(--ds-ease);
}

.cron-chip:hover {
  border-color: var(--ds-border-strong);
  color: var(--ds-text);
}

.cron-chip.active {
  border-color: var(--ds-accent-border);
  background: var(--ds-accent-soft);
  color: var(--ds-text);
}

.cron-hint {
  margin: 0;
  font-size: var(--ds-text-xs);
  color: var(--ds-text-dim);
}

.cron-segmented {
  display: inline-flex;
  align-self: flex-start;
  gap: 2px;
  padding: 3px;
  border-radius: var(--ds-radius-md);
  border: 1px solid var(--ds-border);
  background: var(--ds-bg-panel);
}

.cron-segmented__btn {
  border: 0;
  background: transparent;
  color: var(--ds-text-muted);
  font-size: var(--ds-text-sm);
  padding: 4px 12px;
  border-radius: calc(var(--ds-radius-md) - 2px);
  cursor: pointer;
}

.cron-segmented__btn.active {
  background: var(--ds-bg-elev);
  color: var(--ds-text);
  box-shadow: 0 1px 2px rgba(0, 0, 0, 0.14);
}

.cron-permissions {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 8px;
}

.cron-permission {
  display: flex;
  flex-direction: column;
  gap: 3px;
  align-items: flex-start;
  text-align: left;
  padding: 10px 12px;
  border-radius: var(--ds-radius-md);
  border: 1px solid var(--ds-border);
  background: var(--ds-bg-panel);
  color: var(--ds-text);
  cursor: pointer;
  transition: border-color var(--ds-dur-fast) var(--ds-ease), background-color var(--ds-dur-fast) var(--ds-ease);
}

.cron-permission:hover {
  border-color: var(--ds-border-strong);
  background: var(--ds-bg-hover);
}

.cron-permission.active {
  border-color: var(--ds-accent-border);
  background: var(--ds-accent-soft);
}

.cron-permission__title {
  font-size: var(--ds-text-sm);
  font-weight: 600;
}

.cron-permission__desc {
  font-size: var(--ds-text-xs);
  color: var(--ds-text-dim);
  line-height: var(--ds-leading-normal);
}

.cron-form__actions {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 12px;
  flex-wrap: wrap;
}

.cron-form__enabled {
  margin-right: auto;
}

.runs-layout {
  display: grid;
  grid-template-columns: 280px minmax(0, 1fr);
  gap: 12px;
  height: min(62vh, 580px);
  min-height: 320px;
  min-width: 0;
}

.runs-list {
  display: flex;
  flex-direction: column;
  gap: 4px;
  overflow-y: auto;
  min-width: 0;
  padding-right: 2px;
}

.run-row {
  display: flex;
  flex-direction: column;
  gap: 2px;
  align-items: flex-start;
  width: 100%;
  text-align: left;
  padding: 8px 10px;
  border-radius: var(--ds-radius-md);
  border: 1px solid var(--ds-border);
  background: var(--ds-bg-panel);
  color: var(--ds-text);
  cursor: pointer;
}

.run-row:hover {
  background: var(--ds-bg-hover);
  border-color: var(--ds-border-strong);
}

.run-row.active {
  border-color: var(--ds-accent-border);
  background: var(--ds-accent-soft);
}

.run-row__top {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.run-dot {
  width: 7px;
  height: 7px;
  border-radius: 99px;
  background: var(--ds-text-dim);
  flex: none;
}

.run-dot.running {
  background: var(--ds-accent);
  animation: cron-pulse 1.4s ease-in-out infinite;
}

.run-dot.ok {
  background: var(--ds-ok);
}

.run-dot.err {
  background: var(--ds-err);
}

@keyframes cron-pulse {
  0%,
  100% {
    opacity: 1;
  }
  50% {
    opacity: 0.35;
  }
}

@media (prefers-reduced-motion: reduce) {
  .run-dot.running {
    animation: none;
  }
}

.run-row__status {
  font-size: var(--ds-text-sm);
  font-weight: 600;
}

.run-row__trigger {
  font-size: var(--ds-text-xs);
  color: var(--ds-text-dim);
}

.run-row__meta {
  font-size: var(--ds-text-xs);
  color: var(--ds-text-dim);
}

.run-row__preview {
  font-size: var(--ds-text-xs);
  color: var(--ds-text-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  max-width: 100%;
}

.run-inspector {
  display: flex;
  flex-direction: column;
  gap: 10px;
  overflow-y: auto;
  min-width: 0;
  padding: 12px;
  border-radius: var(--ds-radius-lg);
  border: 1px solid var(--ds-border);
  background: var(--ds-bg-panel);
}

.run-meta {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  font-size: var(--ds-text-sm);
}

.run-meta__item {
  color: var(--ds-text-muted);
}

.run-meta__spacer {
  flex: 1;
}

.run-prompt__toggle {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 3px 8px;
  border: 1px solid var(--ds-border);
  border-radius: var(--ds-radius-sm);
  background: var(--ds-bg-elev);
  color: var(--ds-text-muted);
  font-size: var(--ds-text-sm);
  cursor: pointer;
}

.run-prompt__toggle:hover {
  color: var(--ds-text);
  border-color: var(--ds-border-strong);
}

.run-prompt__text {
  margin: 8px 0 0;
  padding: 10px 12px;
  border-radius: var(--ds-radius-md);
  border: 1px solid var(--ds-border);
  background: var(--ds-bg);
  color: var(--ds-text);
  font-family: var(--ds-font-mono);
  font-size: var(--ds-text-sm);
  line-height: var(--ds-leading-normal);
  white-space: pre-wrap;
  word-break: break-word;
}

.run-empty {
  margin: 0;
  color: var(--ds-text-dim);
  font-size: var(--ds-text-sm);
}

@media (max-width: 720px) {
  .runs-layout {
    grid-template-columns: 1fr;
    height: auto;
    max-height: none;
  }

  .runs-list {
    max-height: 220px;
  }

  .run-inspector {
    max-height: 50vh;
  }

  .cron-permissions {
    grid-template-columns: 1fr;
  }
}
</style>
