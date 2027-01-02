<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import { t } from '../../i18n/index.ts';
import { useWorkspace } from '../../context';
import SelectMenu from '../../SelectMenu.vue';
import { CatButton } from '../../ui';

const workspace = useWorkspace();
const {
  defaultModelKey,
  defaultModelOptions,
  defaultThinking,
  defaultThinkingOptions,
  defaultSaving,
  defaultStatus,
  availableModels,
  saveDefaultModel,
} = workspace;

const savedModelKey = ref(defaultModelKey.value);
const savedThinking = ref(defaultThinking.value);
const isDirty = computed(
  () => defaultModelKey.value !== savedModelKey.value || defaultThinking.value !== savedThinking.value,
);

watch(
  () => [defaultModelKey.value, defaultThinking.value] as const,
  () => {
    if (!defaultModelKey.value && defaultThinking.value) {
      defaultThinking.value = '';
    }
  },
);

async function onSave() {
  await saveDefaultModel();
  if (!defaultStatus.value.startsWith(t('saveFailed'))) {
    savedModelKey.value = defaultModelKey.value;
    savedThinking.value = defaultThinking.value;
  }
}
</script>

<template>
  <div class="settings-section-head">
    <div>
      <h3>{{ t('chat') }}</h3>
      <p class="settings-sub">{{ t('defaultModelForNewChatsExisting') }}</p>
    </div>
  </div>

  <div class="field-label">
    <span>{{ t('defaultModelForNewChats') }}</span>
    <div class="chat-model-row">
      <div class="chat-model-select">
        <SelectMenu
          v-model="defaultModelKey"
          :options="defaultModelOptions"
          :placeholder="t('unsetChooseAModelInEach')"
          :search-placeholder="t('searchByModelOrProvider')"
          :title="t('defaultModelForNewChats')"
        />
      </div>
      <div v-if="defaultThinkingOptions.length > 0" class="chat-thinking-select">
        <SelectMenu
          v-model="defaultThinking"
          :options="defaultThinkingOptions"
          :placeholder="t('defaultThinkingAuto')"
          :title="t('defaultThinkingForNewChats')"
          :searchable="false"
        />
      </div>
      <CatButton
        :variant="isDirty ? 'primary' : 'secondary'"
        size="sm"
        :disabled="!isDirty || defaultSaving"
        :loading="defaultSaving"
        @click="onSave"
      >
        {{ t('save') }}
      </CatButton>
    </div>
    <span v-if="defaultStatus" class="settings-status-ok">{{ defaultStatus }}</span>
  </div>

  <p class="settings-sub">
    {{ t('modelsComeFromConnectedProviders') }}{{ availableModels.length }}{{ t('withoutADefaultTheModelSelector') }}
  </p>
</template>

<style scoped>
.chat-model-row {
  display: flex;
  align-items: center;
  gap: 8px;
}

.chat-model-select {
  flex: 1 1 auto;
  min-width: 0;
}

.chat-thinking-select {
  width: 176px;
  flex: 0 0 auto;
}

.settings-status-ok {
  font-size: var(--ds-text-xs);
  color: var(--ds-ok);
}
</style>
