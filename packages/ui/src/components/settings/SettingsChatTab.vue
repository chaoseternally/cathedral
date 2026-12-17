<script setup lang="ts">
import { t } from '../../i18n/index.ts';
import { useWorkspace } from '../../context';
import SelectMenu from '../../SelectMenu.vue';
import { CatButton } from '../../ui';

const workspace = useWorkspace();
const { defaultModelKey, defaultModelOptions, defaultSaving, defaultStatus, availableModels, saveDefaultModel } =
  workspace;
</script>

<template>
  <div class="settings-section-head">
    <div>
      <h3>{{ t('chat') }}</h3>
      <p class="settings-sub">{{ t('defaultModelForNewChatsExisting') }}</p>
    </div>
  </div>

  <label class="field-label">
    <span>{{ t('defaultModelForNewChats') }}</span>
    <SelectMenu
      v-model="defaultModelKey"
      :options="defaultModelOptions"
      :placeholder="t('unsetChooseAModelInEach')"
      :search-placeholder="t('searchByModelOrProvider')"
      :title="t('defaultModelForNewChats')"
    />
  </label>

  <div class="card-actions">
    <CatButton variant="primary" size="sm" :loading="defaultSaving" @click="saveDefaultModel">{{ t('save') }}</CatButton>
    <span v-if="defaultStatus" class="settings-status-ok">{{ defaultStatus }}</span>
  </div>

  <p class="settings-sub">
    {{ t('modelsComeFromConnectedProviders') }}{{ availableModels.length }}{{ t('withoutADefaultTheModelSelector') }}
  </p>
</template>

<style scoped>
.settings-status-ok {
  margin-left: auto;
  font-size: var(--ds-text-sm);
  color: var(--ds-ok);
}
</style>
