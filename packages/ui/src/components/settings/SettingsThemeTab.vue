<script setup lang="ts">
import { useWorkspace } from '../../context';
import { CatButton, CatIcon } from '../../ui';

const workspace = useWorkspace();
const { theme, themes, applyTheme, openDesignSystem } = workspace;
</script>

<template>
  <div class="settings-section-head">
    <div>
      <h3>Палитра интерфейса</h3>
      <p class="settings-sub">Две фирменные темы Cathedral, оптимизированные под матовый экран ThinkPad T440.</p>
    </div>
    <CatButton variant="secondary" size="sm" @click="openDesignSystem">
      <CatIcon name="layers" :size="13" />
      Открыть Design System
    </CatButton>
  </div>
  <div class="theme-grid">
    <button
      v-for="option in themes"
      :key="option.id"
      type="button"
      class="theme-opt"
      :class="{ active: theme === option.id }"
      @click="applyTheme(option.id)"
    >
      <span>{{ option.name }}</span>
      <span class="sw-dots">
        <span v-for="color in option.swatches" :key="color" class="sw-dot" :style="{ background: color }" />
      </span>
    </button>
  </div>
</template>
