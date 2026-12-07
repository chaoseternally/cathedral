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

const isYoloLike = computed(
  () => policyProfile.value.shell === 'allow' && policyProfile.value.fs_write === 'allow',
);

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

  <CatBadge
    v-if="isYoloLike"
    tone="warn"
    size="md"
    style="align-self: flex-start; white-space: normal; height: auto; padding: 4px 9px"
  >
    Запись файлов и shell выполняются без подтверждения. Рекомендуется оставлять песочницу bwrap включённой.
  </CatBadge>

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
    <span v-if="policyStatus" style="margin-left: auto; font-size: 12px; color: var(--ok)">{{ policyStatus }}</span>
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
  border-radius: 8px;
  border: 1px solid var(--border);
  background: var(--bg-soft);
  color: var(--text);
  text-align: left;
  cursor: pointer;
}

.policy-preset-card:hover {
  border-color: var(--border-strong, var(--accent));
}

.policy-preset-card.active {
  border-color: var(--accent);
  background: color-mix(in srgb, var(--accent) 10%, var(--bg-soft));
}

.policy-preset-card.danger.active {
  border-color: var(--warn, #d97706);
  background: color-mix(in srgb, var(--warn, #d97706) 12%, var(--bg-soft));
}

.policy-preset-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
}

.policy-preset-title {
  font-size: 13px;
  font-weight: 600;
}

.policy-preset-hint {
  font-size: 11px;
  line-height: 1.35;
  color: var(--muted);
}

.policy-rules {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.policy-rule-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 8px 10px;
  border-radius: 8px;
  border: 1px solid var(--border);
  background: var(--bg-soft);
}

.policy-rule-meta {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.policy-rule-label {
  font-size: 13px;
  font-weight: 500;
}

.policy-rule-desc {
  font-size: 11px;
  color: var(--muted);
}

.policy-segmented {
  display: inline-flex;
  border: 1px solid var(--border);
  border-radius: 6px;
  overflow: hidden;
  flex-shrink: 0;
}

.policy-seg-btn {
  padding: 4px 9px;
  font-size: 11px;
  border: none;
  border-right: 1px solid var(--border);
  background: transparent;
  color: var(--muted);
  cursor: pointer;
}

.policy-seg-btn:last-child {
  border-right: none;
}

.policy-seg-btn:hover {
  color: var(--text);
}

.policy-seg-btn.active {
  font-weight: 600;
  color: var(--text);
  background: var(--bg-elevated, var(--bg));
}

.policy-seg-btn.allow.active {
  color: var(--ok);
}

.policy-seg-btn.ask.active {
  color: var(--warn, #d97706);
}

.policy-seg-btn.deny.active {
  color: var(--err, #dc2626);
}
</style>
