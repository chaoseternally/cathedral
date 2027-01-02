<script setup lang="ts">
import { t } from '../../i18n/index.ts';
import { computed, onMounted, ref } from 'vue';
import { api } from '../../api';
import { refreshProviderUsage } from '../../composables/useProviderUsage';
import { useWorkspace } from '../../context';
import { usePluginHost, usePluginLoader } from '../../plugins/context';
import { isProviderPlugin } from '../../providerUsagePrefs.ts';
import {
  coercePluginSettingValue,
  dependentsOf,
  pluginSettingDefault,
  pluginSettingsOf,
  requiresOf,
  runPluginToggle,
  sortPluginsForSettings,
  sourceLabel,
  sourceTone,
} from '../../plugins/pluginSettings';
import type { PluginSettingFieldLike } from '../../plugins/pluginSettings';
import type { CapabilityConsentRequest } from '../../plugins/pluginSettings';
import { activeScopeGrants, scopeGrantRisk, scopeGrantSummary } from '../../pluginScopes';
import type { ExtendedPluginInfo, PluginInfo, PluginPortBinding, PluginScope, PluginScopeGrant } from '../../types';
import { CatBadge, CatButton, CatCallout, CatEmptyState, CatIcon, CatModal, CatSelect, CatSwitch } from '../../ui';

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

// The one confirmation modal serves both the capability consent (enable)
// and the plain cascade / enable-dependencies messages; its promise
// resolves only from the modal's own Cancel / confirm buttons, so the
// API is never called before the user confirms.
type PendingConfirm =
  | { kind: 'consent'; request: CapabilityConsentRequest; resolve: (value: boolean) => void }
  | {
      kind: 'message';
      title: string;
      message: string;
      confirmLabel: string;
      resolve: (value: boolean) => void;
    };

const pendingConfirm = ref<PendingConfirm | null>(null);

function askConsent(request: CapabilityConsentRequest): Promise<boolean> {
  return new Promise((resolve) => {
    pendingConfirm.value = { kind: 'consent', request, resolve };
  });
}

function askMessage(message: string, confirmLabel: string): Promise<boolean> {
  return new Promise((resolve) => {
    pendingConfirm.value = {
      kind: 'message',
      title: confirmLabel === t('disable') ? t('disablePlugin') : t('confirmation'),
      message,
      confirmLabel,
      resolve,
    };
  });
}

function settleConfirm(value: boolean) {
  const pending = pendingConfirm.value;
  pendingConfirm.value = null;
  pending?.resolve(value);
}

const consentRequest = computed(() =>
  pendingConfirm.value?.kind === 'consent' ? pendingConfirm.value.request : null,
);
const pendingMessage = computed(() =>
  pendingConfirm.value?.kind === 'message' ? pendingConfirm.value : null,
);
const confirmTitle = computed(() => {
  if (consentRequest.value) return `${t('enablePlugin')} «${consentRequest.value.info.name}»?`;
  return pendingMessage.value?.title ?? '';
});
const confirmLabel = computed(() =>
  pendingMessage.value ? pendingMessage.value.confirmLabel : t('enable'),
);

function riskTone(risk: string): 'ok' | 'warn' | 'err' | 'neutral' {
  if (risk === 'low') return 'ok';
  if (risk === 'medium') return 'warn';
  if (risk === 'high') return 'err';
  return 'neutral';
}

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

onMounted(() => {
  void loader.sync();
});

// The plugin mutation already synchronizes the registry and invalidates the catalog.
async function refreshProviderData() {
  await Promise.all([
    api.providers().then((res) => workspace.applyProviders(res.providers)),
    workspace.refreshModels(false),
    refreshProviderUsage(true),
  ]);
}

async function applyToggle(info: ExtendedPluginInfo, enabled: boolean, enableDependencies: boolean) {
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
    const cascadedIds = !enabled && Array.isArray(result.cascaded_disabled) ? result.cascaded_disabled : [];
    const cascadedProvider = cascadedIds.some((id) => {
      const target = loader.plugins.value.find((plugin) => plugin.id === id);
      return isProviderPlugin(target ?? { id, core_ports: [] }, workspace.providers.value);
    });
    if (isProviderPlugin(info, workspace.providers.value) || cascadedProvider) {
      await refreshProviderData();
    }
    const cascaded = cascadedIds.length
      ? ` (${t('alsoDisabled')}: ${cascadedIds.join(', ')})`
      : '';
    status.value = `${info.name}: ${enabled ? t('enabledState') : t('disabledState')}${cascaded}`;
  } catch (error) {
    // A daemon that rejects a missing dependency (without
    // `enable_dependencies`) answers with the reason; show it verbatim.
    status.value = error instanceof Error ? error.message : String(error);
  } finally {
    busy.value = '';
  }
}

async function toggle(info: ExtendedPluginInfo, enabled: boolean) {
  // CatSwitch stays controlled (`:model-value="info.enabled"`): nothing
  // changes until `apply` runs, which `runPluginToggle` reaches only
  // after the consent / confirmation modal resolves true.
  await runPluginToggle(info, enabled, loader.plugins.value, {
    confirmConsent: askConsent,
    confirmMessage: askMessage,
    apply: applyToggle,
  });
}

function errorFor(info: PluginInfo): string {
  return info.error_text || loader.runtimeErrors.value[info.id] || '';
}

function isExpanded(id: string): boolean {
  return Boolean(expandedIds.value[id]);
}

function toggleDetails(id: string) {
  const expanding = !expandedIds.value[id];
  expandedIds.value = {
    ...expandedIds.value,
    [id]: expanding,
  };
  if (expanding) {
    const info = plugins.value.find((plugin) => plugin.id === id);
    if (info && pluginSettingsOf(info).length > 0) void loadPluginSettings(info);
    if (info && info.capabilities.includes('scopes')) void loadPluginScopes(info.id);
  }
}

// --- Plugin scopes & grants panel -------------------------------------------

const pluginScopesByPlugin = ref<Record<string, PluginScope[]>>({});
const pluginScopesLoading = ref<Record<string, boolean>>({});
const pluginScopesBusy = ref('');
const shellRoBindsDraft = ref<Record<string, string>>({});
const shellRoBindsSaved = ref<Record<string, boolean>>({});
const copiedScopeId = ref('');

function shortScopeId(id: string): string {
  if (!id || id.length <= 18) return id;
  return `${id.slice(0, 12)}…${id.slice(-4)}`;
}

async function copyScopeId(id: string) {
  try {
    await navigator.clipboard?.writeText(id);
    copiedScopeId.value = id;
    setTimeout(() => {
      if (copiedScopeId.value === id) copiedScopeId.value = '';
    }, 1500);
  } catch {
    // Ignore clipboard unavailability in headless / non-HTTPS environments.
  }
}

function shellRoBindsFromGrant(grant: PluginScopeGrant): string {
  const raw = grant.config?.ro_binds;
  if (!Array.isArray(raw)) return '';
  return raw.filter((v): v is string => typeof v === 'string' && v.trim() !== '').join('\n');
}

function shellRoBindsValue(grant: PluginScopeGrant): string {
  const stored = shellRoBindsDraft.value[grant.id];
  return stored !== undefined ? stored : shellRoBindsFromGrant(grant);
}

function onShellRoBindsInput(grant: PluginScopeGrant, event: Event) {
  const target = event.target as HTMLTextAreaElement;
  shellRoBindsDraft.value = { ...shellRoBindsDraft.value, [grant.id]: target.value };
  if (shellRoBindsSaved.value[grant.id]) {
    shellRoBindsSaved.value = { ...shellRoBindsSaved.value, [grant.id]: false };
  }
}

function clearShellRoBindsDraftsForScope(scope: PluginScope) {
  const nextDraft = { ...shellRoBindsDraft.value };
  for (const g of scope.grants ?? []) {
    if (g.kind === 'shell') delete nextDraft[g.id];
  }
  shellRoBindsDraft.value = nextDraft;
}

function parseShellRoBinds(text: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const line of text.split(/\r?\n/)) {
    const trimmed = line.trim();
    if (!trimmed || seen.has(trimmed)) continue;
    seen.add(trimmed);
    out.push(trimmed);
  }
  return out;
}

async function toggleScopeGrantFlag(
  pluginId: string,
  scopeId: string,
  grant: PluginScopeGrant,
  key: string,
  enabled: boolean,
) {
  pluginScopesBusy.value = grant.id;
  try {
    const nextConfig: Record<string, unknown> = { ...(grant.config ?? {}), [key]: enabled };
    const res = await api.mutatePluginScopeGrant(pluginId, scopeId, {
      kind: grant.kind,
      target: grant.target || '',
      mode: grant.mode,
      config: nextConfig,
    });
    replacePluginScope(pluginId, res.scope);
  } catch (error) {
    status.value = error instanceof Error ? error.message : String(error);
  } finally {
    pluginScopesBusy.value = '';
  }
}

async function saveShellRoBinds(pluginId: string, scopeId: string, grant: PluginScopeGrant) {
  pluginScopesBusy.value = grant.id;
  try {
    const ro_binds = parseShellRoBinds(shellRoBindsValue(grant));
    const nextConfig: Record<string, unknown> = { ...(grant.config ?? {}), ro_binds };
    const res = await api.mutatePluginScopeGrant(pluginId, scopeId, {
      kind: grant.kind,
      target: grant.target || '',
      mode: grant.mode,
      config: nextConfig,
    });
    clearShellRoBindsDraftsForScope(res.scope);
    replacePluginScope(pluginId, res.scope);
    shellRoBindsSaved.value = { ...shellRoBindsSaved.value, [grant.id]: true };
  } catch (error) {
    status.value = error instanceof Error ? error.message : String(error);
  } finally {
    pluginScopesBusy.value = '';
  }
}

async function loadPluginScopes(pluginId: string) {
  pluginScopesLoading.value = { ...pluginScopesLoading.value, [pluginId]: true };
  try {
    const res = await api.listPluginScopes(pluginId);
    pluginScopesByPlugin.value = { ...pluginScopesByPlugin.value, [pluginId]: res.scopes ?? [] };
  } catch (error) {
    status.value = error instanceof Error ? error.message : String(error);
  } finally {
    pluginScopesLoading.value = { ...pluginScopesLoading.value, [pluginId]: false };
  }
}

function replacePluginScope(pluginId: string, updated: PluginScope) {
  const prev = pluginScopesByPlugin.value[pluginId] ?? [];
  const next = prev.map((s) => (s.scope_id === updated.scope_id ? updated : s));
  pluginScopesByPlugin.value = { ...pluginScopesByPlugin.value, [pluginId]: next };
}

async function revokeOneGrant(pluginId: string, scopeId: string, grant: PluginScopeGrant) {
  pluginScopesBusy.value = grant.id;
  try {
    const res = await api.mutatePluginScopeGrant(pluginId, scopeId, {
      kind: grant.kind,
      target: grant.target,
      revoke: true,
    });
    replacePluginScope(pluginId, res.scope);
  } catch (error) {
    status.value = error instanceof Error ? error.message : String(error);
  } finally {
    pluginScopesBusy.value = '';
  }
}

async function revokeWholeScope(pluginId: string, scopeId: string) {
  pluginScopesBusy.value = scopeId;
  try {
    const res = await api.revokePluginScope(pluginId, scopeId);
    replacePluginScope(pluginId, res.scope);
  } catch (error) {
    status.value = error instanceof Error ? error.message : String(error);
  } finally {
    pluginScopesBusy.value = '';
  }
}

// --- Declarative plugin settings form ---------------------------------------

const settingFormValues = ref<Record<string, Record<string, string | boolean>>>({});
const settingHasSecret = ref<Record<string, Record<string, boolean>>>({});
const settingLoadedFor = ref<Record<string, boolean>>({});
const settingSavingFor = ref('');

function settingModelValue(info: ExtendedPluginInfo, field: PluginSettingFieldLike): string | boolean {
  const stored = settingFormValues.value[info.id]?.[field.key];
  if (stored !== undefined) return stored;
  return pluginSettingDefault(field);
}

function hasStoredSecret(info: ExtendedPluginInfo, key: string): boolean {
  return settingHasSecret.value[info.id]?.[key] === true;
}

function settingBooleanValue(info: ExtendedPluginInfo, field: PluginSettingFieldLike): boolean {
  const value = settingModelValue(info, field);
  return value === true || value === 'true';
}

function setSettingValue(
  info: ExtendedPluginInfo,
  field: PluginSettingFieldLike,
  value: string | boolean,
) {
  settingFormValues.value = {
    ...settingFormValues.value,
    [info.id]: { ...(settingFormValues.value[info.id] ?? {}), [field.key]: value },
  };
}

function onSettingInput(info: ExtendedPluginInfo, field: PluginSettingFieldLike, event: Event) {
  const target = event.target as HTMLInputElement | HTMLSelectElement | null;
  if (target) setSettingValue(info, field, target.value);
}

function applySettingsResponse(
  info: ExtendedPluginInfo,
  values: Array<{ key: string; value: string; has_value: boolean }>,
) {
  const next: Record<string, string | boolean> = { ...(settingFormValues.value[info.id] ?? {}) };
  const secrets: Record<string, boolean> = { ...(settingHasSecret.value[info.id] ?? {}) };
  for (const field of pluginSettingsOf(info)) {
    const wire = values.find((value) => value.key === field.key);
    if (field.type === 'secret') {
      next[field.key] = '';
      secrets[field.key] = wire?.has_value === true;
    } else if (field.type === 'boolean') {
      next[field.key] = wire ? wire.value === 'true' : pluginSettingDefault(field);
    } else if (wire) {
      next[field.key] = wire.value;
    } else {
      next[field.key] = pluginSettingDefault(field);
    }
  }
  settingFormValues.value = { ...settingFormValues.value, [info.id]: next };
  settingHasSecret.value = { ...settingHasSecret.value, [info.id]: secrets };
}

async function loadPluginSettings(info: ExtendedPluginInfo) {
  if (settingLoadedFor.value[info.id]) return;
  try {
    const response = await api.pluginSettings(info.id, projectId.value);
    applySettingsResponse(info, response.values ?? []);
    settingLoadedFor.value = { ...settingLoadedFor.value, [info.id]: true };
  } catch (error) {
    status.value = error instanceof Error ? error.message : String(error);
  }
}

async function savePluginSettings(info: ExtendedPluginInfo) {
  const values: Record<string, string | number | boolean> = {};
  for (const field of pluginSettingsOf(info)) {
    const raw = settingModelValue(info, field);
    // An empty secret keeps the stored one (the daemon never returns it).
    if (field.type === 'secret' && (raw === '' || raw === false)) continue;
    values[field.key] = coercePluginSettingValue(field, raw);
  }
  settingSavingFor.value = info.id;
  status.value = '';
  try {
    const response = await api.savePluginSettings(info.id, values, projectId.value);
    applySettingsResponse(info, response.values ?? []);
    if (isProviderPlugin(info, workspace.providers.value)) await refreshProviderData();
    status.value = `${info.name}: ${t('savedSettings')}`;
  } catch (error) {
    status.value = error instanceof Error ? error.message : String(error);
  } finally {
    settingSavingFor.value = '';
  }
}
</script>

<template>
  <div class="settings-section-head">
    <div>
      <h3>{{ t('plugins') }}</h3>
      <p class="settings-sub">
        {{ t('uiPluginsRunTrustedCodeIn') }}
      </p>
    </div>
  </div>

  <CatCallout v-if="uiConflicts.length" tone="warn" :title="t('conflictingUIOverrides')">
    <div v-for="conflict in uiConflicts" :key="conflict.id" class="mono">
      {{ conflict.id }}: {{ conflict.plugin_ids.join(', ') }}
    </div>
  </CatCallout>

  <CatCallout v-if="coreConflicts.length" tone="warn" :title="t('corePortConflict')">
    <div v-for="conflict in coreConflicts" :key="conflict.port" class="mono">
      {{ conflict.port }} → {{ conflict.winner_id }}: {{ conflict.plugin_ids.join(', ') }}
    </div>
  </CatCallout>

  <CatCallout v-if="loader.lastError.value" tone="err" :title="t('couldNotLoadList')">
    {{ loader.lastError.value }}
  </CatCallout>

  <CatEmptyState
    v-if="!plugins.length"
    icon="layers"
    :title="t('noPluginsFound')"
    :description="t('addPluginJsonToCathedralPlugins')"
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
          :aria-label="`${info.name}: ${info.enabled ? t('enabledState') : t('disabledState')}`"
          :title="info.enabled ? t('disable') : t('enable')"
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
          <span class="plugin-detail-label">{{ t('version') }}</span>
          <span class="mono plugin-detail-value">v{{ info.version }}</span>
        </div>
        <div v-if="info.has_core" class="plugin-detail-row">
          <span class="plugin-detail-label">Core</span>
          <CatBadge :tone="coreTone(info)">{{ coreStatus(info) }}</CatBadge>
        </div>
        <div v-if="info.capabilities.length" class="plugin-detail-row">
          <span class="plugin-detail-label">{{ t('permissions') }}</span>
          <span class="plugin-detail-chips">
            <span v-for="cap in info.capabilities" :key="cap" class="mono plugin-cap-tag">{{ cap }}</span>
          </span>
        </div>
        <div v-if="requiresOf(info).length" class="plugin-detail-row">
          <span class="plugin-detail-label">{{ t('requiresLabel') }}</span>
          <span class="plugin-detail-chips">
            <CatBadge v-for="req in requiresOf(info)" :key="req" tone="info">{{ req }}</CatBadge>
          </span>
        </div>
        <div v-if="dependentsOf(info).length" class="plugin-detail-row">
          <span class="plugin-detail-label">{{ t('requiredBy') }}</span>
          <span class="plugin-detail-chips">
            <CatBadge v-for="dep in dependentsOf(info)" :key="dep" tone="neutral">{{ dep }}</CatBadge>
          </span>
        </div>
        <div v-if="info.has_core && corePorts(info).length" class="plugin-detail-row">
          <span class="plugin-detail-label">{{ t('ports') }}</span>
          <span class="mono plugin-detail-value">{{ corePorts(info).join(' · ') }}</span>
        </div>
        <div v-if="info.capabilities.includes('scopes')" class="plugin-scopes">
          <div class="plugin-scopes-head">
            <span class="plugin-settings-title">{{ t('scopesSectionTitle') }}</span>
            <CatButton
              variant="ghost"
              size="sm"
              :loading="pluginScopesLoading[info.id]"
              @click="loadPluginScopes(info.id)"
            >
              {{ t('scopesRefresh') }}
            </CatButton>
          </div>
          <div v-if="!(pluginScopesByPlugin[info.id] || []).length" class="plugin-setting-desc">
            {{ t('scopesEmpty') }}
          </div>
          <div
            v-for="scope in pluginScopesByPlugin[info.id] || []"
            :key="scope.scope_id"
            class="plugin-scope-card"
          >
            <div class="plugin-scope-head">
              <div class="plugin-scope-identity">
                <div class="plugin-scope-name-row">
                  <strong class="plugin-scope-name">{{ scope.label || shortScopeId(scope.scope_id) }}</strong>
                  <span class="mono plugin-scope-ver">v{{ scope.grants_version }}</span>
                  <CatBadge v-if="scope.revoked_at" tone="err">{{ t('scopesRevoked') }}</CatBadge>
                </div>
                <button
                  type="button"
                  class="mono plugin-scope-id-btn"
                  :title="scope.scope_id"
                  @click="copyScopeId(scope.scope_id)"
                >
                  {{ copiedScopeId === scope.scope_id ? 'copied' : shortScopeId(scope.scope_id) }}
                </button>
              </div>
              <CatButton
                v-if="!scope.revoked_at"
                class="plugin-scope-revoke-btn"
                variant="ghost"
                size="sm"
                :disabled="pluginScopesBusy === scope.scope_id"
                @click="revokeWholeScope(info.id, scope.scope_id)"
              >
                {{ t('scopesRevoke') }}
              </CatButton>
            </div>
            <div v-if="activeScopeGrants(scope).length" class="plugin-scope-grants">
              <div
                v-for="grant in activeScopeGrants(scope)"
                :key="grant.id"
                class="plugin-scope-grant-item"
              >
                <div class="plugin-scope-grant-row">
                  <span class="mono plugin-scope-grant-text">{{ scopeGrantSummary(grant) }}</span>
                  <span class="plugin-scope-grant-actions">
                    <CatBadge class="plugin-scope-risk" :tone="riskTone(scopeGrantRisk(grant))">
                      {{ scopeGrantRisk(grant) }}
                    </CatBadge>
                    <CatButton
                      v-if="!scope.revoked_at"
                      class="plugin-scope-revoke-grant"
                      variant="ghost"
                      size="sm"
                      :disabled="pluginScopesBusy === grant.id"
                      @click="revokeOneGrant(info.id, scope.scope_id, grant)"
                    >
                      {{ t('scopesRevokeGrant') }}
                    </CatButton>
                  </span>
                </div>
                <div
                  v-if="grant.kind === 'shell' && !scope.revoked_at"
                  class="plugin-scope-shell-binds"
                >
                  <CatSwitch
                    :model-value="grant.config?.allow_net === true"
                    :disabled="pluginScopesBusy === grant.id"
                    :label="t('scopesShellAllowNet')"
                    :description="t('scopesShellAllowNetDesc')"
                    @update:model-value="(val: boolean) => toggleScopeGrantFlag(info.id, scope.scope_id, grant, 'allow_net', val)"
                  />
                  <label
                    class="plugin-setting-label"
                    :for="`scope-ro-binds-${grant.id}`"
                  >
                    {{ t('scopesShellRoBinds') }}
                  </label>
                  <textarea
                    :id="`scope-ro-binds-${grant.id}`"
                    class="plugin-scope-binds-input mono"
                    rows="2"
                    :placeholder="t('scopesShellRoBindsPlaceholder')"
                    :value="shellRoBindsValue(grant)"
                    @input="(event: Event) => onShellRoBindsInput(grant, event)"
                  />
                  <div class="plugin-scope-binds-actions">
                    <span v-if="shellRoBindsSaved[grant.id]" class="plugin-scope-binds-saved">
                      {{ t('scopesSaved') }}
                    </span>
                    <CatButton
                      variant="secondary"
                      size="sm"
                      :disabled="pluginScopesBusy === grant.id"
                      @click="saveShellRoBinds(info.id, scope.scope_id, grant)"
                    >
                      {{ t('scopesSave') }}
                    </CatButton>
                  </div>
                </div>
                <div
                  v-else-if="grant.kind === 'net' && grant.mode === 'allow' && !scope.revoked_at"
                  class="plugin-scope-shell-binds"
                >
                  <CatSwitch
                    :model-value="grant.config?.allow_private_net === true"
                    :disabled="pluginScopesBusy === grant.id"
                    :label="t('scopesNetPrivateNet')"
                    :description="t('scopesNetPrivateNetDesc')"
                    @update:model-value="(val: boolean) => toggleScopeGrantFlag(info.id, scope.scope_id, grant, 'allow_private_net', val)"
                  />
                </div>
              </div>
            </div>
          </div>
        </div>
        <div v-if="pluginSettingsOf(info).length" class="plugin-settings">
          <div class="plugin-settings-title">{{ t('settings') }}</div>
          <div
            v-for="field in pluginSettingsOf(info)"
            :key="field.key"
            class="plugin-setting-row"
          >
            <label
              class="plugin-setting-label"
              :for="`plugin-setting-${info.id}-${field.key}`"
            >
              {{ field.label }}
              <span v-if="field.required" class="plugin-setting-required">*</span>
            </label>
            <input
              v-if="field.type === 'string'"
              :id="`plugin-setting-${info.id}-${field.key}`"
              class="plugin-setting-input"
              type="text"
              :value="settingModelValue(info, field)"
              @input="(event: Event) => onSettingInput(info, field, event)"
            />
            <input
              v-else-if="field.type === 'secret'"
              :id="`plugin-setting-${info.id}-${field.key}`"
              class="plugin-setting-input"
              type="password"
              autocomplete="off"
              :placeholder="
                hasStoredSecret(info, field.key) ? t('savedLeaveBlankToKeepCurrent') : ''
              "
              :value="settingModelValue(info, field)"
              @input="(event: Event) => onSettingInput(info, field, event)"
            />
            <input
              v-else-if="field.type === 'number'"
              :id="`plugin-setting-${info.id}-${field.key}`"
              class="plugin-setting-input"
              type="number"
              :value="settingModelValue(info, field)"
              @input="(event: Event) => onSettingInput(info, field, event)"
            />
            <CatSelect
              v-else-if="field.type === 'select'"
              class="plugin-setting-select"
              size="sm"
              :model-value="String(settingModelValue(info, field))"
              :options="(field.options ?? []).map((option) => ({ value: option, label: option }))"
              :title="field.label"
              @update:model-value="(value: string) => setSettingValue(info, field, value)"
            />
            <CatSwitch
              v-else-if="field.type === 'boolean'"
              :model-value="settingBooleanValue(info, field)"
              :aria-label="field.label"
              @update:model-value="(value: boolean) => setSettingValue(info, field, value)"
            />
            <p v-if="field.description" class="plugin-setting-desc">{{ field.description }}</p>
          </div>
          <div class="plugin-setting-actions">
            <CatButton
              class="plugin-setting-save"
              variant="primary"
              :loading="settingSavingFor === info.id"
              @click="savePluginSettings(info)"
            >
              {{ t('save') }}
            </CatButton>
          </div>
        </div>
      </div>
    </div>
  </div>

  <CatModal
    :open="pendingConfirm !== null"
    :title="confirmTitle"
    :subtitle="consentRequest?.info.id"
    size="md"
    @close="settleConfirm(false)"
  >
    <template v-if="consentRequest">
      <p class="plugin-consent-intro">{{ t('pluginRequestsThesePermissions') }}</p>
      <ul class="plugin-consent-list">
        <li
          v-for="detail in consentRequest.capabilities"
          :key="detail.capability"
          class="plugin-consent-row"
        >
          <span class="plugin-consent-copy">
            <strong>{{ detail.label }}</strong>
            <span class="mono plugin-consent-capability">{{ detail.capability }}</span>
            <span class="plugin-consent-desc">{{ detail.description }}</span>
          </span>
          <CatBadge :tone="riskTone(detail.risk)">{{ detail.riskLabel }}</CatBadge>
        </li>
      </ul>
      <div v-if="consentRequest.requires.length" class="plugin-consent-deps">
        <span>{{ t('requires') }}</span>
        <CatBadge v-for="req in consentRequest.requires" :key="req" tone="info">{{ req }}</CatBadge>
      </div>
      <p v-if="consentRequest.missingDependencies.length" class="plugin-consent-missing">
        {{ t('missingDependenciesWillAlsoBeEnabled') }}
        {{ consentRequest.missingDependencies.join(', ') }}
      </p>
    </template>
    <p v-else-if="pendingMessage" class="plugin-consent-message">{{ pendingMessage.message }}</p>
    <template #footer>
      <CatButton class="plugin-consent-cancel" variant="secondary" @click="settleConfirm(false)">
        {{ t('cancel') }}
      </CatButton>
      <CatButton class="plugin-consent-confirm" variant="primary" @click="settleConfirm(true)">
        {{ confirmLabel }}
      </CatButton>
    </template>
  </CatModal>

  <div v-if="status" class="sec-row">
    <span>{{ status }}</span>
    <span class="mono">{{ loader.loading.value ? t('syncing') : '' }}</span>
  </div>
</template>

<style scoped>
.plugin-scopes {
  display: flex;
  flex-direction: column;
  gap: 8px;
  margin-top: 8px;
  padding-top: 10px;
  border-top: 1px solid var(--ds-border-subtle);
}

.plugin-scopes-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.plugin-scope-card {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 10px 12px;
  border: 1px solid var(--ds-border-subtle);
  border-radius: var(--ds-radius-md);
  background: var(--ds-bg-panel);
  min-width: 0;
}

.plugin-scope-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 10px;
  min-width: 0;
}

.plugin-scope-identity {
  display: flex;
  flex-direction: column;
  gap: 2px;
  flex: 1 1 auto;
  min-width: 0;
}

.plugin-scope-name-row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  min-width: 0;
}

.plugin-scope-name {
  font-size: var(--ds-text-sm);
  font-weight: 600;
  color: var(--ds-text);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.plugin-scope-ver {
  font-size: 10.5px;
  color: var(--ds-text-dim);
}

.plugin-scope-id-btn {
  align-self: flex-start;
  padding: 0;
  border: 0;
  background: transparent;
  color: var(--ds-text-dim);
  font-size: 11px;
  line-height: 1.3;
  cursor: pointer;
  transition: color var(--ds-dur-fast) var(--ds-ease);
}

.plugin-scope-id-btn:hover {
  color: var(--ds-text-muted);
}

.plugin-scope-revoke-btn {
  flex: none;
  color: var(--ds-text-dim);
}

.plugin-scope-revoke-btn:hover:not(:disabled) {
  color: var(--ds-err);
  background: var(--ds-err-soft);
}

.plugin-scope-grants {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding-top: 6px;
  border-top: 1px solid var(--ds-border-subtle);
  min-width: 0;
}

.plugin-scope-grant-item {
  display: flex;
  flex-direction: column;
  gap: 6px;
  min-width: 0;
}

.plugin-scope-grant-row {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 10px;
  padding: 2px 0;
  min-width: 0;
}

.plugin-scope-grant-text {
  flex: 1 1 auto;
  min-width: 0;
  padding-top: 2px;
  font-size: var(--ds-text-xs);
  line-height: 1.45;
  color: var(--ds-text-muted);
  overflow-wrap: anywhere;
}

.plugin-scope-grant-actions {
  flex: none;
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.plugin-scope-risk {
  height: 18px;
  padding: 0 6px;
  font-size: 10.5px;
  border-color: transparent;
}

.plugin-scope-revoke-grant {
  flex: none;
  height: 22px;
  padding: 0 6px;
  font-size: 11px;
  color: var(--ds-text-dim);
}

.plugin-scope-revoke-grant:hover:not(:disabled) {
  color: var(--ds-err);
  background: var(--ds-err-soft);
}

.plugin-scope-shell-binds {
  display: flex;
  flex-direction: column;
  gap: 6px;
  margin-top: 2px;
  padding: 4px 0 2px 10px;
  border-left: 2px solid var(--ds-border);
  background: transparent;
}

.plugin-scope-binds-input {
  width: 100%;
  box-sizing: border-box;
  min-height: 44px;
  padding: 6px 8px;
  border: 1px solid transparent;
  border-radius: var(--ds-radius-sm);
  background: var(--ds-bg);
  color: var(--ds-text);
  font-size: var(--ds-text-xs);
  line-height: 1.4;
  resize: none;
  transition: border-color var(--ds-dur-fast) var(--ds-ease);
}

.plugin-scope-binds-input:hover {
  border-color: var(--ds-border-subtle);
}

.plugin-scope-binds-input:focus {
  outline: none;
  border-color: var(--ds-border-focus);
}

.plugin-scope-binds-actions {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 8px;
}

.plugin-scope-binds-saved {
  font-size: var(--ds-text-xs);
  color: var(--ds-ok);
}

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
  padding: 10px 12px;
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
  gap: 5px;
}

.plugin-title :deep(.cat-badge) {
  height: 18px;
  padding: 0 6px;
  font-size: 10.5px;
  font-weight: 500;
  border-color: transparent;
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
  gap: 8px;
  padding: 10px 14px 12px 32px;
  border-top: 1px solid var(--ds-border-subtle);
  background: var(--ds-bg-elev);
}

.plugin-detail-row {
  display: flex;
  align-items: flex-start;
  gap: 12px;
  font-size: var(--ds-text-xs);
  min-width: 0;
}

.plugin-detail-label {
  flex: 0 0 92px;
  width: 92px;
  line-height: 1.5;
  color: var(--ds-text-dim);
}

.plugin-detail-value {
  flex: 1 1 auto;
  min-width: 0;
  line-height: 1.5;
  color: var(--ds-text-muted);
  word-break: break-word;
}

.plugin-detail-chips {
  display: flex;
  flex: 1 1 auto;
  flex-wrap: wrap;
  gap: 5px;
  min-width: 0;
}

.plugin-cap-tag {
  display: inline-flex;
  align-items: center;
  height: 20px;
  padding: 0 6px;
  border-radius: var(--ds-radius-sm);
  background: var(--ds-bg-panel);
  color: var(--ds-text-muted);
  font-size: 11px;
  line-height: 1;
}

.plugin-consent-intro,
.plugin-consent-message,
.plugin-consent-missing {
  margin: 0;
  font-size: var(--ds-text-sm);
  color: var(--ds-text);
}

.plugin-consent-list {
  display: flex;
  flex-direction: column;
  gap: 8px;
  margin: 0;
  padding: 0;
  list-style: none;
}

.plugin-consent-row {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  padding: 8px 10px;
  border: 1px solid var(--ds-border-subtle);
  border-radius: var(--ds-radius-md);
  background: var(--ds-bg-panel);
}

.plugin-consent-copy {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
  font-size: var(--ds-text-sm);
  color: var(--ds-text);
}

.plugin-consent-capability {
  color: var(--ds-text-dim);
  font-size: var(--ds-text-xs);
}

.plugin-consent-desc {
  color: var(--ds-text-muted);
  font-size: var(--ds-text-xs);
  line-height: 1.4;
}

.plugin-consent-deps {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  font-size: var(--ds-text-xs);
  color: var(--ds-text-dim);
}

.plugin-consent-missing {
  color: var(--ds-text-muted);
  font-size: var(--ds-text-xs);
}

.plugin-settings {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding-top: 6px;
  border-top: 1px solid var(--ds-border-subtle);
}

.plugin-settings-title {
  font-size: var(--ds-text-xs);
  font-weight: 600;
  color: var(--ds-text);
}

.plugin-setting-row {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.plugin-setting-label {
  font-size: var(--ds-text-xs);
  color: var(--ds-text-muted);
}

.plugin-setting-required {
  color: var(--ds-err);
}

.plugin-setting-input {
  max-width: 320px;
  padding: 5px 8px;
  border: 1px solid transparent;
  border-radius: var(--ds-radius-md);
  background: var(--ds-bg-panel);
  color: var(--ds-text);
  font-size: var(--ds-text-sm);
  outline: none;
  transition: border-color var(--ds-dur-fast) var(--ds-ease), background-color var(--ds-dur-fast) var(--ds-ease);
}

.plugin-setting-input:hover {
  border-color: var(--ds-border-subtle);
  background: var(--ds-bg-hover);
}

.plugin-setting-input:focus {
  border-color: var(--ds-border-focus);
  background: var(--ds-bg);
}

.plugin-setting-select {
  max-width: 320px;
}

.plugin-setting-desc {
  margin: 0;
  font-size: var(--ds-text-xs);
  color: var(--ds-text-dim);
  line-height: 1.4;
}

.plugin-setting-actions {
  display: flex;
  justify-content: flex-end;
}

.plugin-error {
  padding: 0 12px 8px 32px;
  color: var(--ds-err);
  font-size: var(--ds-text-xs);
  word-break: break-word;
}
</style>
