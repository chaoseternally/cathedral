<script setup lang="ts">
import { computed } from 'vue';
import { useWorkspace } from '../context';
import { buildModelOptions } from '../modelCatalog';
import type { SelectOption } from '../SelectMenu.vue';
import SelectMenu from '../SelectMenu.vue';
import { CatButton, CatIcon } from '../ui';
import { modelKey, parseModelKey } from '../lib/modelKey';

const props = defineProps<{ sessionId: string }>();
const workspace = useWorkspace();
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

const thinkingOptions = computed<SelectOption[]>(() => {
  const modes = currentModel.value?.thinking_modes;
  return Array.isArray(modes) ? modes.map((mode) => ({ value: mode, label: mode })) : [];
});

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

function submit() {
  if (!canSend.value) return;
  void workspace.sendChatMessage(props.sessionId, draft.value.trim());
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
          :value="draft"
          class="composer-input"
          rows="2"
          :placeholder="
            isStreaming
              ? 'Уточни задачу на лету (Enter — направить, Esc — остановить)...'
              : 'Напиши задачу агенту (Enter — отправить, Shift+Enter — перенос)...'
          "
          @input="onDraftInput"
          @keydown.enter.exact.prevent="submit"
          @keydown.esc="isStreaming && cancelTurn()"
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
      <div class="composer-bottom">
        <SelectMenu
          class="composer-model"
          :model-value="selectedModelValue"
          :options="modelOptions"
          :disabled="!modelOptions.length"
          placeholder="Выберите модель"
          title="Модель чата"
          search-placeholder="Поиск по модели или провайдеру…"
          @update:model-value="pickModel"
        />
        <SelectMenu
          v-if="thinkingOptions.length"
          class="composer-thinking"
          compact
          :model-value="thinkingValue"
          :options="thinkingOptions"
          placeholder="thinking"
          title="Режим thinking"
          @update:model-value="pickThinking"
        />
        <span v-if="sendBlockReason" class="composer-error mono">{{ sendBlockReason }}</span>
        <span class="composer-spacer" />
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
