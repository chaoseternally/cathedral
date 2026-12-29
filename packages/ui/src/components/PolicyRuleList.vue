<script setup lang="ts">
import { t } from '../i18n/index.ts';
import { computed } from 'vue';
import type { PermissionLevel } from '../types';
import {
  PERMISSION_LEVELS,
  POLICY_EFFECTS,
  type EffectKey,
  type PolicyLevels,
} from '../policy';

const props = defineProps<{
  levels: PolicyLevels;
  /** Offer an explicit "inherit" choice (role overrides) before the three levels. */
  allowInherit?: boolean;
  ariaLabelPrefix?: string;
}>();

const emit = defineEmits<{
  (event: 'update:level', effect: EffectKey, level: PermissionLevel | ''): void;
}>();

const options = computed(() =>
  props.allowInherit
    ? [{ value: '' as const, get label() { return t('default'); } }, ...PERMISSION_LEVELS]
    : PERMISSION_LEVELS,
);

function ariaPrefix(): string {
  return props.ariaLabelPrefix || t('policy');
}
</script>

<template>
  <div class="policy-rules">
    <div v-for="eff in POLICY_EFFECTS" :key="eff.key" class="policy-rule-row">
      <div class="policy-rule-meta">
        <span class="policy-rule-label">{{ eff.label }}</span>
        <span class="policy-rule-desc">{{ eff.description }}</span>
      </div>
      <div class="policy-segmented" role="radiogroup" :aria-label="`${ariaPrefix()}: ${eff.label}`">
        <button
          v-for="opt in options"
          :key="opt.value || 'inherit'"
          type="button"
          class="policy-seg-btn"
          :class="[
            opt.value || 'inherit',
            { active: (levels[eff.key] ?? '') === opt.value },
          ]"
          :aria-checked="(levels[eff.key] ?? '') === opt.value"
          role="radio"
          @click="emit('update:level', eff.key, opt.value)"
        >
          {{ opt.label }}
        </button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.policy-rules {
  display: flex;
  flex-direction: column;
  flex: none;
  border: 1px solid var(--ds-border-subtle);
  border-radius: var(--ds-radius-md);
  background: var(--ds-bg-panel);
  overflow: hidden;
}

.policy-rule-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 8px 12px;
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
  font-size: var(--ds-text-sm);
  font-weight: 500;
  color: var(--ds-text);
}

.policy-rule-desc {
  font-size: var(--ds-text-xs);
  color: var(--ds-text-dim);
}

.policy-segmented {
  display: inline-flex;
  border: 1px solid var(--ds-border);
  border-radius: var(--ds-radius-sm);
  background: var(--ds-bg);
  overflow: hidden;
  flex-shrink: 0;
}

.policy-seg-btn {
  padding: 4px 9px;
  font-size: var(--ds-text-xs);
  border: none;
  border-right: 1px solid var(--ds-border-subtle);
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

.policy-seg-btn.inherit.active {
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
</style>
