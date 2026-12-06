<script setup lang="ts">
import { computed, onMounted, ref } from 'vue';
import { api } from '../../api';
import { useWorkspace } from '../../context';
import { usePluginHost, usePluginLoader } from '../../plugins/context';
import type { PluginInfo, PluginPortBinding } from '../../types';
import { CatBadge, CatCallout, CatEmptyState, CatSwitch } from '../../ui';

const workspace = useWorkspace();
const pluginHost = usePluginHost();
const loader = usePluginLoader();
const { activeProject } = workspace;

const busy = ref('');
const status = ref('');
const plugins = computed(() => loader.plugins.value);
const uiConflicts = pluginHost.overrideConflicts;
const coreConflicts = computed(() => loader.conflicts.value ?? []);
const projectId = computed(() => activeProject.value?.id || '');

const WARN_CAPABILITIES = ['core_override', 'shell', 'fs_write', 'net'];
const CONFIRM_CAPABILITIES = ['core_override', 'shell'];

function coreStatus(info: PluginInfo): string {
  return typeof info.core_status === 'string' && info.core_status ? info.core_status : 'stopped';
}

function coreTone(info: PluginInfo): 'ok' | 'err' | 'neutral' {
  const status = coreStatus(info);
  if (status === 'running') return 'ok';
  if (status === 'error') return 'err';
  return 'neutral';
}

function portLabel(port: PluginPortBinding): string {
  const target = port.tool_name ? `${port.port}:${port.tool_name}` : port.port;
  return `${target} · ${port.mode}${port.priority ? ` · #${port.priority}` : ''}`;
}

function corePorts(info: PluginInfo): string[] {
  const ports = Array.isArray(info.core_ports) ? info.core_ports : [];
  return ports.map(portLabel);
}

function warnCapabilities(info: PluginInfo): string[] {
  return (Array.isArray(info.capabilities) ? info.capabilities : []).filter((capability) =>
    WARN_CAPABILITIES.includes(capability),
  );
}

function requiresConfirmation(info: PluginInfo, enabled: boolean): boolean {
  if (!enabled) return false;
  return (Array.isArray(info.capabilities) ? info.capabilities : []).some((capability) =>
    CONFIRM_CAPABILITIES.includes(capability),
  );
}

onMounted(() => {
  void loader.sync();
});

async function toggle(info: PluginInfo, enabled: boolean) {
  if (requiresConfirmation(info, enabled)) {
    const requested = warnCapabilities(info).join(', ') || 'shell';
    if (!window.confirm(`Плагин «${info.name}» запрашивает права: ${requested}. Включить?`)) return;
  }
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

  <CatCallout v-if="uiConflicts.length" tone="warn" title="Конфликт UI-переопределений">
    <div v-for="conflict in uiConflicts" :key="conflict.id" class="mono">
      {{ conflict.id }}: {{ conflict.plugin_ids.join(', ') }}
    </div>
  </CatCallout>

  <CatCallout v-if="coreConflicts.length" tone="warn" title="Конфликт ядровых портов">
    <div v-for="conflict in coreConflicts" :key="conflict.port" class="mono">
      {{ conflict.port }} → {{ conflict.winner_id }}: {{ conflict.plugin_ids.join(', ') }}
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
          <CatBadge v-if="info.has_core" :tone="coreTone(info)">core: {{ coreStatus(info) }}</CatBadge>
          <CatBadge v-for="capability in warnCapabilities(info)" :key="capability" tone="warn">
            {{ capability }}
          </CatBadge>
          <CatBadge v-if="info.api_version !== 1" tone="err">api v{{ info.api_version }}</CatBadge>
        </div>
        <div v-if="info.description" class="settings-sub">{{ info.description }}</div>
        <div class="plugin-meta mono">
          v{{ info.version }}
          <template v-if="info.capabilities.length"> · {{ info.capabilities.join(' · ') }}</template>
        </div>
        <div v-if="info.has_core" class="plugin-ports mono">
          <span>Порты:</span>
          <span v-if="!corePorts(info).length">—</span>
          <span v-for="port in corePorts(info)" :key="port">{{ port }}</span>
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

.plugin-ports {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  color: var(--ds-text-dim);
  font-size: var(--ds-text-xs);
}

.plugin-error {
  color: var(--ds-err);
  font-size: var(--ds-text-xs);
  word-break: break-word;
}
</style>
