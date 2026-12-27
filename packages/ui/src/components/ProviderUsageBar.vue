<script setup lang="ts">
import { localizeUsageWindowLabel, t } from '../i18n/index.ts';
import { computed } from 'vue';
import { formatResetCountdown, usagePaceTone, useProviderUsage } from '../composables/useProviderUsage';
import { buildUsageBarItems } from '../providerUsagePrefs.ts';
import UsageMeter from './UsageMeter.vue';

const { usageList, usagePrefs, nowSec } = useProviderUsage();

const readyItems = computed(() =>
  buildUsageBarItems(usageList.value, usagePrefs.value, nowSec.value, {
    formatResetCountdown,
    usagePaceTone,
    localizeWindowLabel: localizeUsageWindowLabel,
    remainingText: t('remaining'),
    resetInText: t('resetIn'),
  }),
);
</script>

<template>
  <div v-if="readyItems.length" class="provider-usage-bar">
    <span v-for="item in readyItems" :key="item.provider" class="provider-usage-chip" :title="item.tooltip">
      <UsageMeter
        :label="item.label"
        :remaining="item.remaining"
        :countdown="item.countdown"
        :tone="item.tone"
        compact
      />
    </span>
  </div>
</template>

<style scoped>
.provider-usage-bar {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  max-width: 100%;
  overflow-x: auto;
  overflow-y: hidden;
  scrollbar-width: none;
}

.provider-usage-bar::-webkit-scrollbar {
  display: none;
}

.provider-usage-chip {
  display: inline-flex;
  align-items: center;
  flex: none;
}

@media (max-width: 720px) {
  .provider-usage-bar {
    display: none;
  }
}
</style>
