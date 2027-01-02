<script setup lang="ts">
import { localizeServerMessage, localizeUsageWindowLabel, t } from '../../i18n/index.ts';
import { computed, reactive, watch } from 'vue';
import { useWorkspace } from '../../context';
import { formatResetCountdown, usagePaceTone, useProviderUsage } from '../../composables/useProviderUsage';
import { getProviderUsagePref, resolveProviderUsage } from '../../providerUsagePrefs.ts';
import type { ProviderStatus, ProviderUsageStatus } from '../../types';
import { CatBadge, CatButton, CatIcon, CatInput, CatSelect, CatSwitch, CatTextarea } from '../../ui';
import type { CatSelectOption } from '../../ui/CatSelect.vue';
import UsageMeter from '../UsageMeter.vue';

const workspace = useWorkspace();
const {
  providers,
  modelErrors,
  modelsLoading,
  providerStatusMsg,
  opencodeBaseUrl,
  opencodeKey,
  codexToken,
  availableModels,
  refreshModels,
  saveOpenCode,
  saveCodex,
  disconnectProvider,
  startCodexOAuth,
  cancelCodexOAuth,
  codexLoginUrl,
  codexLoginBusy,
  codexLoginError,
} = workspace;

const modelErrorEntries = computed(() => Object.entries(modelErrors.value));

const acpInstallHints: Record<string, string> = {
  'agy-acp': t('installAgyCLIOnPATH'),
  'codex-acp': t('installCodexAcpOrCodexNpx'),
  'opencode-acp': t('installOpencodeCLIOnPATH'),
};

function isAcpProvider(provider: ProviderStatus): boolean {
  return Boolean(provider.is_acp) || provider.id in acpInstallHints;
}

function acpInstallHintFor(provider: ProviderStatus): string {
  return provider.install_hint || acpInstallHints[provider.id] || '';
}

const acpLaunchByProvider = reactive<
  Record<string, { command: string; args_text: string; env_text: string }>
>({});
const acpLaunchOpen = reactive<Record<string, boolean>>({});
const expandedProviders = reactive<Record<string, boolean>>({});

function isProviderExpanded(providerId: string): boolean {
  return Boolean(expandedProviders[providerId]);
}

function toggleProvider(providerId: string) {
  expandedProviders[providerId] = !expandedProviders[providerId];
}

function toggleAcpLaunch(providerId: string) {
  acpLaunchOpen[providerId] = !acpLaunchOpen[providerId];
}

function acpLaunchFor(providerId: string): { command: string; args_text: string; env_text: string } {
  if (!acpLaunchByProvider[providerId]) {
    const provider = providers.value.find((item) => item.id === providerId);
    acpLaunchByProvider[providerId] = {
      command: provider?.launch_command || '',
      args_text: provider?.launch_args_text || '',
      env_text: provider?.launch_env_text || '',
    };
  }
  return acpLaunchByProvider[providerId];
}

// Initialize launch overrides from the provider list once per provider;
// later refreshes must not clobber what the user is typing.
watch(
  providers,
  (list) => {
    for (const provider of list) {
      if (!isAcpProvider(provider) || acpLaunchByProvider[provider.id]) continue;
      acpLaunchByProvider[provider.id] = {
        command: provider.launch_command || '',
        args_text: provider.launch_args_text || '',
        env_text: provider.launch_env_text || '',
      };
    }
  },
  { immediate: true },
);

function acpAuthText(provider: ProviderStatus): string {
  switch (provider.auth_state) {
    case 'ok':
      return t('signedIn');
    case 'auth_required':
      return provider.auth_hint ? t('signInRequiredPrefix') + ' ' + localizeServerMessage(provider.auth_hint) : t('signInRequired');
    case 'unavailable':
      return t('binaryUnavailable');
    default:
      return t('signInStatusUnknown');
  }
}

function acpAuthWarn(provider: ProviderStatus): boolean {
  return provider.auth_state === 'auth_required' || provider.auth_state === 'unavailable';
}

function modelCountFor(providerId: string): number {
  return availableModels.value.filter((model) => model.provider === providerId).length;
}

const {
  usageList,
  usageLoading,
  usagePrefs,
  nowSec,
  refreshProviderUsage,
  setProviderUsageVisible,
  setProviderUsagePrimaryWindow,
} = useProviderUsage();

const providerCards = computed(() =>
  providers.value.map((provider) => {
    const usage = resolveProviderUsage(usageList.value, provider.id);
    const pref = usage && getProviderUsagePref(usagePrefs.value, usage.provider);
    return { provider, usage, pref };
  }),
);

function usageWindowOptions(usage: ProviderUsageStatus): CatSelectOption[] {
  return [
    { value: '', label: t('autoQuotaWindow') },
    ...usage.windows.map((win) => ({
      value: win.id,
      label: localizeUsageWindowLabel(win.label),
    })),
  ];
}
</script>

<template>
  <div class="settings-section-head">
    <div>
      <h3>{{ t('modelProviders') }}</h3>
      <p class="settings-sub">{{ t('keysAreEncryptedLocallyAES256') }}</p>
    </div>
    <div class="card-actions">
      <CatButton variant="ghost" size="sm" :loading="usageLoading" @click="refreshProviderUsage(true)">
        <CatIcon v-if="!usageLoading" name="refresh" :size="13" />
        {{ usageLoading ? t('loadingLimits') : t('refreshLimits') }}
      </CatButton>
      <CatButton variant="ghost" size="sm" :loading="modelsLoading" @click="refreshModels(true)">
        <CatIcon v-if="!modelsLoading" name="refresh" :size="13" />
        {{ modelsLoading ? t('refreshing') : t('refreshModels') }}
      </CatButton>
    </div>
  </div>

  <div v-if="providerStatusMsg" class="settings-status-ok">{{ providerStatusMsg }}</div>
  <div v-if="modelErrorEntries.length" class="provider-card provider-card--err">
    <div
      v-for="[provider, error] in modelErrorEntries"
      :key="provider"
      class="mono provider-err-line"
    >
      {{ provider }}: {{ localizeServerMessage(error) }}
    </div>
  </div>

  <div class="provider-list">
    <div
      v-for="{ provider, usage, pref } in providerCards"
      :key="provider.id"
      class="provider-row"
      :class="{ 'is-expanded': isProviderExpanded(provider.id) }"
    >
      <button
        type="button"
        class="provider-row-head"
        :aria-expanded="isProviderExpanded(provider.id)"
        @click="toggleProvider(provider.id)"
      >
        <CatIcon
          :name="isProviderExpanded(provider.id) ? 'chevron-down' : 'chevron-right'"
          :size="12"
          class="provider-chev"
          aria-hidden="true"
        />
        <span class="provider-row-main">
          <span class="provider-title">{{ provider.name }}</span>
          <span class="provider-sub">
            {{ localizeServerMessage(provider.subtitle) }}
            <template v-if="provider.configured && modelCountFor(provider.id)">
              · {{ t('connectedModels') }}: {{ modelCountFor(provider.id) }}
            </template>
          </span>
        </span>
        <span class="provider-row-right">
          <UsageMeter
            v-if="usage && usage.status === 'ready' && usage.windows.length"
            :remaining="usage.windows[0].remaining_percent"
            :countdown="formatResetCountdown(usage.windows[0].resets_at, nowSec)"
            :tone="usagePaceTone(usage.windows[0], nowSec)"
          />
          <CatBadge :tone="provider.configured ? 'ok' : 'neutral'" mono :dot="provider.configured">
            {{
              provider.configured
                ? provider.source + (provider.masked_hint ? ' · ' + provider.masked_hint : '')
                : t('unconfigured')
            }}
          </CatBadge>
        </span>
      </button>

      <div v-if="isProviderExpanded(provider.id)" class="provider-row-body">
        <div v-if="provider.id === 'opencode-go'" class="field-grid">
          <CatInput
            v-model="opencodeBaseUrl"
            label="Base URL"
            size="sm"
            mono
            placeholder="https://opencode.ai/zen/go/v1"
          />
          <CatInput
            v-model="opencodeKey"
            type="password"
            label="API Key"
            size="sm"
            :placeholder="
              provider.configured
                ? t('keySaved') + provider.masked_hint + t('enterAReplacement')
                : t('pasteOpenCodeGoAPIKey')
            "
          />
          <div class="card-actions">
            <CatButton variant="primary" size="sm" @click="saveOpenCode">{{ t('save') }}</CatButton>
            <CatButton v-if="provider.source === 'vault'" variant="danger" size="sm" @click="disconnectProvider('opencode-go')">
              {{ t('disconnect') }}
            </CatButton>
          </div>
        </div>

        <div v-else-if="provider.id === 'openai-codex'" class="field-grid">
          <div v-if="codexLoginError" role="alert" class="codex-error">{{ codexLoginError }}</div>
          <div class="card-actions">
            <template v-if="codexLoginUrl">
              <a :href="codexLoginUrl" target="_blank" rel="noopener noreferrer">{{ t('codexContinue') }}</a>
              <CatButton variant="ghost" size="sm" @click="cancelCodexOAuth">{{ t('cancel') }}</CatButton>
            </template>
            <template v-else>
              <CatButton v-if="provider.source !== 'env'" variant="primary" size="sm"
                :loading="codexLoginBusy" @click="startCodexOAuth">{{ t('signInViaOAuthPKCE') }}</CatButton>
              <CatButton v-if="provider.source === 'vault'" variant="danger" size="sm"
                :disabled="codexLoginBusy" @click="disconnectProvider('openai-codex')">{{ t('disconnect') }}</CatButton>
            </template>
          </div>
          <details v-if="!codexLoginBusy && provider.source !== 'env' && (!provider.configured || provider.masked_hint)" class="provider-token-details">
            <summary class="provider-token-summary">{{ t('pasteOAuthAccessToken') }}</summary>
            <div class="provider-token-body">
              <CatInput v-model="codexToken" type="password" label="OAuth Access Token" size="sm" />
              <CatButton variant="secondary" size="sm" :disabled="!codexToken.trim()" @click="saveCodex">{{ t('saveToken') }}</CatButton>
            </div>
          </details>
        </div>

        <div v-else-if="isAcpProvider(provider)" class="field-grid">
          <div class="provider-acp-meta">
            <div class="provider-acp-lines">
              <div class="provider-sub mono">
                {{
                  provider.configured
                    ? `${t('connectedModels')}: ${modelCountFor(provider.id)}`
                    : acpInstallHintFor(provider)
                }}
              </div>
              <div class="provider-sub mono" :class="{ 'provider-auth-warn': acpAuthWarn(provider) }">
                {{ acpAuthText(provider) }}
              </div>
            </div>
            <div class="card-actions">
              <CatButton variant="secondary" size="sm" @click="workspace.checkAcpAuth(provider.id, true)">
                {{ t('checkSignIn') }}
              </CatButton>
              <CatButton
                variant="ghost"
                size="sm"
                :aria-expanded="Boolean(acpLaunchOpen[provider.id])"
                @click="toggleAcpLaunch(provider.id)"
              >
                <CatIcon :name="acpLaunchOpen[provider.id] ? 'chevron-down' : 'chevron-right'" :size="12" />
                {{ t('launchCommand') }}
              </CatButton>
            </div>
          </div>
          <div v-if="acpLaunchOpen[provider.id]" class="provider-acp-launch">
            <CatInput
              v-model="acpLaunchFor(provider.id).command"
              :label="t('launchCommand')"
              size="sm"
              mono
              :placeholder="t('commandBlankForProviderPATH')"
            />
            <CatTextarea
              v-model="acpLaunchFor(provider.id).args_text"
              :rows="2"
              mono
              :placeholder="t('argumentsOnePerLineBlankFor')"
            />
            <CatTextarea
              v-model="acpLaunchFor(provider.id).env_text"
              :rows="2"
              mono
              :placeholder="t('environmentOneKEYVALUEPerLine')"
            />
            <div class="card-actions">
              <CatButton
                variant="primary"
                size="sm"
                @click="workspace.saveAcpLaunch(provider.id, { ...acpLaunchFor(provider.id) })"
              >
                {{ t('saveLaunchSettings') }}
              </CatButton>
            </div>
          </div>
        </div>

        <div v-else-if="provider.plugin_id" class="field-grid">
          <div class="provider-sub mono">
            {{ t('connectedModels') }}: {{ modelCountFor(provider.id) }} · plugin:{{ provider.plugin_id }}
          </div>
          <div v-if="provider.base_url" class="provider-sub mono">{{ provider.base_url }}</div>
        </div>

        <div
          v-if="usage && pref"
          class="provider-usage-block"
        >
          <template v-if="usage.status === 'ready'">
            <div
              v-for="win in usage.windows"
              :key="win.id"
              class="provider-usage-row"
            >
              <span class="provider-sub">{{ localizeUsageWindowLabel(win.label) }}</span>
              <UsageMeter
                :remaining="win.remaining_percent"
                :countdown="formatResetCountdown(win.resets_at, nowSec)"
                :tone="usagePaceTone(win, nowSec)"
              />
            </div>
            <div v-if="usage.windows.length" class="provider-usage-prefs">
              <div class="provider-usage-pref-row">
                <span class="provider-sub">{{ t('showInUsageBar') }}</span>
                <CatSwitch
                  :model-value="pref.visible"
                  :aria-label="`${provider.name}: ${t('showInUsageBar')}`"
                  @update:model-value="(val: boolean) => setProviderUsageVisible(usage.provider, val)"
                />
              </div>
              <div class="provider-usage-pref-row">
                <span class="provider-sub">{{ t('primaryQuotaWindow') }}</span>
                <div class="provider-usage-window-select">
                  <CatSelect
                    :model-value="pref.windowId"
                    :options="usageWindowOptions(usage)"
                    :title="t('primaryQuotaWindow')"
                    size="sm"
                    compact
                    @update:model-value="(val: string) => setProviderUsagePrimaryWindow(usage.provider, val)"
                  />
                </div>
              </div>
            </div>
          </template>
          <div v-else-if="usage.message" class="provider-sub mono">
            {{ t('limits') }} {{ localizeServerMessage(usage.message) }}
          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.codex-error { color: var(--ds-err); }
.settings-status-ok {
  font-size: var(--ds-text-sm);
  color: var(--ds-ok);
}

.provider-card--err {
  border-color: var(--ds-err-border);
  background: var(--ds-err-soft);
}

.provider-err-line {
  font-size: var(--ds-text-xs);
  color: var(--ds-err);
}

.provider-list {
  display: flex;
  flex-direction: column;
}

.provider-row {
  display: flex;
  flex-direction: column;
  border-bottom: 1px solid var(--ds-border-subtle);
}

.provider-row:last-child {
  border-bottom: 0;
}

.provider-row-head {
  display: flex;
  align-items: center;
  gap: 10px;
  width: 100%;
  padding: 12px 0;
  border: 0;
  background: transparent;
  color: inherit;
  text-align: left;
  cursor: pointer;
}

.provider-chev {
  flex: none;
  color: var(--ds-text-dim);
}

.provider-row-main {
  display: flex;
  flex-direction: column;
  gap: 2px;
  flex: 1 1 auto;
  min-width: 0;
}

.provider-row-right {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex: none;
}

.provider-row-right :deep(.cat-badge) {
  height: 18px;
  padding: 0 6px;
  font-size: 10.5px;
  border-color: transparent;
}

.provider-row-body {
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding: 4px 0 16px 22px;
}

.provider-acp-meta {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px 12px;
}

.provider-acp-lines {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.provider-acp-launch {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding-top: 8px;
  border-top: 1px solid var(--ds-border-subtle);
}

.provider-auth-warn {
  color: var(--ds-warn);
}

.provider-card-head :deep(.cat-badge) {
  border-color: transparent;
}

.provider-usage-block {
  margin-top: 4px;
  padding-top: 10px;
  border-top: 1px solid var(--ds-border-subtle);
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.provider-usage-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
}

.provider-usage-prefs {
  margin-top: 2px;
  padding-top: 8px;
  border-top: 1px solid var(--ds-border-subtle);
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.provider-usage-pref-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
}

.provider-usage-window-select {
  min-width: 150px;
  max-width: 220px;
}

.provider-token-details {
  margin-top: 4px;
}

.provider-token-summary {
  list-style: none;
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: var(--ds-text-xs);
  color: var(--ds-text-muted);
  cursor: pointer;
  user-select: none;
  transition: color var(--ds-dur-fast) var(--ds-ease);
}

.provider-token-summary::-webkit-details-marker {
  display: none;
}

.provider-token-summary::before {
  content: '▸';
  font-size: 10px;
  color: var(--ds-text-dim);
  transition: transform var(--ds-dur-fast) var(--ds-ease);
}

.provider-token-details[open] > .provider-token-summary::before {
  transform: rotate(90deg);
}

.provider-token-summary:hover {
  color: var(--ds-text);
}

.provider-token-body {
  margin-top: 8px;
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 8px;
}
</style>
