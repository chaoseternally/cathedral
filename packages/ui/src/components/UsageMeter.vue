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
    <span class="usage-meter-fill" :style="{ width: `${clamped}%` }" />
    <span class="usage-meter-text mono">
      <span v-if="label">{{ label }} · </span>
      <span>{{ clamped }}%</span>
      <span v-if="countdown" class="usage-meter-time">{{ countdown }}</span>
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
  min-width: 72px;
  height: var(--ds-ctrl-xs);
  border-radius: var(--ds-radius-md);
  font-size: 11px;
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

.usage-meter-text {
  position: relative;
  display: inline-flex;
  align-items: center;
  gap: 4px;
  width: 100%;
  justify-content: space-between;
  color: var(--text);
  white-space: nowrap;
}

.usage-meter-time {
  color: var(--text-muted);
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
