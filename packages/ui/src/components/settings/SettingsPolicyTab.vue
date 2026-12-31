<script setup lang="ts">
import { t } from '../../i18n/index.ts';
import { computed } from 'vue';
import { useWorkspace } from '../../context';
import type { PermissionLevel, PolicyProfile } from '../../types';
import { CatBadge, CatButton, CatSwitch } from '../../ui';
import PolicyRuleList from '../PolicyRuleList.vue';
import type { EffectKey } from '../../policy';

const workspace = useWorkspace();
const { policyProfile, policySaving, policyStatus, savePolicyProfile } = workspace;

interface PolicyPreset {
  id: string;
  label: string;
  hint: string;
  danger?: boolean;
  profile: PolicyProfile;
}

const PRESETS: PolicyPreset[] = [
  {
    id: 'safe',
    get label() { return t('safe'); },
    get hint() { return t('allowReadsAskBeforeWritesAnd'); },
    profile: {
      fs_read: 'allow',
      fs_write: 'ask',
      shell: 'ask',
      net: 'deny',
      mcp: 'ask',
      subagent: 'allow',
      use_bwrap: true,
      bwrap_net: false,
    },
  },
  {
    id: 'readonly',
    label: 'Read-only',
    get hint() { return t('allowOnlyFileReadsAndSubagents'); },
    profile: {
      fs_read: 'allow',
      fs_write: 'deny',
      shell: 'deny',
      net: 'deny',
      mcp: 'deny',
      subagent: 'allow',
      use_bwrap: true,
      bwrap_net: false,
    },
  },
  {
    id: 'yolo',
    label: 'YOLO',
    get hint() { return t('runAllActionsAutomaticallyWithoutConfirmation'); },
    danger: true,
    profile: {
      fs_read: 'allow',
      fs_write: 'allow',
      shell: 'allow',
      net: 'allow',
      mcp: 'allow',
      subagent: 'allow',
      use_bwrap: true,
      bwrap_net: true,
    },
  },
];

function matchesPreset(current: PolicyProfile, target: PolicyProfile): boolean {
  return (
    current.fs_read === target.fs_read &&
    current.fs_write === target.fs_write &&
    current.shell === target.shell &&
    current.net === target.net &&
    current.mcp === target.mcp &&
    current.subagent === target.subagent
  );
}

const activePresetId = computed(() => {
  const found = PRESETS.find((preset) => matchesPreset(policyProfile.value, preset.profile));
  return found ? found.id : 'custom';
});

function applyPreset(preset: PolicyPreset) {
  policyProfile.value = {
    ...preset.profile,
    use_bwrap: policyProfile.value.use_bwrap,
    bwrap_net: policyProfile.value.bwrap_net,
  };
  void savePolicyProfile(policyProfile.value);
}

function setEffectLevel(key: EffectKey, level: PermissionLevel | '') {
  if (!level) return;
  policyProfile.value = {
    ...policyProfile.value,
    [key]: level,
  };
}
</script>

<template>
  <div class="settings-section-head">
    <div>
      <h3>{{ t('permissionPolicy') }}</h3>
      <p class="settings-sub">
        {{ t('baseRulesForAgentToolsAnd') }}
      </p>
    </div>
  </div>

  <div class="policy-presets" role="group" :aria-label="t('permissionPresets')">
    <button
      v-for="preset in PRESETS"
      :key="preset.id"
      type="button"
      class="policy-preset-card"
      :class="{
        active: activePresetId === preset.id,
        danger: preset.danger,
      }"
      :disabled="policySaving"
      @click="applyPreset(preset)"
    >
      <div class="policy-preset-head">
        <span class="policy-preset-title">{{ preset.label }}</span>
        <CatBadge v-if="activePresetId === preset.id" :tone="preset.danger ? 'warn' : 'ok'" size="sm">{{ t('activePreset') }}</CatBadge>
      </div>
      <span class="policy-preset-hint">{{ preset.hint }}</span>
    </button>
  </div>

  <PolicyRuleList :levels="policyProfile" @update:level="setEffectLevel" />

  <CatSwitch
    v-model="policyProfile.use_bwrap"
    :label="t('bubblewrapBwrapShellSandbox')"
    :description="t('isolatesTheFilesystemForBashCommands')"
  />

  <CatSwitch
    v-if="policyProfile.use_bwrap"
    v-model="policyProfile.bwrap_net"
    :label="t('bwrapShellNet')"
    :description="t('bwrapShellNetDescription')"
  />

  <div class="card-actions">
    <CatButton variant="primary" size="sm" :loading="policySaving" @click="savePolicyProfile()">{{ t('save') }}</CatButton>
    <span v-if="policyStatus" class="settings-save-status">{{ policyStatus }}</span>
  </div>
</template>

<style scoped>
.policy-presets {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 8px;
}

@media (max-width: 560px) {
  .policy-presets {
    grid-template-columns: 1fr;
  }
}

.policy-preset-card {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 10px 12px;
  border-radius: var(--ds-radius-md);
  border: 1px solid var(--ds-border-subtle);
  background: var(--ds-bg-panel);
  color: var(--ds-text);
  text-align: left;
  cursor: pointer;
  transition: border-color var(--ds-dur-fast) var(--ds-ease), background-color var(--ds-dur-fast) var(--ds-ease);
}

.policy-preset-card:hover {
  border-color: var(--ds-border);
  background: var(--ds-bg-hover);
}

.policy-preset-card.active {
  border-color: var(--ds-accent-border);
  background: var(--ds-accent-soft);
}

.policy-preset-card.danger.active {
  border-color: var(--ds-warn-border);
  background: var(--ds-warn-soft);
}

.policy-preset-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
}

.policy-preset-head :deep(.cat-badge) {
  height: 18px;
  padding: 0 6px;
  font-size: 10.5px;
  border-color: transparent;
}

.policy-preset-title {
  font-size: var(--ds-text-sm);
  font-weight: 600;
}

.policy-preset-hint {
  font-size: var(--ds-text-xs);
  line-height: 1.4;
  color: var(--ds-text-muted);
}

.settings-save-status {
  margin-left: auto;
  font-size: var(--ds-text-xs);
  color: var(--ds-ok);
}
</style>
