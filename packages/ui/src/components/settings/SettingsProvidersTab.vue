<script setup lang="ts">
import { computed } from 'vue';
import { useWorkspace } from '../../context';
import { CatBadge, CatButton, CatIcon, CatInput } from '../../ui';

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
  'agy-acp': 'Установи agy CLI в PATH',
  'codex-acp': 'Установи codex-acp (или codex + npx) в PATH',
  'opencode-acp': 'Установи opencode CLI в PATH',
};

function isAcpProvider(id: string): boolean {
  return id in acpInstallHints;
}

function modelCountFor(providerId: string): number {
  return availableModels.value.filter((model) => model.provider === providerId).length;
}
</script>

<template>
  <div class="settings-section-head">
    <div>
      <h3>Провайдеры моделей</h3>
      <p class="settings-sub">Ключи шифруются локально (AES-256-GCM, 0600) и никогда не отдаются обратно в браузер.</p>
    </div>
    <CatButton variant="secondary" size="sm" :loading="modelsLoading" @click="refreshModels(true)">
      <CatIcon v-if="!modelsLoading" name="refresh" :size="13" />
      {{ modelsLoading ? 'Обновление…' : 'Обновить модели' }}
    </CatButton>
  </div>

  <CatBadge v-if="providerStatusMsg" tone="ok" size="md" style="align-self: flex-start">{{ providerStatusMsg }}</CatBadge>
  <div v-if="modelErrorEntries.length" class="provider-card" style="border-color: var(--err)">
    <div
      v-for="[provider, error] in modelErrorEntries"
      :key="provider"
      class="mono"
      style="font-size: 11.5px; color: var(--err)"
    >
      {{ provider }}: {{ error }}
    </div>
  </div>

  <div v-for="provider in providers" :key="provider.id" class="provider-card">
    <div class="provider-card-head">
      <div>
        <div class="provider-title">{{ provider.name }}</div>
        <div class="provider-sub">{{ provider.subtitle }}</div>
      </div>
      <CatBadge :tone="provider.configured ? 'ok' : 'neutral'" mono :dot="provider.configured">
        {{
          provider.configured
            ? provider.source + (provider.masked_hint ? ' · ' + provider.masked_hint : '')
            : 'не настроен'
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
            ? 'Ключ сохранён (' + provider.masked_hint + ') — введи новый для замены'
            : 'Вставь OpenCode Go API key'
        "
      />
      <div class="card-actions">
        <CatButton variant="primary" size="sm" @click="saveOpenCode">Сохранить</CatButton>
        <CatButton v-if="provider.source === 'vault'" variant="danger" size="sm" @click="disconnectProvider('opencode-go')">
          Отключить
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
            ? 'Токен сохранён (' + provider.masked_hint + ') — введи новый для замены'
            : 'Вставь OAuth access token'
        "
      />
      <div class="card-actions">
        <CatButton variant="secondary" size="sm" @click="startCodexOAuth">Войти через OAuth (PKCE)</CatButton>
        <CatButton variant="primary" size="sm" @click="saveCodex">Сохранить токен</CatButton>
        <CatButton v-if="provider.source === 'vault'" variant="danger" size="sm" @click="disconnectProvider('openai-codex')">
          Отключить
        </CatButton>
      </div>
    </div>

    <div v-else-if="isAcpProvider(provider.id)" class="provider-sub mono">
      {{
        provider.configured
          ? `Подключён локально · найдено моделей: ${modelCountFor(provider.id)}`
          : acpInstallHints[provider.id]
      }}
    </div>
  </div>
</template>
