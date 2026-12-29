<script setup lang="ts">
import { computed } from 'vue';
import { locale, setLocale, t } from '../../i18n/index.ts';
import { useWorkspace } from '../../context';
import { CatButton, CatIcon, CatTabs } from '../../ui';
import type { CatTabItem } from '../../ui/CatTabs.vue';

const workspace = useWorkspace();
const { theme, themes, applyTheme, density, applyDensity, openDesignSystem } = workspace;
const languages = [{ id: 'en', label: 'English' }, { id: 'ru', label: 'Русский' }];
const densityOptions = computed<CatTabItem[]>(() => [
  { id: 'default', label: t('default') },
  { id: 'compact', label: t('compact') },
]);

function updateDensity(value: string) {
  if (value === 'default' || value === 'compact') applyDensity(value);
}
</script>

<template>
  <div class="settings-section-head">
    <div>
      <h3>{{ t('appearance') }}</h3>
      <p class="settings-sub">{{ t('interfacePalette') }}</p>
    </div>
    <CatButton variant="ghost" size="sm" @click="openDesignSystem">
      <CatIcon name="layers" :size="13" />
      {{ t('openDesignSystem') }}
    </CatButton>
  </div>

  <div class="theme-setting-row">
    <div class="theme-setting-copy">
      <span class="theme-setting-label">{{ t('language') }}</span>
    </div>
    <CatTabs :aria-label="t('language')" :model-value="locale" :items="languages" variant="segmented" @update:model-value="setLocale" />
  </div>

  <div class="theme-setting-row">
    <div class="theme-setting-copy">
      <span class="theme-setting-label">{{ t('interfaceDensity') }}</span>
      <span class="settings-sub">{{ t('compactModeReducesTheHeightOf') }}</span>
    </div>
    <CatTabs :model-value="density" :items="densityOptions" variant="segmented" @update:model-value="updateDensity" />
  </div>

  <div class="theme-section">
    <span class="theme-setting-label">{{ t('interfacePalette') }}</span>
    <div class="theme-grid">
      <button
        v-for="option in themes"
        :key="option.id"
        type="button"
        class="theme-opt"
        :class="{ active: theme === option.id }"
        :aria-pressed="theme === option.id"
        @click="applyTheme(option.id)"
      >
        <span>{{ option.name }}</span>
        <span class="sw-dots">
          <span v-for="(color, idx) in option.swatches" :key="`${idx}-${color}`" class="sw-dot" :style="{ background: color }" />
        </span>
      </button>
    </div>
  </div>
</template>

<style scoped>
.theme-setting-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 10px 16px;
  padding: 2px 0;
}

.theme-setting-copy {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.theme-setting-label {
  font-size: var(--ds-text-sm);
  font-weight: 500;
  color: var(--ds-text);
}

.theme-section {
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding-top: 12px;
  border-top: 1px solid var(--ds-border-subtle);
}
</style>
