<script setup lang="ts">
import { t } from '../../i18n/index.ts';
import { ref, watch } from 'vue';
import { useWorkspace } from '../../context';
import { CatBadge, CatButton, CatEmptyState, CatIcon, CatInput, CatSelect, CatSwitch } from '../../ui';

const workspace = useWorkspace();
const {
  hooks,
  hookLogs,
  newHookName,
  newHookEvent,
  newHookMatch,
  newHookCommand,
  newHookTimeout,
  newHookPolicy,
  newHookPriority,
  hookStatus,
  editingHookId,
  addHook,
  editHook,
  cancelHookEdit,
  toggleHook,
  removeHook,
  refreshHookLogs,
} = workspace;

const formOpen = ref(false);
const advancedOpen = ref(false);

watch(editingHookId, (id) => {
  if (id) formOpen.value = true;
});

const eventOptions = [
  'before_agent_start',
  'context',
  'tool_call',
  'tool_result',
  'session_before_compact',
  'turn_end',
].map((value) => ({ value, label: value }));

const policyOptions = [
  { value: '', get label() { return t('default'); } },
  { value: 'closed', get label() { return t('closedBlock'); } },
  { value: 'open', get label() { return t('openAllow'); } },
];

function commandLine(command: readonly string[]): string {
  return command.join(' ');
}

function shortError(text: string): string {
  return text.length > 80 ? text.slice(0, 77) + '…' : text;
}

function toggleForm() {
  if (formOpen.value && editingHookId.value) cancelHookEdit();
  formOpen.value = !formOpen.value;
}

async function submitHook() {
  await addHook();
  if (!editingHookId.value && !hookStatus.value.startsWith(t('errorTitle'))) {
    formOpen.value = false;
  }
}

function onCancel() {
  cancelHookEdit();
  formOpen.value = false;
}
</script>

<template>
  <div class="settings-section-head">
    <div>
      <h3>{{ t('hooks') }}</h3>
      <p class="settings-sub">
        {{ t('theCommandReceivesAJSONEvent') }} <code>stdin</code> {{ t('andReturnsAnExitCodeOr') }}
        <code>stdout</code>{{ t('projectHooksFrom') }} <code>.cathedral/hooks.json</code> {{ t('areReadOnly') }}
      </p>
    </div>
    <CatButton
      :variant="formOpen ? 'ghost' : 'secondary'"
      size="sm"
      @click="toggleForm"
    >
      <CatIcon :name="formOpen ? 'close' : 'plus'" :size="13" />
      {{ formOpen ? t('hideForm') : t('newHook') }}
    </CatButton>
  </div>

  <div v-if="formOpen || editingHookId" class="hook-form-card">
    <div class="hook-form-head">
      <strong>{{ editingHookId ? t('editHook') : t('newGlobalHook') }}</strong>
      <span v-if="hookStatus" class="hook-form-status">{{ hookStatus }}</span>
    </div>

    <div class="field-grid--2">
      <CatInput v-model="newHookName" size="sm" :label="t('hookName')" placeholder="block-env" />
      <CatSelect v-model="newHookEvent" size="sm" :label="t('event')" :options="eventOptions" />
    </div>

    <CatInput
      v-model="newHookCommand"
      size="sm"
      mono
      :label="t('command')"
      :placeholder="t('shCExit0OrSh')"
    />

    <CatInput
      v-model="newHookMatch"
      size="sm"
      :label="t('toolFilter')"
      :placeholder="t('writeEditOrBlank')"
    />

    <div class="hook-advanced">
      <button
        type="button"
        class="hook-advanced-toggle"
        :aria-expanded="advancedOpen"
        @click="advancedOpen = !advancedOpen"
      >
        <CatIcon :name="advancedOpen ? 'chevron-down' : 'chevron-right'" :size="12" />
        <span>{{ t('timeout') }} / {{ t('priority') }}</span>
        <span class="hook-advanced-summary mono">
          {{ newHookTimeout }} {{ t('ms') }} · {{ newHookPolicy || t('default') }} · {{ newHookPriority }}
        </span>
      </button>

      <div v-if="advancedOpen" class="field-grid--3 hook-advanced-fields">
        <CatInput
          :model-value="newHookTimeout"
          type="number"
          size="sm"
          mono
          :suffix="t('ms')"
          :label="t('timeout')"
          :min="100"
          :max="60000"
          :step="100"
          @update:model-value="(value) => (newHookTimeout = Number(value))"
        />
        <CatSelect v-model="newHookPolicy" size="sm" label="Fail policy" :options="policyOptions" />
        <CatInput
          :model-value="newHookPriority"
          type="number"
          size="sm"
          mono
          :label="t('priority')"
          :min="-1000"
          :max="1000"
          :step="1"
          @update:model-value="(value) => (newHookPriority = Number(value))"
        />
      </div>
    </div>

    <div class="hook-form-footer">
      <CatButton variant="ghost" size="sm" @click="onCancel">
        {{ t('cancel') }}
      </CatButton>
      <CatButton
        variant="primary"
        size="sm"
        :disabled="!newHookName.trim() || !newHookCommand.trim()"
        @click="submitHook"
      >
        <CatIcon :name="editingHookId ? 'check' : 'plus'" :size="14" />
        {{ editingHookId ? t('saveChanges') : t('createHook') }}
      </CatButton>
    </div>
  </div>

  <div v-else-if="hookStatus" class="hook-status-line">{{ hookStatus }}</div>

  <CatEmptyState
    v-if="!hooks.length"
    icon="shield"
    :title="t('noHooksYet')"
    :description="t('clickNewHookOrAddCathedral')"
  />
  <div v-else class="hook-list">
    <div v-for="hook in hooks" :key="hook.id" class="hook-row" :class="{ disabled: !hook.enabled }">
      <div class="hook-row-main">
        <div class="hook-row-top">
          <strong class="hook-row-name">{{ hook.name }}</strong>
          <CatBadge :tone="hook.source === 'project' ? 'branch' : 'neutral'" size="sm">
            {{ hook.source === 'project' ? t('projectScope') : t('global') }}
          </CatBadge>
          <span class="hook-row-meta mono">
            {{ hook.event }}<template v-if="hook.match_tool.length"> · {{ hook.match_tool.join(', ') }}</template>
            · {{ hook.timeout_ms }}{{ t('hookDuration') }}{{ hook.priority }}
          </span>
        </div>
        <div class="hook-row-cmd mono">{{ commandLine(hook.command) }}</div>
      </div>
      <div class="hook-row-actions">
        <CatSwitch
          :model-value="hook.enabled"
          :aria-label="`${t('enableHook')} ${hook.name}`"
          :disabled="hook.source !== 'global'"
          @update:model-value="() => toggleHook(hook)"
        />
        <CatButton
          v-if="hook.source === 'global'"
          variant="ghost"
          size="xs"
          icon-only
          :title="t('edit')"
          :aria-label="t('edit')"
          @click="editHook(hook)"
        >
          <CatIcon name="pencil" :size="13" />
        </CatButton>
        <CatButton
          v-if="hook.source === 'global'"
          variant="ghost"
          size="xs"
          icon-only
          class="hook-del-btn"
          :title="t('delete')"
          :aria-label="t('delete')"
          @click="removeHook(hook.id)"
        >
          <CatIcon name="trash" :size="13" />
        </CatButton>
      </div>
    </div>
  </div>

  <div class="settings-section-head hooks-log-head">
    <div>
      <h3>{{ t('hookLog') }}</h3>
      <p class="settings-sub">{{ t('last200Runs') }}</p>
    </div>
    <CatButton variant="ghost" size="sm" @click="refreshHookLogs">
      <CatIcon name="refresh" :size="13" />
      {{ t('refresh') }}
    </CatButton>
  </div>

  <CatEmptyState
    v-if="!hookLogs.length"
    icon="clock"
    :title="t('noEventsYet')"
    :description="t('entriesAppearAfterAnEventMatches')"
  />
  <div v-else class="hook-list">
    <div v-for="log in hookLogs" :key="log.id" class="hook-log-row mono">
      <span class="hook-log-time">{{ log.created_at.slice(11, 19) }}</span>
      <span class="hook-log-main">
        <strong>{{ log.hook_name }}</strong>
        <span class="hook-log-meta">
          {{ log.event }}<template v-if="log.tool"> · {{ log.tool }}</template> · exit {{ log.exit_code }}
        </span>
        <span v-if="log.error_text" class="hook-log-err" :title="log.error_text">{{ shortError(log.error_text) }}</span>
      </span>
      <CatBadge
        :tone="log.action === 'block' ? 'err' : log.action === 'mutate' ? 'warn' : 'ok'"
        size="sm"
      >
        {{ log.action }}
      </CatBadge>
      <span class="hook-log-dur">{{ log.duration_ms }}{{ t('ms') }}</span>
    </div>
  </div>
</template>

<style scoped>
.hook-form-card {
  display: flex;
  flex-direction: column;
  gap: 14px;
  padding: 16px 18px;
  border: 1px solid var(--ds-border);
  border-radius: var(--ds-radius-md);
  background: var(--ds-bg-panel);
}

.hook-form-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  font-size: var(--ds-text-sm);
}

.hook-advanced {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.hook-advanced-toggle {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  align-self: flex-start;
  padding: 2px 0;
  border: 0;
  background: transparent;
  color: var(--ds-text-muted);
  font-size: var(--ds-text-xs);
  cursor: pointer;
  transition: color var(--ds-dur-fast) var(--ds-ease);
}

.hook-advanced-toggle:hover {
  color: var(--ds-text);
}

.hook-advanced-summary {
  color: var(--ds-text-dim);
  margin-left: 4px;
}

.hook-advanced-fields {
  padding-top: 4px;
}

.hook-form-footer {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 8px;
  padding-top: 12px;
  border-top: 1px solid var(--ds-border-subtle);
}

.hook-form-status,
.hook-status-line {
  font-size: var(--ds-text-xs);
  color: var(--ds-text-dim);
}

.hook-list {
  display: flex;
  flex-direction: column;
  border: 1px solid var(--ds-border-subtle);
  border-radius: var(--ds-radius-md);
  background: var(--ds-bg-panel);
  overflow: hidden;
}

.hook-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 10px 12px;
  border-bottom: 1px solid var(--ds-border-subtle);
  transition: background-color var(--ds-dur-fast) var(--ds-ease);
}

.hook-row:hover {
  background: var(--ds-bg-elev);
}

.hook-row:last-child {
  border-bottom: 0;
}

.hook-row.disabled .hook-row-main {
  opacity: 0.6;
}

.hook-row-main {
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 0;
  flex: 1;
}

.hook-row-top {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}

.hook-row-top :deep(.cat-badge) {
  height: 18px;
  padding: 0 6px;
  font-size: 10.5px;
  border-color: transparent;
}

.hook-row-name {
  font-size: var(--ds-text-sm);
  font-weight: 600;
  color: var(--ds-text);
}

.hook-row-meta {
  font-size: var(--ds-text-xs);
  color: var(--ds-text-dim);
}

.hook-row-cmd {
  font-size: var(--ds-text-xs);
  color: var(--ds-text-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.hook-row-actions {
  display: flex;
  align-items: center;
  gap: 6px;
  flex: none;
}

.hook-del-btn:hover {
  color: var(--ds-err);
}

.hooks-log-head {
  margin-top: 8px;
}

.hook-log-row {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 8px 12px;
  border-bottom: 1px solid var(--ds-border-subtle);
  font-size: var(--ds-text-xs);
}

.hook-log-row:last-child {
  border-bottom: 0;
}

.hook-log-time {
  color: var(--ds-text-dim);
  flex: none;
}

.hook-log-main {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
  flex: 1;
}

.hook-log-meta {
  color: var(--ds-text-dim);
}

.hook-log-err {
  color: var(--ds-err);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.hook-log-dur {
  color: var(--ds-text-dim);
  flex: none;
}
</style>
