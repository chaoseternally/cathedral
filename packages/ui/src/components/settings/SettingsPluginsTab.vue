<script setup lang="ts">
import { computed, onMounted, ref } from 'vue';
import { api } from '../../api';
import { useWorkspace } from '../../context';
import { usePluginHost, usePluginLoader } from '../../plugins/context';
import {
  cascadeDisableMessage,
  dependentsOf,
  enableDependenciesMessage,
  planPluginToggle,
  requiresOf,
  sortPluginsForSettings,
  sourceLabel,
  sourceTone,
} from '../../plugins/pluginSettings';
import type { ExtendedPluginInfo, PluginInfo, PluginPortBinding } from '../../types';
import { CatBadge, CatCallout, CatEmptyState, CatIcon, CatSwitch } from '../../ui';

const workspace = useWorkspace();
const pluginHost = usePluginHost();
const loader = usePluginLoader();
const { activeProject } = workspace;

const busy = ref('');
const status = ref('');
const expandedIds = ref<Record<string, boolean>>({});
const plugins = computed(() => sortPluginsForSettings(loader.plugins.value));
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

async function toggle(info: ExtendedPluginInfo, enabled: boolean) {
  if (requiresConfirmation(info, enabled)) {
    const requested = warnCapabilities(info).join(', ') || 'shell';
    if (!window.confirm(`Плагин «${info.name}» запрашивает права: ${requested}. Включить?`)) return;
  }
  const plan = planPluginToggle(info, enabled, loader.plugins.value);
  let enableDependencies = false;
  if (plan.action === 'confirm-cascade') {
    if (!window.confirm(cascadeDisableMessage(info, plan.dependents))) return;
  } else if (plan.action === 'confirm-enable-dependencies') {
    if (!window.confirm(enableDependenciesMessage(info, plan.missing))) return;
    enableDependencies = true;
  }
  busy.value = info.id;
  status.value = '';
  try {
    const result = await api.setPluginEnabled(
      info.id,
      enabled,
      projectId.value,
      enableDependencies ? { enable_dependencies: true } : undefined,
    );
    await loader.sync();
    const cascaded =
      !enabled && Array.isArray(result.cascaded_disabled) && result.cascaded_disabled.length
        ? ` (также выключены: ${result.cascaded_disabled.join(', ')})`
        : '';
    status.value = `${info.name}: ${enabled ? 'включён' : 'выключен'}${cascaded}`;
  } catch (error) {
    // A daemon that rejects a missing dependency (without
    // `enable_dependencies`) answers with the reason; show it verbatim.
    status.value = error instanceof Error ? error.message : String(error);
  } finally {
    busy.value = '';
  }
}

function errorFor(info: PluginInfo): string {
  return info.error_text || loader.runtimeErrors.value[info.id] || '';
}

function isExpanded(id: string): boolean {
  return Boolean(expandedIds.value[id]);
}

function toggleDetails(id: string) {
  expandedIds.value = {
    ...expandedIds.value,
    [id]: !expandedIds.value[id],
  };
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

  <div v-else class="plugins-list">
    <div
      v-for="info in plugins"
      :key="info.id"
      class="plugin-row"
      :class="{ 'is-expanded': isExpanded(info.id) }"
    >
      <div class="plugin-row-head">
        <button
          type="button"
          class="plugin-toggle"
          :aria-expanded="isExpanded(info.id)"
          @click="toggleDetails(info.id)"
        >
          <CatIcon
            :name="isExpanded(info.id) ? 'chevron-down' : 'chevron-right'"
            :size="12"
            class="plugin-chev"
            aria-hidden="true"
          />
          <span class="plugin-summary">
            <span class="plugin-title">
              <strong class="plugin-name">{{ info.name }}</strong>
              <CatBadge :tone="sourceTone(info.source)">{{ sourceLabel(info.source) }}</CatBadge>
              <CatBadge v-for="capability in warnCapabilities(info)" :key="capability" tone="warn">
                {{ capability }}
              </CatBadge>
              <CatBadge v-if="info.shell_override" tone="warn">shell override</CatBadge>
              <CatBadge v-if="info.api_version !== 1" tone="err">api v{{ info.api_version }}</CatBadge>
            </span>
            <span v-if="info.description" class="plugin-desc">{{ info.description }}</span>
          </span>
        </button>
        <CatSwitch
          class="plugin-switch"
          :model-value="info.enabled"
          :disabled="Boolean(info.error_text) || busy === info.id"
          :aria-label="`${info.name}: ${info.enabled ? 'включён' : 'выключен'}`"
          :title="info.enabled ? 'Выключить' : 'Включить'"
          @update:model-value="(value: boolean) => toggle(info, value)"
        />
      </div>
      <div v-if="errorFor(info)" class="plugin-error mono">{{ errorFor(info) }}</div>
      <div v-show="isExpanded(info.id)" class="plugin-details">
        <div class="plugin-detail-row">
          <span class="plugin-detail-label">ID</span>
          <span class="mono plugin-detail-value">{{ info.id }}</span>
        </div>
        <div class="plugin-detail-row">
          <span class="plugin-detail-label">Версия</span>
          <span class="mono plugin-detail-value">v{{ info.version }}</span>
        </div>
        <div v-if="info.has_core" class="plugin-detail-row">
          <span class="plugin-detail-label">Core</span>
          <CatBadge :tone="coreTone(info)">{{ coreStatus(info) }}</CatBadge>
        </div>
        <div v-if="info.capabilities.length" class="plugin-detail-row">
          <span class="plugin-detail-label">Права</span>
          <span class="mono plugin-detail-value">{{ info.capabilities.join(' · ') }}</span>
        </div>
        <div v-if="requiresOf(info).length" class="plugin-detail-row">
          <span class="plugin-detail-label">Требует</span>
          <span class="plugin-detail-chips">
            <CatBadge v-for="req in requiresOf(info)" :key="req" tone="info">{{ req }}</CatBadge>
          </span>
        </div>
        <div v-if="dependentsOf(info).length" class="plugin-detail-row">
          <span class="plugin-detail-label">Нужен для</span>
          <span class="plugin-detail-chips">
            <CatBadge v-for="dep in dependentsOf(info)" :key="dep" tone="neutral">{{ dep }}</CatBadge>
          </span>
        </div>
        <div v-if="info.has_core && corePorts(info).length" class="plugin-detail-row">
          <span class="plugin-detail-label">Порты</span>
          <span class="mono plugin-detail-value">{{ corePorts(info).join(' · ') }}</span>
        </div>
      </div>
    </div>
  </div>

  <div v-if="status" class="sec-row">
    <span>{{ status }}</span>
    <span class="mono">{{ loader.loading.value ? 'синхронизация…' : '' }}</span>
  </div>
</template>

<style scoped>
.plugins-list {
  display: flex;
  flex-direction: column;
  border: 1px solid var(--ds-border);
  border-radius: var(--ds-radius-md);
  background: var(--ds-bg-panel);
  overflow: hidden;
}

.plugin-row {
  display: flex;
  flex-direction: column;
  border-bottom: 1px solid var(--ds-border-subtle);
}

.plugin-row:last-child {
  border-bottom: 0;
}

.plugin-row-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 9px 12px;
  transition: background-color var(--ds-dur-fast) var(--ds-ease);
}

.plugin-row-head:hover {
  background: var(--ds-bg-elev);
}

.plugin-toggle {
  display: flex;
  align-items: center;
  gap: 8px;
  flex: 1;
  min-width: 0;
  padding: 0;
  border: 0;
  background: transparent;
  color: inherit;
  text-align: left;
  cursor: pointer;
}

.plugin-chev {
  flex: none;
  color: var(--ds-text-dim);
}

.plugin-summary {
  display: flex;
  flex-direction: column;
  gap: 2px;
  flex: 1;
  min-width: 0;
}

.plugin-title {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}

.plugin-name {
  font-size: var(--ds-text-sm);
  font-weight: 600;
  color: var(--ds-text);
}

.plugin-desc {
  font-size: var(--ds-text-xs);
  color: var(--ds-text-dim);
  line-height: 1.4;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.plugin-row.is-expanded .plugin-desc {
  white-space: normal;
}

.plugin-switch {
  flex: none;
}

.plugin-details {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 8px 12px 10px 32px;
  border-top: 1px solid var(--ds-border-subtle);
  background: var(--ds-bg-elev);
}

.plugin-detail-row {
  display: flex;
  align-items: center;
  gap: 10px;
  font-size: var(--ds-text-xs);
  min-width: 0;
}

.plugin-detail-label {
  flex: none;
  width: 72px;
  color: var(--ds-text-dim);
}

.plugin-detail-value {
  color: var(--ds-text-muted);
  word-break: break-word;
  min-width: 0;
}

.plugin-detail-chips {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  min-width: 0;
}

.plugin-error {
  padding: 0 12px 8px 32px;
  color: var(--ds-err);
  font-size: var(--ds-text-xs);
  word-break: break-word;
}
</style>
