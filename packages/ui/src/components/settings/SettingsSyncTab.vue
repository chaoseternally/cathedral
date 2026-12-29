<script setup lang="ts">
import { t } from '../../i18n/index.ts';
import { watch } from 'vue';
import { useWorkspace } from '../../context';
import { CatButton, CatIcon, CatSwitch, CatTextarea } from '../../ui';

const workspace = useWorkspace();
const { includeSecrets, syncBundle, syncStatus, refreshExport, copySyncBundle, applyImport } = workspace;

// This tab only mounts on the sync section, so the export request happens on
// first visit instead of on every settings-icon click.
watch(includeSecrets, () => {
  void refreshExport();
});
</script>

<template>
  <div class="settings-section-head">
    <div>
      <h3>{{ t('exportImportConfiguration') }}</h3>
      <p class="settings-sub">{{ t('transferSettingsAndRolesToAnother') }}</p>
    </div>
  </div>

  <CatSwitch
    v-model="includeSecrets"
    :label="t('includeAPIKeysAndOAuthTokens')"
    :description="t('warningThisStringWillContainDecrypted')"
  />

  <CatTextarea v-model="syncBundle" :rows="5" mono />

  <div class="card-actions">
    <CatButton variant="secondary" size="sm" @click="copySyncBundle">
      <CatIcon name="copy" :size="13" />
      {{ t('copyString') }}
    </CatButton>
    <CatButton
      variant="primary"
      size="sm"
      :disabled="!syncBundle.trim()"
      @click="applyImport"
    >
      {{ t('import') }}
    </CatButton>
    <span v-if="syncStatus" class="settings-status-ok">{{ syncStatus }}</span>
  </div>
</template>

<style scoped>
.settings-status-ok {
  margin-left: auto;
  font-size: var(--ds-text-sm);
  color: var(--ds-ok);
}
</style>
