<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue';
import { useWorkspace } from '../context';
import { usePluginHost } from '../plugins/context';
import type { ComposerActionContribution, SlashCommandContribution, SlotEntry } from '../plugins/types';
import { buildModelOptions } from '../modelCatalog';
import type { SelectOption } from '../SelectMenu.vue';
import SelectMenu from '../SelectMenu.vue';
import { CatBadge, CatButton, CatIcon } from '../ui';
import { modelKey, parseModelKey } from '../lib/modelKey';
import { errorMessage } from '../lib/errors';

const props = defineProps<{ sessionId: string }>();
const workspace = useWorkspace();
const pluginHost = usePluginHost();
const { drafts, streamingBySession, sessions, availableModels, providers, contextBySession, messagesBySession } =
  workspace;

const session = computed(() => sessions.value.find((item) => item.id === props.sessionId));
const draft = computed(() => drafts.value[props.sessionId] || '');
const stream = computed(() => streamingBySession.value[props.sessionId]);
const isStreaming = computed(() => Boolean(stream.value?.active));

const modelOptions = computed<SelectOption[]>(() => buildModelOptions(availableModels.value, providers.value));
const selectedModelValue = computed(() => modelKey(session.value?.provider || '', session.value?.model || ''));
const currentModel = computed(() => {
  const selected = session.value;
  if (!selected?.model) return undefined;
  return availableModels.value.find(
    (model) => model.provider === selected.provider && model.id === selected.model,
  );
});

const thinkingModes = computed(() =>
  Array.isArray(currentModel.value?.thinking_modes) ? (currentModel.value?.thinking_modes as string[]) : [],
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
const canSteer = computed(() => isStreaming.value && canSend.value);
const inputEl = ref<HTMLTextAreaElement | null>(null);

const context = computed(() => contextBySession.value[props.sessionId]);
const overLimit = computed(() => Boolean(context.value?.over_limit));
const isAcp = computed(() => Boolean(context.value?.is_acp));

const contextLabel = computed(() => {
  const ctx = context.value;
  if (!ctx) return (messagesBySession.value[props.sessionId] || []).length + ' msg · Контекст';
  const forecast = ctx.forecast_tokens > 0 ? ctx.forecast_tokens : ctx.estimated_tokens;
  const limit = ctx.model_limit_tokens > 0 ? ctx.model_limit_tokens : ctx.limit_tokens;
  return limit > 0
    ? forecast.toLocaleString('ru-RU') + ' / ' + Math.round(limit / 1000) + 'k tok'
    : '~' + forecast.toLocaleString('ru-RU') + ' tok';
});
function onDraftInput(event: Event) {
  workspace.updateDraft(props.sessionId, (event.target as HTMLTextAreaElement).value);
}

function projectId(): string {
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
      projectId: projectId(),
    });
    if (result === false) return;
    if (draft.value === before) workspace.updateDraft(props.sessionId, '');
  } catch (error) {
    workspace.showNotice(`Команда /${entry.value.name}: ${errorMessage(error)}`);
  }
}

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
  void workspace.sendChatMessage(props.sessionId, text);
}

function onKeydown(event: KeyboardEvent) {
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
}

function runAction(action: SlotEntry<ComposerActionContribution>) {
  void action.value.run({ sessionId: props.sessionId, projectId: projectId() });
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
    <div class="composer-box">
      <div class="composer-top">
        <textarea
          ref="inputEl"
          :value="draft"
          class="composer-input"
          rows="2"
          :placeholder="
            isStreaming
              ? 'Уточни задачу на лету (Enter — направить, Esc — остановить)...'
              : 'Напиши задачу агенту (Enter — отправить, Shift+Enter — перенос)...'
          "
          @input="onDraftInput"
          @keydown="onKeydown"
        />
        <template v-if="isStreaming">
          <CatButton
            v-if="canSteer"
            variant="primary"
            size="sm"
            :title="sendBlockReason"
            @click="submit"
          >
            Направить
          </CatButton>
          <CatButton variant="danger" size="sm" title="Остановить активный ход (Esc)" @click="cancelTurn">
            <CatIcon name="stop" :size="13" />
            Стоп
          </CatButton>
        </template>
        <CatButton v-else variant="primary" size="sm" :disabled="!canSend" :title="sendBlockReason" @click="submit">
          Отправить
        </CatButton>
      </div>
      <div v-if="slashOpen" class="composer-slash">
        <button
          v-for="(command, index) in slashMatches"
          :key="command.value.name"
          type="button"
          class="composer-slash-item"
          :class="{ active: index === slashIndex }"
          @mousedown.prevent="completeCommand(command)"
        >
          <span class="mono">/{{ command.value.name }}</span>
          <span class="composer-slash-desc">{{ command.value.description }}</span>
          <CatBadge v-if="command.value.source !== 'builtin:prompts'" tone="neutral">
            {{ command.value.source }}
          </CatBadge>
        </button>
      </div>
      <div class="composer-bottom">
        <span v-if="sendBlockReason" class="composer-error mono">{{ sendBlockReason }}</span>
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
          Compact
        </CatButton>
        <span class="composer-spacer" />
        <SelectMenu
          class="composer-model"
          :model-value="selectedModelValue"
          :options="modelOptions"
          :disabled="!modelOptions.length"
          placeholder="Модель"
          title="Модель и режим thinking чата"
          search-placeholder="Поиск по модели или провайдеру…"
          :trigger-hint="thinkingValue"
          @update:model-value="pickModel"
        >
          <template v-if="thinkingModes.length" #header>
            <div class="cm-header composer-thinking">
              <span class="cm-header-label">Thinking</span>
              <div class="composer-thinking-modes" role="radiogroup" aria-label="Режим thinking">
                <button
                  v-for="mode in thinkingModes"
                  :key="mode"
                  type="button"
                  class="composer-thinking-mode"
                  :class="{ active: mode === thinkingValue }"
                  :aria-pressed="mode === thinkingValue"
                  @click="pickThinking(mode)"
                >
                  {{ mode }}
                </button>
              </div>
            </div>
          </template>
        </SelectMenu>
        <button
          type="button"
          class="ctx-btn mono"
          :class="{ danger: overLimit }"
          :title="
            isAcp
              ? 'ACP управляет контекстом: превышение только предупреждает'
              : 'Прогноз следующей отправки с учётом черновика'
          "
          @click="openContext"
        >
          {{ contextLabel }}
        </button>
      </div>
    </div>
  </div>
</template>
