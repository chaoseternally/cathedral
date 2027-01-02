<script setup lang="ts">
import { defineAsyncComponent, onBeforeUnmount, onMounted, ref } from 'vue';
import { CatTooltipHost } from './ui';

const App = defineAsyncComponent(() => import('./App.vue'));
const DesignSystemPage = defineAsyncComponent(() => import('./design-system/DesignSystemPage.vue'));

function isDesignSystemRoute(): boolean {
  const params = new URLSearchParams(window.location.search);
  if (params.has('design-system')) return true;
  const hash = window.location.hash.replace(/^#\/?/, '').toLowerCase();
  return hash === 'design-system';
}

const showDesignSystem = ref(isDesignSystemRoute());

function syncRoute() {
  showDesignSystem.value = isDesignSystemRoute();
}

onMounted(() => {
  window.addEventListener('hashchange', syncRoute);
  window.addEventListener('popstate', syncRoute);
});

onBeforeUnmount(() => {
  window.removeEventListener('hashchange', syncRoute);
  window.removeEventListener('popstate', syncRoute);
});
</script>

<template>
  <DesignSystemPage v-if="showDesignSystem" />
  <App v-else />
  <CatTooltipHost />
</template>
