<script setup lang="ts">
import { computed } from 'vue';
import { formatResetCountdown, usagePaceTone, useProviderUsage } from '../composables/useProviderUsage';
import type { ProviderUsageStatus, ProviderUsageWindow } from '../types';
import UsageMeter from './UsageMeter.vue';

const { usageList, nowSec } = useProviderUsage();

function pickPrimaryWindow(item: ProviderUsageStatus): ProviderUsageWindow | null {
  if (!item.windows.length) return null;
  return item.windows.find((w) => w.id === 'weekly') ?? item.windows[0];
}

function buildTooltip(item: ProviderUsageStatus): string {
  const lines = [item.name];
  for (const w of item.windows) {
    const cd = formatResetCountdown(w.resets_at, nowSec.value);
    const rem = Math.round(w.remaining_percent);
    lines.push(`${w.label}: осталось ${rem}%${cd ? ` (сброс через ${cd})` : ''}`);
  }
  return lines.join('\n');
}

const readyItems = computed(() =>
  usageList.value
    .filter((item) => item.status === 'ready' && item.windows.length > 0)
    .map((item) => {
      const win = pickPrimaryWindow(item)!;
      return {
        provider: item.provider,
        label: item.provider === 'opencode-go' ? 'Go' : 'Codex',
        remaining: win.remaining_percent,
        countdown: formatResetCountdown(win.resets_at, nowSec.value),
        tone: usagePaceTone(win, nowSec.value),
        tooltip: buildTooltip(item),
      };
    }),
);
</script>

<template>
  <div v-if="readyItems.length" class="provider-usage-bar">
    <span v-for="item in readyItems" :key="item.provider" class="provider-usage-chip" :title="item.tooltip">
      <UsageMeter
        :label="item.label"
        :remaining="item.remaining"
        :countdown="item.countdown"
        :tone="item.tone"
        compact
      />
    </span>
  </div>
</template>

<style scoped>
.provider-usage-bar {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.provider-usage-chip {
  display: inline-flex;
  align-items: center;
}
</style>
