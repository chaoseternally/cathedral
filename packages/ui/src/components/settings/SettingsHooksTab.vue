<script setup lang="ts">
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

const eventOptions = [
  'before_agent_start',
  'context',
  'tool_call',
  'tool_result',
  'session_before_compact',
  'turn_end',
].map((value) => ({ value, label: value }));

const policyOptions = [
  { value: '', label: 'По умолчанию для события' },
  { value: 'closed', label: 'closed — блокировать при ошибке' },
  { value: 'open', label: 'open — пропускать при ошибке' },
];

function commandLine(command: readonly string[]): string {
  return command.join(' ');
}

function shortError(text: string): string {
  return text.length > 80 ? text.slice(0, 77) + '…' : text;
}
</script>

<template>
  <div class="settings-section-head">
    <div>
      <h3>Хуки</h3>
      <p class="settings-sub">
        Команда получает JSON-событие в <code>stdin</code> и отвечает кодом возврата или JSON в
        <code>stdout</code>. Проектные хуки читаются из <code>.cathedral/hooks.json</code> в режиме только чтения.
      </p>
    </div>
  </div>

  <div class="field-grid">
    <CatInput v-model="newHookName" size="sm" label="Имя" placeholder="block-env" />
    <CatSelect v-model="newHookEvent" size="sm" label="Событие" :options="eventOptions" />
    <CatInput
      v-model="newHookMatch"
      size="sm"
      label="Тул-фильтр"
      placeholder="write, edit (пусто — все тулы)"
    />
    <CatInput
      v-model="newHookCommand"
      size="sm"
      mono
      label="Команда"
      placeholder='sh -c "exit 0" или ["sh","-c","…"]'
    />
    <CatInput
      :model-value="newHookTimeout"
      type="number"
      size="sm"
      mono
      label="Таймаут, мс"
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
      @click="addHook"
    >
      <CatIcon :name="editingHookId ? 'check' : 'plus'" :size="14" />
      {{ editingHookId ? 'Сохранить хук' : 'Создать хук' }}
    </CatButton>
    <CatButton v-if="editingHookId" variant="ghost" size="sm" @click="cancelHookEdit">
      Отмена
    </CatButton>
    <span v-if="hookStatus" style="margin-left: auto; font-size: 12px; color: var(--ds-text-dim)">
      {{ hookStatus }}
    </span>
  </div>

  <CatEmptyState
    v-if="!hooks.length"
    icon="shield"
    title="Хуков пока нет"
    description="Добавьте глобальный хук выше или положите .cathedral/hooks.json в воркспейс проекта."
  />
  <div v-else class="provider-card">
    <table class="kv mono">
      <tr v-for="hook in hooks" :key="hook.id">
        <td style="white-space: nowrap">
          <CatBadge :tone="hook.source === 'project' ? 'branch' : 'neutral'" size="sm">
            {{ hook.source }}
          </CatBadge>
        </td>
        <td>
          <strong>{{ hook.name }}</strong>
          <div style="color: var(--ds-text-dim); font-size: 11px">
            {{ hook.event }}<template v-if="hook.match_tool.length"> · {{ hook.match_tool.join(', ') }}</template>
            · timeout {{ hook.timeout_ms }}ms · priority {{ hook.priority }}
          </div>
          <div style="color: var(--ds-text-muted); font-size: 11px; overflow: hidden; text-overflow: ellipsis">
            {{ commandLine(hook.command) }}
          </div>
        </td>
        <td style="width: 1%; white-space: nowrap">
          <CatSwitch
            :model-value="hook.enabled"
            :aria-label="`Включить хук ${hook.name}`"
            :disabled="hook.source !== 'global'"
            @update:model-value="() => toggleHook(hook)"
          />
        </td>
        <td style="width: 1%; white-space: nowrap">
          <CatButton
            v-if="hook.source === 'global'"
            variant="ghost"
            size="xs"
            @click="editHook(hook)"
          >
            Изменить
          </CatButton>
          <CatButton
            v-if="hook.source === 'global'"
            variant="danger"
            size="xs"
            @click="removeHook(hook.id)"
          >
            Удалить
          </CatButton>
        </td>
      </tr>
    </table>
  </div>

  <div class="settings-section-head" style="margin-top: 18px">
    <div>
      <h3>Журнал срабатываний</h3>
      <p class="settings-sub">Последние 200 запусков; старые записи вытесняются автоматически.</p>
    </div>
    <CatButton variant="ghost" size="sm" @click="refreshHookLogs">
      <CatIcon name="refresh" :size="14" /> Обновить
    </CatButton>
  </div>

  <CatEmptyState
    v-if="!hookLogs.length"
    icon="clock"
    title="Срабатываний пока не было"
    description="Записи появятся после первого события, подходящего под глобальный или проектный хук."
  />
  <div v-else class="provider-card">
    <table class="kv mono">
      <tr v-for="log in hookLogs" :key="log.id">
        <td style="white-space: nowrap; color: var(--ds-text-dim)">{{ log.created_at.slice(11, 19) }}</td>
        <td>
          <strong>{{ log.hook_name }}</strong>
          <div style="color: var(--ds-text-dim); font-size: 11px">
            {{ log.event }}<template v-if="log.tool"> · {{ log.tool }}</template> · exit {{ log.exit_code }}
          </div>
        </td>
        <td>
          <CatBadge
            :tone="log.action === 'block' ? 'err' : log.action === 'mutate' ? 'warn' : 'ok'"
            size="sm"
          >
            {{ log.action }}
          </CatBadge>
        </td>
        <td style="white-space: nowrap">{{ log.duration_ms }} ms</td>
        <td style="color: var(--ds-err); font-size: 11px" :title="log.error_text">
          {{ shortError(log.error_text) }}
        </td>
      </tr>
    </table>
  </div>
</template>
