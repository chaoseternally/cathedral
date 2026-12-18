<script setup lang="ts">
import { localizeServerMessage, localizeUsageWindowLabel, t } from '../../i18n/index.ts';
import { computed, reactive, watch } from 'vue';
import { useWorkspace } from '../../context';
import { formatResetCountdown, usagePaceTone, useProviderUsage } from '../../composables/useProviderUsage';
import type { ProviderStatus } from '../../types';
import { CatBadge, CatButton, CatIcon, CatInput, CatTextarea } from '../../ui';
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

const { usageList, usageLoading, nowSec, refreshProviderUsage } = useProviderUsage();

function usageFor(providerId: string) {
  const mapped = providerId === 'openai-codex' ? 'codex-acp' : providerId;
  return usageList.value.find((u) => u.provider === mapped) ?? null;
}
</script>

<template>
  <div class="settings-section-head">
    <div>
      <h3>{{ t('modelProviders') }}</h3>
      <p class="settings-sub">{{ t('keysAreEncryptedLocallyAES256') }}</p>
    </div>
    <div class="card-actions">
      <CatButton variant="secondary" size="sm" :loading="usageLoading" @click="refreshProviderUsage(true)">
        <CatIcon v-if="!usageLoading" name="refresh" :size="13" />
        {{ usageLoading ? t('loadingLimits') : t('refreshLimits') }}
      </CatButton>
      <CatButton variant="secondary" size="sm" :loading="modelsLoading" @click="refreshModels(true)">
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

  <div v-for="provider in providers" :key="provider.id" class="provider-card">
    <div class="provider-card-head">
      <div>
        <div class="provider-title">{{ provider.name }}</div>
        <div class="provider-sub">{{ localizeServerMessage(provider.subtitle) }}</div>
      </div>
      <CatBadge :tone="provider.configured ? 'ok' : 'neutral'" mono :dot="provider.configured">
        {{
          provider.configured
            ? provider.source + (provider.masked_hint ? ' · ' + provider.masked_hint : '')
            : t('unconfigured')
        }}
      </CatBadge>
    </div>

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
      <CatInput
        v-model="codexToken"
        type="password"
        label="OAuth Access Token"
        size="sm"
        :placeholder="
          provider.configured
            ? t('tokenSaved') + provider.masked_hint + t('enterAReplacement')
            : t('pasteOAuthAccessToken')
        "
      />
      <div class="card-actions">
        <CatButton variant="secondary" size="sm" @click="startCodexOAuth">{{ t('signInViaOAuthPKCE') }}</CatButton>
        <CatButton variant="primary" size="sm" @click="saveCodex">{{ t('saveToken') }}</CatButton>
        <CatButton v-if="provider.source === 'vault'" variant="danger" size="sm" @click="disconnectProvider('openai-codex')">
          {{ t('disconnect') }}
        </CatButton>
      </div>
    </div>

    <div v-else-if="isAcpProvider(provider)" class="field-grid">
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
      <div class="card-actions">
        <CatButton variant="secondary" size="sm" @click="workspace.checkAcpAuth(provider.id, true)">
          {{ t('checkSignIn') }}
        </CatButton>
      </div>
      <CatInput
        v-model="acpLaunchFor(provider.id).command"
        :label="t('launchCommand')"
        size="sm"
        mono
        :placeholder="t('commandBlankForProviderPATH')"
      />
      <CatTextarea
        v-model="acpLaunchFor(provider.id).args_text"
        :rows="3"
        mono
        :placeholder="t('argumentsOnePerLineBlankFor')"
      />
      <CatTextarea
        v-model="acpLaunchFor(provider.id).env_text"
        :rows="3"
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

    <div v-else-if="provider.plugin_id" class="field-grid">
      <div class="provider-sub mono">
        {{ t('connectedModels') }}: {{ modelCountFor(provider.id) }} · plugin:{{ provider.plugin_id }}
      </div>
      <div v-if="provider.base_url" class="provider-sub mono">{{ provider.base_url }}</div>
    </div>

    <div
      v-if="provider.configured && usageFor(provider.id)"
      class="provider-usage-block"
    >
      <template v-if="usageFor(provider.id)?.status === 'ready'">
        <div
          v-for="win in usageFor(provider.id)?.windows"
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
      </template>
      <div v-else-if="usageFor(provider.id)?.message" class="provider-sub mono">
        {{ t('limits') }} {{ localizeServerMessage(usageFor(provider.id)?.message) }}
      </div>
    </div>
  </div>
</template>

<style scoped>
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

.provider-auth-warn {
  color: var(--ds-warn);
}

.provider-usage-block {
  margin-top: 4px;
  padding-top: 8px;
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
</style>
