/**
 * Chat composer: draft, @ context references, workspace attachments, model and
 * reasoning selection, runtime-backed compaction settings and turn controls.
 * Every reference is validated against the daemon's workspace file listing.
 */
<script setup lang="ts">
import { computed, nextTick, onMounted, ref, watch } from 'vue';
import { useWorkspace } from '../context';
import { usePluginHost } from '../plugins/context';
import type { ComposerActionContribution, SlashCommandContribution, SlotEntry } from '../plugins/types';
import { buildModelOptions, formatContextTokens, formatTokenCount } from '../modelCatalog';
import type { SelectOption } from '../SelectMenu.vue';
import SelectMenu from '../SelectMenu.vue';
import { CatButton, CatIcon, CatSwitch } from '../ui';
import { modelKey, parseModelKey } from '../lib/modelKey';
import { errorMessage } from '../lib/errors';
import ComposerResourceList from './ComposerResourceList.vue';
import { useComposerContext } from './useComposerContext';

const props = defineProps<{ sessionId: string }>();
const workspace = useWorkspace();
const pluginHost = usePluginHost();
const {
  drafts,
  streamingBySession,
  sessions,
  availableModels,
  providers,
  contextBySession,
  messagesBySession,
  compactionConfig,
  compactEnabled,
  compactStatus,
  loadCompaction,
  saveCompaction,
} = workspace;

const session = computed(() => sessions.value.find((item) => item.id === props.sessionId));
const draft = computed(() => drafts.value[props.sessionId] || '');
const stream = computed(() => streamingBySession.value[props.sessionId]);
const isStreaming = computed(() => Boolean(stream.value?.active));

const inputEl = ref<HTMLTextAreaElement | null>(null);
const pickerSearchEl = ref<HTMLInputElement | null>(null);
const idleSending = ref(false);

/* ---------- Model, reasoning and send guard ---------- */

const modelOptions = computed<SelectOption[]>(() => buildModelOptions(availableModels.value, providers.value));
const selectedModelValue = computed(() => modelKey(session.value?.provider || '', session.value?.model || ''));
const currentModel = computed(() => {
  const selected = session.value;
  if (!selected?.model) return undefined;
  return availableModels.value.find((model) => model.provider === selected.provider && model.id === selected.model);
});
const providerLabel = computed(() => {
  const model = currentModel.value;
  if (!model) return '';
  return providers.value.find((provider) => provider.id === model.provider)?.name || model.provider;
});
const modelTitle = computed(() => {
  const model = currentModel.value;
  if (!model) return 'Модель чата';
  const limit = formatContextTokens(model.context_limit);
  const window = limit ? ` · окно ${limit}` : '';
  return `${model.name || model.id} · ${providerLabel.value}${window}`;
});

const thinkingModes = computed(() =>
  Array.isArray(currentModel.value?.thinking_modes) ? (currentModel.value?.thinking_modes as string[]) : [],
);
const thinkingOptions = computed<SelectOption[]>(() =>
  thinkingModes.value.map((mode) => ({ value: mode, label: mode })),
);
const thinkingValue = computed(() => {
  const selected = session.value;
  const model = currentModel.value;
  if (!selected || !model) return '';
  const modes = Array.isArray(model.thinking_modes) ? model.thinking_modes : [];
  const chosen = (Array.isArray(selected.thinking_by_model) ? selected.thinking_by_model : []).find(
    (choice) => choice.model === model.id,
  )?.mode;
  if (chosen && modes.includes(chosen)) return chosen;
  if (model.default_thinking && modes.includes(model.default_thinking)) return model.default_thinking;
  return modes[0] || '';
});

const sendBlockReason = computed(() => {
  const selected = session.value;
  if (!selected) return 'Чат не найден';
  if (!selected.model) return 'Выберите модель перед отправкой';
  if (!currentModel.value || currentModel.value.context_limit <= 0) {
    return 'Сохранённая модель недоступна — выберите другую';
  }
  return '';
});
const canSend = computed(() => draft.value.trim().length > 0 && !sendBlockReason.value);
const canSteer = computed(() => isStreaming.value && canSend.value);
const idleDisabled = computed(() => !canSend.value || idleSending.value);

/* ---------- Workspace context targets ---------- */

const projectId = computed(() => workspace.activeProject.value?.id || '');
const projectRoot = computed(() => workspace.activeProject.value?.root_path || '');
const {
  resourcesLoading,
  references,
  mentionMatches,
  mentionVisible,
  mentionIndex,
  mentionActiveId,
  refreshMention,
  chooseMention,
  startMention,
  onMentionKey,
  dismissMention,
  pickerOpen,
  pickerQuery,
  pickerIndex,
  pickerMatches,
  openPicker,
  closePicker,
  onPickerKey,
  choosePicked,
  removeReference,
  dropActive,
  onDragOver,
  onDragLeave,
  onDrop,
  resetPanels,
} = useComposerContext({
  draft,
  inputEl,
  pickerSearchEl,
  projectId,
  projectRoot,
  sessionId: () => props.sessionId,
  updateDraft: (sessionId, text) => workspace.updateDraft(sessionId, text),
  showNotice: workspace.showNotice,
  resizeInput,
});

function beginMention() {
  settingsOpen.value = false;
  void startMention();
}

function beginPicker() {
  settingsOpen.value = false;
  openPicker();
}

/* ---------- Compaction settings popover ---------- */

const settingsOpen = ref(false);
const compactionLoading = ref(false);
const compactionSaving = ref(false);
const autoCompactLocked = computed(() => Boolean(compactionConfig.value.env_override));

async function openSettingsPanel() {
  settingsOpen.value = true;
  pickerOpen.value = false;
  if (compactionLoading.value) return;
  compactionLoading.value = true;
  try {
    await loadCompaction();
  } finally {
    compactionLoading.value = false;
  }
}

function toggleSettings() {
  if (settingsOpen.value) settingsOpen.value = false;
  else void openSettingsPanel();
}

async function setAutoCompact(enabled: boolean) {
  if (compactionLoading.value || compactionSaving.value || autoCompactLocked.value) return;
  const previous = compactEnabled.value;
  compactEnabled.value = enabled;
  compactionSaving.value = true;
  try {
    await saveCompaction();
    if (compactStatus.value.startsWith('Ошибка')) {
      compactEnabled.value = previous;
      workspace.showNotice(compactStatus.value);
    }
  } finally {
    compactionSaving.value = false;
  }
}

/* ---------- Context usage ---------- */

const context = computed(() => contextBySession.value[props.sessionId]);
const overLimit = computed(() => Boolean(context.value?.over_limit));
const isAcp = computed(() => Boolean(context.value?.is_acp));
const contextForecast = computed(() => {
  const ctx = context.value;
  if (!ctx) return 0;
  return ctx.forecast_tokens > 0 ? ctx.forecast_tokens : ctx.estimated_tokens;
});
const contextLimit = computed(() => {
  const ctx = context.value;
  if (!ctx) return 0;
  return ctx.model_limit_tokens > 0 ? ctx.model_limit_tokens : ctx.limit_tokens;
});
const nearLimit = computed(
  () => !overLimit.value && contextLimit.value > 0 && contextForecast.value / contextLimit.value >= 0.9,
);
const contextLabel = computed(() => {
  const ctx = context.value;
  if (!ctx) return (messagesBySession.value[props.sessionId] || []).length + ' msg · Контекст';
  const forecast = formatTokenCount(contextForecast.value);
  const limit = formatContextTokens(contextLimit.value);
  return limit ? `${forecast} / ${limit} tok` : `~${forecast} tok`;
});
const contextTitle = computed(() => {
  const ctx = context.value;
  if (!ctx) return 'Прогноз контекста ещё не загружен';
  const limit = contextLimit.value;
  const source =
    ctx.limit_source === 'model' ? 'окно модели' : ctx.limit_source === 'env' ? 'env-лимит' : 'лимит настроек';
  const base = `Прогноз следующей отправки: ${contextForecast.value.toLocaleString('ru-RU')}${
    limit ? ' / ' + limit.toLocaleString('ru-RU') + ' (' + source + ')' : ''
  } токенов`;
  if (overLimit.value) {
    return base + (isAcp.value ? ' · превышение: ACP управляет контекстом' : ' · превышение: отправка запустит сжатие');
  }
  if (nearLimit.value) return base + ' · близко к лимиту';
  return base;
});

/* ---------- Draft and input ---------- */

const INPUT_MAX_HEIGHT = 180;

function resizeInput() {
  const input = inputEl.value;
  if (!input) return;
  input.style.height = 'auto';
  input.style.height = Math.min(INPUT_MAX_HEIGHT, Math.max(40, input.scrollHeight)) + 'px';
}

watch(draft, () => nextTick(resizeInput));
watch(
  () => props.sessionId,
  () => {
    resetPanels();
    settingsOpen.value = false;
    nextTick(resizeInput);
  },
);
onMounted(() => nextTick(resizeInput));

function onDraftInput(event: Event) {
  const input = event.target as HTMLTextAreaElement;
  workspace.updateDraft(props.sessionId, input.value);
  resizeInput();
}

/* ---------- Slash commands and plugin actions ---------- */

const composerActions = computed(() =>
  [...pluginHost.composerActions.value].sort((a, b) => a.order - b.order || a.seq - b.seq),
);
const slashQuery = computed<string | null>(() => {
  const text = draft.value;
  if (!text.startsWith('/')) return null;
  const rest = text.slice(1);
  if (/\s/.test(rest)) return null;
  return rest.toLowerCase();
});
const slashMatches = computed(() => {
  if (slashQuery.value === null) return [];
  return [...pluginHost.slashCommands.value]
    .filter((entry) => entry.value.name.toLowerCase().startsWith(slashQuery.value!))
    .sort((a, b) => a.value.name.localeCompare(b.value.name))
    .slice(0, 8);
});
const slashDismissed = ref(false);
const slashIndex = ref(0);
const slashOpen = computed(() => slashMatches.value.length > 0 && !slashDismissed.value);

watch(slashQuery, () => {
  slashDismissed.value = false;
  slashIndex.value = 0;
});

function projectIdForActions(): string {
  return workspace.activeProject.value?.id || '';
}

async function completeCommand(entry: SlotEntry<SlashCommandContribution>) {
  workspace.updateDraft(props.sessionId, `/${entry.value.name} `);
  slashDismissed.value = true;
  await nextTick();
  const input = inputEl.value;
  if (!input) return;
  input.focus();
  input.setSelectionRange(input.value.length, input.value.length);
}

async function runCommand(entry: SlotEntry<SlashCommandContribution>, args: string) {
  if (sendBlockReason.value) {
    workspace.showNotice(sendBlockReason.value);
    return;
  }
  slashDismissed.value = true;
  const before = draft.value;
  try {
    const result = await entry.value.execute(args, {
      sessionId: props.sessionId,
      projectId: projectIdForActions(),
    });
    if (result === false) return;
    if (draft.value === before) workspace.updateDraft(props.sessionId, '');
  } catch (error) {
    workspace.showNotice(`Команда /${entry.value.name}: ${errorMessage(error)}`);
  }
}

function runAction(action: SlotEntry<ComposerActionContribution>) {
  void action.value.run({ sessionId: props.sessionId, projectId: projectIdForActions() });
}

/* ---------- Submit and keys ---------- */

let lastSteer = { text: '', at: 0 };

function submit() {
  if (!canSend.value) return;
  const text = draft.value.trim();
  if (text.startsWith('/')) {
    const match = /^\/(\S+)(?:\s+([\s\S]*))?$/.exec(text);
    const command = match && pluginHost.slashCommands.value.find((entry) => entry.value.name === match[1]);
    if (command) {
      void runCommand(command, match[2] || '');
      return;
    }
  }
  if (isStreaming.value) {
    const now = Date.now();
    if (lastSteer.text === text && now - lastSteer.at < 1200) return;
    lastSteer = { text, at: now };
    void workspace.sendChatMessage(props.sessionId, text);
    return;
  }
  if (idleSending.value) return;
  idleSending.value = true;
  void workspace.sendChatMessage(props.sessionId, text).finally(() => {
    idleSending.value = false;
  });
}

function onKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape' && settingsOpen.value) {
    event.preventDefault();
    settingsOpen.value = false;
    return;
  }
  if (event.key === 'Escape' && pickerOpen.value) {
    event.preventDefault();
    pickerOpen.value = false;
    return;
  }
  if (onMentionKey(event)) return;
  if (event.key === 'Escape' && dismissMention()) {
    event.preventDefault();
    return;
  }
  if (slashOpen.value) {
    if (event.key === 'ArrowDown') {
      event.preventDefault();
      slashIndex.value = (slashIndex.value + 1) % slashMatches.value.length;
      return;
    }
    if (event.key === 'ArrowUp') {
      event.preventDefault();
      slashIndex.value = (slashIndex.value - 1 + slashMatches.value.length) % slashMatches.value.length;
      return;
    }
    if (event.key === 'Tab' || event.key === 'Enter') {
      event.preventDefault();
      const selected = slashMatches.value[slashIndex.value];
      if (selected) void completeCommand(selected);
      return;
    }
    if (event.key === 'Escape') {
      event.preventDefault();
      slashDismissed.value = true;
      return;
    }
  }
  if (event.key === 'Enter' && !event.shiftKey) {
    event.preventDefault();
    submit();
    return;
  }
  if (event.key === 'Escape' && isStreaming.value) cancelTurn();
  if (['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(event.key)) nextTick(refreshMention);
}

function pickModel(key: string) {
  const { provider, model } = parseModelKey(key);
  if (provider && model) void workspace.updateSessionModel(props.sessionId, provider, model);
}

function pickThinking(mode: string) {
  void workspace.updateSessionThinking(props.sessionId, mode);
}

function cancelTurn() {
  void workspace.cancelTurn(props.sessionId);
}

function compact() {
  void workspace.compactSession(props.sessionId);
}

function openContext() {
  void workspace.openContextTab(props.sessionId);
}
</script>

<template>
  <div class="composer-wrap">
    <div
      class="composer-box"
      :class="{ 'drag-over': dropActive }"
      @dragover="onDragOver"
      @dragleave="onDragLeave"
      @drop="onDrop"
    >
      <div v-if="references.length" class="composer-refs" aria-label="Прикреплённый контекст">
        <span
          v-for="entry in references"
          :key="entry.resource.path"
          class="composer-ref"
          :title="entry.resource.path"
        >
          <CatIcon :name="entry.resource.kind === 'dir' ? 'folder' : 'file-code'" :size="12" />
          <span class="composer-ref-path mono">{{ entry.resource.path }}</span>
          <span class="composer-ref-kind">{{ entry.resource.kind === 'dir' ? 'папка' : 'файл' }}</span>
          <button
            type="button"
            class="composer-ref-remove"
            :aria-label="'Убрать ' + entry.resource.path"
            @click="removeReference(entry.resource.path)"
          >
            <CatIcon name="close" :size="11" />
          </button>
        </span>
      </div>

      <div class="composer-top">
        <textarea
          ref="inputEl"
          :value="draft"
          class="composer-input"
          rows="1"
          aria-label="Сообщение агенту"
          aria-autocomplete="list"
          :aria-activedescendant="mentionActiveId"
          :placeholder="
            isStreaming
              ? 'Уточни задачу на лету (Enter — направить, Esc — остановить)...'
              : 'Опиши задачу агенту (@ — контекст, Enter — отправить, Shift+Enter — перенос)...'
          "
          @input="onDraftInput"
          @keydown="onKeydown"
          @click="refreshMention"
          @select="refreshMention"
          @focus="pickerOpen = false"
        />
        <div class="composer-submit">
          <template v-if="isStreaming">
            <CatButton v-if="canSteer" variant="primary" size="sm" :title="sendBlockReason" @click="submit">
              Направить
            </CatButton>
            <CatButton variant="danger" size="sm" title="Остановить активный ход (Esc)" @click="cancelTurn">
              <CatIcon name="stop" :size="13" />
              Стоп
            </CatButton>
          </template>
          <CatButton
            v-else
            variant="primary"
            size="sm"
            :disabled="idleDisabled"
            :loading="idleSending"
            :title="sendBlockReason"
            @click="submit"
          >
            Отправить
          </CatButton>
        </div>
      </div>

      <ComposerResourceList
        v-if="mentionVisible"
        list-id="composer-mention"
        label="Контекст рабочей области"
        :resources="mentionMatches"
        :active-index="mentionIndex"
        :empty-text="resourcesLoading && !mentionMatches.length ? 'Загрузка контекста…' : 'Ничего не найдено'"
        @hover="mentionIndex = $event"
        @pick="chooseMention"
      />

      <div v-if="pickerOpen" class="composer-picker" role="dialog" aria-label="Прикрепить контекст">
        <div class="composer-picker-head">
          <input
            ref="pickerSearchEl"
            v-model="pickerQuery"
            class="composer-picker-search mono"
            type="text"
            placeholder="Файл или папка в рабочей области…"
            autocomplete="off"
            spellcheck="false"
            aria-label="Поиск файла или папки"
            @keydown="onPickerKey"
          />
          <button type="button" class="composer-ref-remove" aria-label="Закрыть" @click="closePicker">
            <CatIcon name="close" :size="12" />
          </button>
        </div>
        <ComposerResourceList
          label="Файлы и папки рабочей области"
          :resources="pickerMatches"
          :active-index="pickerIndex"
          :empty-text="resourcesLoading && !pickerMatches.length ? 'Загрузка контекста…' : 'Ничего не найдено'"
          @hover="pickerIndex = $event"
          @pick="choosePicked"
        />
      </div>

      <div v-if="settingsOpen" class="composer-settings" aria-label="Настройки выполнения">
        <div class="composer-settings-head">
          <strong>Настройки выполнения</strong>
          <button type="button" class="composer-ref-remove" aria-label="Закрыть настройки" @click="settingsOpen = false">
            <CatIcon name="close" :size="12" />
          </button>
        </div>
        <div v-if="currentModel" class="composer-settings-row">
          <span>Модель</span>
          <span class="mono">{{ modelTitle }}</span>
        </div>
        <div class="composer-settings-row">
          <span>Режим прав</span>
          <span class="mono">политика демона</span>
        </div>
        <CatSwitch
          v-if="!compactionLoading"
          :model-value="compactEnabled"
          label="Авто-сжатие контекста"
          description="Глобальная настройка: сжимать ветку при достижении порога"
          :disabled="autoCompactLocked || compactionSaving"
          @update:model-value="setAutoCompact"
        />
        <div v-else class="composer-settings-note">Загрузка настроек…</div>
        <div v-if="autoCompactLocked" class="composer-settings-note">
          Переопределено env — переключатель заблокирован.
        </div>
        <div class="composer-settings-row">
          <span>{{ isAcp ? 'ACP управляет контекстом сам' : 'Сжать контекст сейчас' }}</span>
          <CatButton v-if="!isAcp" variant="secondary" size="xs" :disabled="!context" @click="compact">
            Компакт
          </CatButton>
        </div>
      </div>

      <div v-if="sendBlockReason" class="composer-error-line mono">{{ sendBlockReason }}</div>

      <div class="composer-bottom">
        <div class="composer-tools">
          <button
            type="button"
            class="composer-tool"
            title="Прикрепить файл или папку"
            aria-label="Прикрепить файл или папку"
            @click="beginPicker"
          >
            <CatIcon name="paperclip" :size="13" />
            <span class="composer-tool-label">Файл</span>
          </button>
          <button
            type="button"
            class="composer-tool"
            title="Добавить @-ссылку на контекст"
            aria-label="Добавить @-ссылку на контекст"
            @click="beginMention"
          >
            <CatIcon name="at" :size="13" />
            <span class="composer-tool-label">Контекст</span>
          </button>
          <button
            type="button"
            class="composer-tool"
            :class="{ active: settingsOpen }"
            title="Настройки выполнения"
            aria-label="Настройки выполнения"
            @click="toggleSettings"
          >
            <CatIcon name="sliders" :size="13" />
          </button>
          <CatButton
            v-for="action in composerActions"
            :key="action.value.id"
            variant="secondary"
            size="xs"
            @click="runAction(action)"
          >
            <component :is="action.value.icon" v-if="action.value.icon" />
            {{ action.value.title }}
          </CatButton>
          <CatButton
            v-if="overLimit && !isAcp"
            variant="secondary"
            size="xs"
            class="btn-compact"
            title="Сжать контекст перед следующей отправкой"
            @click="compact"
          >
            Компакт
          </CatButton>
        </div>
        <span class="composer-spacer" />
        <span class="composer-pick">
          <SelectMenu
            class="composer-model"
            :model-value="selectedModelValue"
            :options="modelOptions"
            :disabled="!modelOptions.length"
            placeholder="Модель"
            :title="modelTitle"
            search-placeholder="Поиск по модели или провайдеру…"
            @update:model-value="pickModel"
          />
          <SelectMenu
            v-if="thinkingModes.length"
            class="composer-thinking"
            compact
            :model-value="thinkingValue"
            :options="thinkingOptions"
            placeholder="Reasoning"
            :title="'Усилие рассуждений: ' + providerLabel"
            @update:model-value="pickThinking"
          />
        </span>
        <button
          type="button"
          class="ctx-btn mono"
          :class="{ danger: overLimit, warn: nearLimit }"
          :title="contextTitle"
          @click="openContext"
        >
          {{ contextLabel }}
        </button>
      </div>
    </div>
  </div>
</template>
