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
    <h3>{{ t('language') }}</h3>
    <CatTabs :aria-label="t('language')" :model-value="locale" :items="languages" variant="segmented" @update:model-value="setLocale" />
  </div>
  <div class="settings-section-head">
    <div>
      <h3>{{ t('interfacePalette') }}</h3>
    </div>
    <CatButton variant="secondary" size="sm" @click="openDesignSystem">
      <CatIcon name="layers" :size="13" />
      {{ t('openDesignSystem') }}
    </CatButton>
  </div>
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
  <div class="settings-section-head">
    <div>
      <h3>{{ t('interfaceDensity') }}</h3>
      <p class="settings-sub">{{ t('compactModeReducesTheHeightOf') }}</p>
    </div>
  </div>
  <CatTabs :model-value="density" :items="densityOptions" variant="segmented" @update:model-value="updateDensity" />
</template>
