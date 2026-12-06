<script setup lang="ts">
import { computed, onMounted, ref } from 'vue';
import { api } from '../../api';
import { useWorkspace } from '../../context';
import { usePluginHost, usePluginLoader } from '../../plugins/context';
import type { PluginInfo } from '../../types';
import { CatBadge, CatCallout, CatEmptyState, CatSwitch } from '../../ui';

const workspace = useWorkspace();
const pluginHost = usePluginHost();
const loader = usePluginLoader();
const { activeProject } = workspace;

const busy = ref('');
const status = ref('');
const plugins = computed(() => loader.plugins.value);
const conflicts = pluginHost.overrideConflicts;
const projectId = computed(() => activeProject.value?.id || '');

onMounted(() => {
  void loader.sync();
});

async function toggle(info: PluginInfo, enabled: boolean) {
  busy.value = info.id;
  status.value = '';
  try {
    await api.setPluginEnabled(info.id, enabled, projectId.value);
    await loader.sync();
    status.value = `${info.name}: ${enabled ? 'включён' : 'выключен'}`;
  } catch (error) {
    status.value = error instanceof Error ? error.message : String(error);
  } finally {
    busy.value = '';
  }
}

function errorFor(info: PluginInfo): string {
  return info.error_text || loader.runtimeErrors.value[info.id] || '';
}
</script>

<template>
  <div class="settings-section-head">
    <div>
      <h3>Плагины</h3>
      <p class="settings-sub">
        UI-плагины — доверенный код: они делят DOM и JS-контекст приложения. Новые плагины по
        умолчанию выключены.
      </p>
    </div>
  </div>

  <CatCallout v-if="conflicts.length" tone="warn" title="Конфликт переопределений">
    <div v-for="conflict in conflicts" :key="conflict.id" class="mono">
      {{ conflict.id }}: {{ conflict.plugin_ids.join(', ') }}
    </div>
  </CatCallout>

  <CatCallout v-if="loader.lastError.value" tone="err" title="Не удалось загрузить список">
    {{ loader.lastError.value }}
  </CatCallout>

  <CatEmptyState
    v-if="!plugins.length"
    icon="layers"
    title="Плагины не найдены"
    description="Добавьте plugin.json в .cathedral/plugins/<id>/ или ~/.cathedral/plugins/<id>/."
  />

  <div v-else class="provider-card">
    <div v-for="info in plugins" :key="info.id" class="plugin-row">
      <div class="plugin-row-main">
        <div class="plugin-title">
          <strong>{{ info.name }}</strong>
          <span class="mono plugin-id">{{ info.id }}</span>
          <CatBadge :tone="info.source === 'project' ? 'accent' : 'neutral'">{{ info.source }}</CatBadge>
          <CatBadge v-if="info.shell_override" tone="warn">shell override</CatBadge>
          <CatBadge v-if="info.api_version !== 1" tone="err">api v{{ info.api_version }}</CatBadge>
        </div>
        <div v-if="info.description" class="settings-sub">{{ info.description }}</div>
        <div class="plugin-meta mono">
          v{{ info.version }}
          <template v-if="info.capabilities.length"> · {{ info.capabilities.join(' · ') }}</template>
        </div>
        <div v-if="errorFor(info)" class="plugin-error mono">{{ errorFor(info) }}</div>
      </div>
      <CatSwitch
        :model-value="info.enabled"
        :disabled="Boolean(info.error_text) || busy === info.id"
        :label="info.enabled ? 'Включён' : 'Выключен'"
        @update:model-value="(value: boolean) => toggle(info, value)"
      />
    </div>
  </div>

  <div v-if="status" class="sec-row">
    <span>{{ status }}</span>
    <span class="mono">{{ loader.loading.value ? 'синхронизация…' : '' }}</span>
  </div>
</template>

<style scoped>
.plugin-row {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 16px;
  padding: 12px 0;
  border-bottom: 1px solid var(--ds-border);
}

.plugin-row:last-child {
  border-bottom: 0;
}

.plugin-row-main {
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 0;
}

.plugin-title {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
}

.plugin-id,
.plugin-meta {
  color: var(--ds-text-dim);
  font-size: var(--ds-text-xs);
}

.plugin-error {
  color: var(--ds-err);
  font-size: var(--ds-text-xs);
  word-break: break-word;
}
</style>
