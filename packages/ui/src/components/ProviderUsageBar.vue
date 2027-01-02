<script setup lang="ts">
import { localizeUsageWindowLabel, t } from '../i18n/index.ts';
import { computed, nextTick, onBeforeUnmount, ref } from 'vue';
import { formatResetCountdown, usagePaceTone, useProviderUsage } from '../composables/useProviderUsage';
import { buildUsageBarItems } from '../providerUsagePrefs.ts';
import UsageMeter from './UsageMeter.vue';

const { usageList, usagePrefs, nowSec } = useProviderUsage();

const readyItems = computed(() =>
  buildUsageBarItems(usageList.value, usagePrefs.value, nowSec.value, {
    formatResetCountdown,
    usagePaceTone,
    localizeWindowLabel: localizeUsageWindowLabel,
    remainingText: t('remaining'),
    resetInText: t('resetIn'),
  }),
);

interface PopoverWindow {
  id: string;
  label: string;
  remaining: number;
  countdown: string;
  tone: 'ok' | 'warn' | 'err';
  active: boolean;
}

const activeProvider = ref<string | null>(null);
const popoverEl = ref<HTMLElement | null>(null);
const popoverStyle = ref<Record<string, string>>({});
const inheritedTheme = ref('blooming-dark');
let anchorEl: HTMLElement | null = null;
let closeTimer: number | null = null;

const activePopover = computed(() => {
  if (!activeProvider.value) return null;
  const chip = readyItems.value.find((item) => item.provider === activeProvider.value);
  const raw = usageList.value.find((item) => item.provider === activeProvider.value);
  if (!chip || !raw) return null;
  const windows: PopoverWindow[] = raw.windows.map((win) => ({
    id: win.id,
    label: localizeUsageWindowLabel(win.label),
    remaining: Math.max(0, Math.min(100, Math.round(win.remaining_percent))),
    countdown: formatResetCountdown(win.resets_at, nowSec.value),
    tone: usagePaceTone(win, nowSec.value),
    active: win.id === chip.windowId,
  }));
  return {
    provider: chip.provider,
    label: chip.label,
    windows,
  };
});

function clearCloseTimer() {
  if (closeTimer !== null) {
    window.clearTimeout(closeTimer);
    closeTimer = null;
  }
}

function placePopover() {
  const anchor = anchorEl;
  const pop = popoverEl.value;
  if (!anchor || !pop || !anchor.isConnected) {
    activeProvider.value = null;
    return;
  }
  const rect = anchor.getBoundingClientRect();
  const popRect = pop.getBoundingClientRect();
  const vw = window.innerWidth;
  const vh = window.innerHeight;
  const margin = 8;
  const gap = 7;

  let left = rect.left + rect.width / 2 - popRect.width / 2;
  left = Math.max(margin, Math.min(vw - popRect.width - margin, left));

  const belowSpace = vh - rect.bottom - gap - margin;
  const top =
    belowSpace >= popRect.height || rect.top < popRect.height + gap + margin
      ? Math.min(vh - popRect.height - margin, rect.bottom + gap)
      : Math.max(margin, rect.top - popRect.height - gap);

  popoverStyle.value = {
    left: `${Math.round(left)}px`,
    top: `${Math.round(top)}px`,
  };
}

function openPopover(provider: string, target: HTMLElement) {
  clearCloseTimer();
  anchorEl = target;
  const host = target.closest<HTMLElement>('[data-ds-theme], [data-theme]');
  inheritedTheme.value =
    host?.getAttribute('data-ds-theme') || host?.getAttribute('data-theme') || 'blooming-dark';
  activeProvider.value = provider;
  void nextTick(() => placePopover());
}

function scheduleClose() {
  clearCloseTimer();
  closeTimer = window.setTimeout(() => {
    activeProvider.value = null;
    anchorEl = null;
  }, 90);
}

function closeNow() {
  clearCloseTimer();
  activeProvider.value = null;
  anchorEl = null;
}

onBeforeUnmount(clearCloseTimer);
</script>

<template>
  <div v-if="readyItems.length" class="provider-usage-bar">
    <span
      v-for="item in readyItems"
      :key="item.provider"
      class="provider-usage-chip"
      tabindex="0"
      data-tooltip-suppress
      :aria-label="item.tooltip"
      @mouseenter="openPopover(item.provider, $event.currentTarget as HTMLElement)"
      @mouseleave="scheduleClose"
      @focus="openPopover(item.provider, $event.currentTarget as HTMLElement)"
      @blur="closeNow"
    >
      <UsageMeter
        :label="item.label"
        :remaining="item.remaining"
        :countdown="item.countdown"
        :tone="item.tone"
        compact
      />
    </span>

    <Teleport to="body">
      <div
        v-if="activePopover"
        ref="popoverEl"
        role="tooltip"
        class="usage-popover ds-scope"
        :data-ds-theme="inheritedTheme"
        :style="popoverStyle"
        @mouseenter="clearCloseTimer"
        @mouseleave="scheduleClose"
      >
        <div class="usage-popover__head">{{ activePopover.label }}</div>
        <div class="usage-popover__rows">
          <div
            v-for="win in activePopover.windows"
            :key="win.id"
            class="usage-popover__row"
            :class="[`tone-${win.tone}`, { 'is-active': win.active }]"
          >
            <div class="usage-popover__meta">
              <span class="usage-popover__label">{{ win.label }}</span>
              <span class="usage-popover__pct ds-mono">{{ win.remaining }}%</span>
            </div>
            <div class="usage-popover__track" aria-hidden="true">
              <div class="usage-popover__bar" :style="{ width: `${win.remaining}%` }" />
            </div>
            <div v-if="win.countdown" class="usage-popover__reset ds-mono">
              {{ t('resetIn') }} {{ win.countdown }}
            </div>
          </div>
        </div>
      </div>
    </Teleport>
  </div>
</template>

<style scoped>
.provider-usage-bar {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  max-width: 100%;
  overflow-x: auto;
  overflow-y: hidden;
  scrollbar-width: none;
}

.provider-usage-bar::-webkit-scrollbar {
  display: none;
}

.provider-usage-chip {
  display: inline-flex;
  align-items: center;
  flex: none;
  border-radius: var(--ds-radius-sm);
}

@media (max-width: 720px) {
  .provider-usage-bar {
    display: none;
  }
}
</style>

<style>
.usage-popover {
  position: fixed;
  z-index: 9999;
  min-width: 236px;
  max-width: min(320px, calc(100vw - 16px));
  padding: 10px 12px;
  border-radius: var(--ds-radius-lg);
  border: 1px solid var(--ds-border-strong);
  background: var(--ds-bg-elev);
  color: var(--ds-text);
  box-shadow: var(--ds-shadow-popover);
  display: flex;
  flex-direction: column;
  gap: 9px;
  animation: usage-popover-in 120ms var(--ds-ease-out, cubic-bezier(0.16, 1, 0.3, 1));
}

@keyframes usage-popover-in {
  from {
    opacity: 0;
    transform: translateY(-2px) scale(0.98);
  }
  to {
    opacity: 1;
    transform: none;
  }
}

@media (prefers-reduced-motion: reduce) {
  .usage-popover {
    animation: none;
  }
}

.usage-popover__head {
  font-size: var(--ds-text-sm);
  font-weight: 600;
  color: var(--ds-text);
  line-height: 1.25;
}

.usage-popover__rows {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.usage-popover__row {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.usage-popover__meta {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 12px;
  font-size: var(--ds-text-xs);
}

.usage-popover__label {
  color: var(--ds-text-muted);
}

.usage-popover__row.is-active .usage-popover__label {
  color: var(--ds-text);
  font-weight: 500;
}

.usage-popover__pct {
  font-weight: 600;
  color: var(--ds-text);
}

.usage-popover__row.tone-warn .usage-popover__pct {
  color: var(--ds-warn);
}

.usage-popover__row.tone-err .usage-popover__pct {
  color: var(--ds-err);
}

.usage-popover__track {
  height: 4px;
  border-radius: 99px;
  background: var(--ds-bg-active);
  overflow: hidden;
}

.usage-popover__bar {
  height: 100%;
  border-radius: 99px;
  background: var(--ds-ok);
  transition: width 180ms ease;
}

.usage-popover__row.tone-warn .usage-popover__bar {
  background: var(--ds-warn);
}

.usage-popover__row.tone-err .usage-popover__bar {
  background: var(--ds-err);
}

.usage-popover__reset {
  font-size: 10.5px;
  color: var(--ds-text-dim);
  line-height: 1.2;
}
</style>
