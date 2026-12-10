<script setup lang="ts">
import { computed } from 'vue';
import { useWorkspace } from '../../context';
import type { PermissionLevel, PolicyProfile } from '../../types';
import { CatBadge, CatButton, CatSwitch } from '../../ui';

const workspace = useWorkspace();
const { policyProfile, policySaving, policyStatus, savePolicyProfile } = workspace;

type EffectKey = 'fs_read' | 'fs_write' | 'shell' | 'net' | 'mcp' | 'subagent';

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
    label: 'Безопасный',
    hint: 'Чтение разрешено, запись и shell с подтверждением, сеть запрещена',
    profile: {
      fs_read: 'allow',
      fs_write: 'ask',
      shell: 'ask',
      net: 'deny',
      mcp: 'ask',
      subagent: 'allow',
      use_bwrap: true,
    },
  },
  {
    id: 'readonly',
    label: 'Read-only',
    hint: 'Только чтение файлов и сабагенты; запись, shell, сеть и MCP запрещены',
    profile: {
      fs_read: 'allow',
      fs_write: 'deny',
      shell: 'deny',
      net: 'deny',
      mcp: 'deny',
      subagent: 'allow',
      use_bwrap: true,
    },
  },
  {
    id: 'yolo',
    label: 'YOLO',
    hint: 'Все действия выполняются автоматически без запросов подтверждения',
    danger: true,
    profile: {
      fs_read: 'allow',
      fs_write: 'allow',
      shell: 'allow',
      net: 'allow',
      mcp: 'allow',
      subagent: 'allow',
      use_bwrap: true,
    },
  },
];

const EFFECTS: Array<{ key: EffectKey; label: string; description: string }> = [
  { key: 'fs_read', label: 'Чтение файлов', description: 'read, glob, grep' },
  { key: 'fs_write', label: 'Запись и правка', description: 'write, edit' },
  { key: 'shell', label: 'Команды shell', description: 'bash-команды в рабочей директории' },
  { key: 'net', label: 'Сеть', description: 'web_fetch и сетевые запросы' },
  { key: 'mcp', label: 'MCP-инструменты', description: 'вызовы внешних MCP-серверов' },
  { key: 'subagent', label: 'Сабагенты', description: 'запуск и управление сабагентами' },
];

const LEVELS: Array<{ value: PermissionLevel; label: string }> = [
  { value: 'allow', label: 'Разрешить' },
  { value: 'ask', label: 'Спрашивать' },
  { value: 'deny', label: 'Запретить' },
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
  };
  void savePolicyProfile(policyProfile.value);
}

function setEffectLevel(key: EffectKey, level: PermissionLevel) {
  policyProfile.value = {
    ...policyProfile.value,
    [key]: level,
  };
}
</script>

<template>
  <div class="settings-section-head">
    <div>
      <h3>Политика прав</h3>
      <p class="settings-sub">
        Базовые правила для инструментов агента и ACP-провайдеров. Выберите пресет или настройте каждый эффект вручную.
      </p>
    </div>
  </div>

  <div class="policy-presets" role="group" aria-label="Пресеты политики прав">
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
        <CatBadge v-if="activePresetId === preset.id" :tone="preset.danger ? 'warn' : 'ok'" size="sm">Активен</CatBadge>
      </div>
      <span class="policy-preset-hint">{{ preset.hint }}</span>
    </button>
  </div>

  <div class="policy-rules">
    <div v-for="eff in EFFECTS" :key="eff.key" class="policy-rule-row">
      <div class="policy-rule-meta">
        <span class="policy-rule-label">{{ eff.label }}</span>
        <span class="policy-rule-desc">{{ eff.description }}</span>
      </div>
      <div class="policy-segmented" role="radiogroup" :aria-label="eff.label">
        <button
          v-for="opt in LEVELS"
          :key="opt.value"
          type="button"
          class="policy-seg-btn"
          :class="[
            opt.value,
            { active: policyProfile[eff.key] === opt.value },
          ]"
          :aria-checked="policyProfile[eff.key] === opt.value"
          role="radio"
          @click="setEffectLevel(eff.key, opt.value)"
        >
          {{ opt.label }}
        </button>
      </div>
    </div>
  </div>

  <CatSwitch
    v-model="policyProfile.use_bwrap"
    label="Песочница bubblewrap (bwrap) для shell"
    description="Изолирует файловую систему при запуске bash-команд; при запрете записи монтирует проект только для чтения"
  />

  <div class="card-actions">
    <CatButton variant="primary" size="sm" :loading="policySaving" @click="savePolicyProfile()">Сохранить</CatButton>
    <span v-if="policyStatus" class="settings-save-status">{{ policyStatus }}</span>
  </div>
</template>

<style scoped>
.policy-presets {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 8px;
}

.policy-preset-card {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 10px 12px;
  border-radius: var(--ds-radius-md);
  border: 1px solid var(--ds-border);
  background: var(--ds-bg-panel);
  color: var(--ds-text);
  text-align: left;
  cursor: pointer;
  transition: border-color var(--ds-dur-fast) var(--ds-ease), background-color var(--ds-dur-fast) var(--ds-ease);
}

.policy-preset-card:hover {
  border-color: var(--ds-border-strong);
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

.policy-preset-title {
  font-size: var(--ds-text-base);
  font-weight: 600;
}

.policy-preset-hint {
  font-size: var(--ds-text-xs);
  line-height: 1.4;
  color: var(--ds-text-muted);
}

.policy-rules {
  display: flex;
  flex-direction: column;
  flex: none;
  border: 1px solid var(--ds-border);
  border-radius: var(--ds-radius-md);
  background: var(--ds-bg-panel);
  overflow: hidden;
}

.policy-rule-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 7px 12px;
  border-bottom: 1px solid var(--ds-border-subtle);
}

.policy-rule-row:last-child {
  border-bottom: 0;
}

.policy-rule-meta {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.policy-rule-label {
  font-size: var(--ds-text-base);
  font-weight: 500;
  color: var(--ds-text);
}

.policy-rule-desc {
  font-size: var(--ds-text-xs);
  color: var(--ds-text-dim);
}

.policy-segmented {
  display: inline-flex;
  border: 1px solid var(--ds-border-strong);
  border-radius: var(--ds-radius-sm);
  background: var(--ds-bg);
  overflow: hidden;
  flex-shrink: 0;
}

.policy-seg-btn {
  padding: 5px 10px;
  font-size: var(--ds-text-xs);
  border: none;
  border-right: 1px solid var(--ds-border);
  background: transparent;
  color: var(--ds-text-muted);
  cursor: pointer;
  transition: background-color var(--ds-dur-fast) var(--ds-ease), color var(--ds-dur-fast) var(--ds-ease);
}

.policy-seg-btn:last-child {
  border-right: none;
}

.policy-seg-btn:hover {
  color: var(--ds-text);
  background: var(--ds-bg-hover);
}

.policy-seg-btn.active {
  font-weight: 600;
  color: var(--ds-text);
  background: var(--ds-bg-elev);
}

.policy-seg-btn.allow.active {
  color: var(--ds-ok);
  background: var(--ds-ok-soft);
}

.policy-seg-btn.ask.active {
  color: var(--ds-warn);
  background: var(--ds-warn-soft);
}

.policy-seg-btn.deny.active {
  color: var(--ds-err);
  background: var(--ds-err-soft);
}

.settings-save-status {
  margin-left: auto;
  font-size: var(--ds-text-sm);
  color: var(--ds-ok);
}
</style>
