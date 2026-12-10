<script setup lang="ts">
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
  { value: '', label: 'По умолчанию' },
  { value: 'closed', label: 'closed — блокировать' },
  { value: 'open', label: 'open — пропускать' },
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
  if (!editingHookId.value && !hookStatus.value.startsWith('Ошибка')) {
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
      <h3>Хуки</h3>
      <p class="settings-sub">
        Команда получает JSON-событие в <code>stdin</code> и отвечает кодом возврата или JSON в
        <code>stdout</code>. Проектные хуки из <code>.cathedral/hooks.json</code> — только для чтения.
      </p>
    </div>
    <CatButton
      :variant="formOpen ? 'ghost' : 'secondary'"
      size="sm"
      @click="toggleForm"
    >
      <CatIcon :name="formOpen ? 'close' : 'plus'" :size="13" />
      {{ formOpen ? 'Скрыть форму' : 'Новый хук' }}
    </CatButton>
  </div>

  <div v-if="formOpen || editingHookId" class="hook-form-card">
    <div class="hook-form-head">
      <strong>{{ editingHookId ? 'Редактирование хука' : 'Новый глобальный хук' }}</strong>
      <span v-if="hookStatus" class="hook-form-status">{{ hookStatus }}</span>
    </div>

    <div class="field-grid--3">
      <CatInput v-model="newHookName" size="sm" label="Имя" placeholder="block-env" />
      <CatSelect v-model="newHookEvent" size="sm" label="Событие" :options="eventOptions" />
      <CatInput
        v-model="newHookMatch"
        size="sm"
        label="Тул-фильтр"
        placeholder="write, edit (или пусто)"
      />
    </div>

    <CatInput
      v-model="newHookCommand"
      size="sm"
      mono
      label="Команда"
      placeholder='sh -c "exit 0" или ["sh","-c","…"]'
    />

    <div class="field-grid--3">
      <CatInput
        :model-value="newHookTimeout"
        type="number"
        size="sm"
        mono
        suffix="мс"
        label="Таймаут"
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
        label="Приоритет"
        :min="-1000"
        :max="1000"
        :step="1"
        @update:model-value="(value) => (newHookPriority = Number(value))"
      />
    </div>

    <div class="card-actions">
      <CatButton
        variant="primary"
        size="sm"
        :disabled="!newHookName.trim() || !newHookCommand.trim()"
        @click="submitHook"
      >
        <CatIcon :name="editingHookId ? 'check' : 'plus'" :size="14" />
        {{ editingHookId ? 'Сохранить изменения' : 'Создать хук' }}
      </CatButton>
      <CatButton variant="ghost" size="sm" @click="onCancel">
        Отмена
      </CatButton>
    </div>
  </div>

  <div v-else-if="hookStatus" class="hook-status-line">{{ hookStatus }}</div>

  <CatEmptyState
    v-if="!hooks.length"
    icon="shield"
    title="Хуков пока нет"
    description="Нажмите «Новый хук» выше или добавьте .cathedral/hooks.json в корень проекта."
  />
  <div v-else class="hook-list">
    <div v-for="hook in hooks" :key="hook.id" class="hook-row" :class="{ disabled: !hook.enabled }">
      <div class="hook-row-main">
        <div class="hook-row-top">
          <strong class="hook-row-name">{{ hook.name }}</strong>
          <CatBadge :tone="hook.source === 'project' ? 'branch' : 'neutral'" size="sm">
            {{ hook.source === 'project' ? 'проект' : 'глобальный' }}
          </CatBadge>
          <span class="hook-row-meta mono">
            {{ hook.event }}<template v-if="hook.match_tool.length"> · {{ hook.match_tool.join(', ') }}</template>
            · {{ hook.timeout_ms }}мс · #{{ hook.priority }}
          </span>
        </div>
        <div class="hook-row-cmd mono">{{ commandLine(hook.command) }}</div>
      </div>
      <div class="hook-row-actions">
        <CatSwitch
          :model-value="hook.enabled"
          :aria-label="`Включить хук ${hook.name}`"
          :disabled="hook.source !== 'global'"
          @update:model-value="() => toggleHook(hook)"
        />
        <CatButton
          v-if="hook.source === 'global'"
          variant="ghost"
          size="xs"
          icon-only
          title="Редактировать"
          aria-label="Редактировать"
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
          title="Удалить"
          aria-label="Удалить"
          @click="removeHook(hook.id)"
        >
          <CatIcon name="trash" :size="13" />
        </CatButton>
      </div>
    </div>
  </div>

  <div class="settings-section-head hooks-log-head">
    <div>
      <h3>Журнал срабатываний</h3>
      <p class="settings-sub">Последние 200 запусков.</p>
    </div>
    <CatButton variant="ghost" size="sm" @click="refreshHookLogs">
      <CatIcon name="refresh" :size="13" />
      Обновить
    </CatButton>
  </div>

  <CatEmptyState
    v-if="!hookLogs.length"
    icon="clock"
    title="Срабатываний пока не было"
    description="Записи появятся после первого события, подходящего под глобальный или проектный хук."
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
      <span class="hook-log-dur">{{ log.duration_ms }}мс</span>
    </div>
  </div>
</template>

<style scoped>
.hook-form-card {
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding: 12px 14px;
  border: 1px solid var(--ds-border-strong);
  border-radius: var(--ds-radius-lg);
  background: var(--ds-bg-panel);
}

.hook-form-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  font-size: var(--ds-text-base);
}

.hook-form-status,
.hook-status-line {
  font-size: var(--ds-text-xs);
  color: var(--ds-text-dim);
}

.hook-list {
  display: flex;
  flex-direction: column;
  border: 1px solid var(--ds-border);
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

.hook-row-name {
  font-size: var(--ds-text-base);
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
