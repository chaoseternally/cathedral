<script setup lang="ts">
import { t } from '../i18n/index.ts';
import { computed, ref, watch } from 'vue';
import { useWorkspace } from '../context';
import { pluginAskConfirmValue } from '../pluginJobs';
import { CatButton, CatInput, CatModal } from '../ui';

const workspace = useWorkspace();
const { pendingPluginAsk, resolvePluginAsk } = workspace;

const entered = ref('');
const selected = ref('');
const submitting = ref(false);

const ask = computed(() => pendingPluginAsk.value);
const title = computed(() => ask.value?.title || t('pluginRequest'));
const subtitle = computed(() => (ask.value?.plugin_id ? `${t('plugin')} ${ask.value.plugin_id}` : ''));

watch(
  () => ask.value?.ask_id,
  () => {
    submitting.value = false;
    entered.value = ask.value?.default_value || '';
    selected.value = ask.value?.default_value || ask.value?.options[0] || '';
  },
  { immediate: true },
);

async function answer(cancelled: boolean, value: string) {
  if (submitting.value) return;
  submitting.value = true;
  try {
    await resolvePluginAsk({ cancelled, value });
  } finally {
    submitting.value = false;
  }
}

function onConfirm() {
  if (!ask.value) return;
  void answer(false, pluginAskConfirmValue(ask.value));
}

function onSubmitText() {
  void answer(false, entered.value);
}

function onSubmitSelect() {
  void answer(false, selected.value);
}

function onCancel() {
  void answer(true, '');
}
</script>

<template>
  <CatModal
    :open="!!ask"
    :title="title"
    :subtitle="subtitle"
    size="sm"
    @close="onCancel"
  >
    <div v-if="ask">
      <p v-if="ask.message" class="plugin-ask-message">{{ ask.message }}</p>

      <CatInput
        v-if="ask.kind === 'text'"
        v-model="entered"
        :aria-label="t('replyToPlugin')"
        :placeholder="t('enterReply')"
        @keydown.enter.prevent="onSubmitText"
      />

      <div v-else-if="ask.kind === 'select'" class="plugin-ask-options" role="radiogroup" :aria-label="t('answerOptions')">
        <label
          v-for="option in ask.options"
          :key="option"
          class="plugin-ask-option"
          :class="{ 'is-selected': selected === option }"
        >
          <input v-model="selected" type="radio" name="plugin-ask-option" :value="option" />
          <span>{{ option }}</span>
        </label>
      </div>

      <p v-else class="plugin-ask-message">{{ t('pluginRequestsConfirmation') }}</p>
    </div>

    <template #footer>
      <CatButton variant="ghost" size="sm" :disabled="submitting" @click="onCancel">{{ t('cancel') }}</CatButton>
      <CatButton
        v-if="ask?.kind === 'text'"
        variant="primary"
        size="sm"
        :disabled="submitting"
        @click="onSubmitText"
      >
        {{ t('reply') }}
      </CatButton>
      <CatButton
        v-else-if="ask?.kind === 'select'"
        variant="primary"
        size="sm"
        :disabled="submitting || !selected"
        @click="onSubmitSelect"
      >
        {{ t('choose') }}
      </CatButton>
      <CatButton v-else variant="primary" size="sm" :disabled="submitting" @click="onConfirm">
        {{ t('confirm') }}
      </CatButton>
    </template>
  </CatModal>
</template>

<style scoped>
.plugin-ask-message {
  margin: 0 0 10px;
  color: var(--ds-text);
  font-size: var(--ds-text-base);
  line-height: 1.5;
  white-space: pre-wrap;
  word-break: break-word;
}

.plugin-ask-options {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.plugin-ask-option {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 10px;
  border: 1px solid transparent;
  border-radius: var(--ds-radius-md);
  background: var(--ds-bg-panel);
  color: var(--ds-text);
  font-size: var(--ds-text-base);
  cursor: pointer;
  transition: background-color var(--ds-dur-fast) var(--ds-ease), border-color var(--ds-dur-fast) var(--ds-ease);
}

.plugin-ask-option input[type='radio'] {
  accent-color: var(--ds-accent);
}

.plugin-ask-option:hover {
  background: var(--ds-bg-hover);
}

.plugin-ask-option.is-selected {
  background: var(--ds-bg-active);
  border-color: var(--ds-border-subtle);
}
</style>
