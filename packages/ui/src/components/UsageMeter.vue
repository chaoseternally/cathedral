<script setup lang="ts">
import { computed } from 'vue';

const props = defineProps<{
  remaining: number;
  label?: string;
  countdown?: string;
  tone?: 'ok' | 'warn' | 'err';
  compact?: boolean;
}>();

const clamped = computed(() => Math.max(0, Math.min(100, Math.round(props.remaining))));
</script>

<template>
  <span class="usage-meter" :class="[tone ? `tone-${tone}` : 'tone-ok', { compact }]">
    <span v-if="!compact" class="usage-meter-fill" :style="{ width: `${clamped}%` }" />
    <span class="usage-meter-text mono">
      <span v-if="label" class="usage-meter-label">{{ label }}</span>
      <span class="usage-meter-pct">{{ clamped }}%</span>
      <span v-if="countdown" class="usage-meter-time">{{ countdown }}</span>
    </span>
    <span v-if="compact" class="usage-meter-track" aria-hidden="true">
      <span class="usage-meter-bar" :style="{ width: `${clamped}%` }" />
    </span>
  </span>
</template>

<style scoped>
.usage-meter {
  position: relative;
  display: inline-flex;
  align-items: center;
  min-width: 92px;
  height: 26px;
  padding: 0 8px;
  border-radius: var(--ds-radius-sm);
  border: 1px solid var(--border);
  background: var(--bg-elev);
  overflow: hidden;
  font-size: 11px;
  line-height: 1;
}

.usage-meter.compact {
  min-width: 0;
  height: var(--ds-ctrl-xs);
  padding: 0 7px 2px;
  border-radius: var(--ds-radius-sm);
  border-color: transparent;
  background: transparent;
  font-size: 11px;
  transition: background-color var(--ds-dur-fast) var(--ds-ease);
}

.usage-meter.compact:hover {
  background: var(--bg-hover);
}

.usage-meter-fill {
  position: absolute;
  inset: 0 auto 0 0;
  opacity: 0.22;
  background: var(--ok);
}

.usage-meter.tone-warn .usage-meter-fill {
  background: var(--warn);
}

.usage-meter.tone-err .usage-meter-fill {
  background: var(--err);
  opacity: 0.3;
}

.usage-meter-track {
  position: absolute;
  left: 7px;
  right: 7px;
  bottom: 2px;
  height: 2px;
  border-radius: 99px;
  background: var(--border-subtle);
  overflow: hidden;
}

.usage-meter-bar {
  display: block;
  height: 100%;
  border-radius: 99px;
  background: var(--ok);
  opacity: 0.8;
  transition: width 200ms ease;
}

.usage-meter.tone-warn .usage-meter-bar {
  background: var(--warn);
  opacity: 0.9;
}

.usage-meter.tone-err .usage-meter-bar {
  background: var(--err);
  opacity: 0.95;
}

.usage-meter-text {
  position: relative;
  display: inline-flex;
  align-items: center;
  gap: 5px;
  width: 100%;
  justify-content: space-between;
  color: var(--text);
  white-space: nowrap;
}

.usage-meter.compact .usage-meter-label {
  color: var(--text-muted);
}

.usage-meter.compact .usage-meter-pct {
  color: var(--text);
  font-weight: 500;
}

.usage-meter-time {
  color: var(--text-dim);
  font-size: 10px;
}

@media (max-width: 1500px) {
  .usage-meter-time {
    display: none;
  }
  .usage-meter.compact {
    min-width: 0;
  }
}
</style>
