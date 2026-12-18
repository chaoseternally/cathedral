import { t } from '../i18n/index.ts';
import { onMounted, onUnmounted, ref, shallowRef } from 'vue';
import { api } from '../api';
import {
  loadProviderUsagePrefs,
  saveProviderUsagePrefs,
  updateProviderUsagePref,
  type ProviderUsageBarPrefs,
} from '../providerUsagePrefs.ts';
import type { ProviderUsageStatus, ProviderUsageWindow } from '../types';

const usageList = shallowRef<ProviderUsageStatus[]>([]);
const usageLoading = ref(false);
const usageError = ref('');
const nowSec = ref(Math.floor(Date.now() / 1000));
const usagePrefs = ref<ProviderUsageBarPrefs>(loadProviderUsagePrefs());

export function setProviderUsageVisible(usageId: string, visible: boolean): void {
  usagePrefs.value = updateProviderUsagePref(usagePrefs.value, usageId, { visible });
  saveProviderUsagePrefs(usagePrefs.value);
}

export function setProviderUsagePrimaryWindow(usageId: string, windowId: string): void {
  usagePrefs.value = updateProviderUsagePref(usagePrefs.value, usageId, { windowId });
  saveProviderUsagePrefs(usagePrefs.value);
}

let subscribers = 0;
let pollTimer: number | null = null;
let tickTimer: number | null = null;
let inflight: Promise<void> | null = null;

export async function refreshProviderUsage(force = false): Promise<void> {
  if (inflight && !force) return inflight;
  usageLoading.value = true;
  usageError.value = '';
  const run = api
    .providerUsage(force)
    .then((res) => {
      if (inflight !== run) return;
      usageList.value = res.providers ?? [];
      nowSec.value = Math.floor(Date.now() / 1000);
    })
    .catch((err) => {
      if (inflight !== run) return;
      usageError.value = err instanceof Error ? err.message : String(err);
    })
    .finally(() => {
      if (inflight !== run) return;
      usageLoading.value = false;
      inflight = null;
    });
  inflight = run;
  return run;
}

export function formatResetCountdown(resetsAt: number, currentSec = nowSec.value): string {
  if (!resetsAt || resetsAt <= currentSec) return '';
  const diff = resetsAt - currentSec;
  const days = Math.floor(diff / 86400);
  const hours = Math.floor((diff % 86400) / 3600);
  const mins = Math.floor((diff % 3600) / 60);
  if (days > 0) return `${days}${t('dayUnit')} ${hours}${t('hourUnit')}`;
  if (hours > 0) return `${hours}${t('hourUnit')} ${mins}${t('shortMinute')}`;
  return `${Math.max(1, mins)}${t('shortMinute')}`;
}

export function usagePaceTone(win: ProviderUsageWindow, currentSec = nowSec.value): 'ok' | 'warn' | 'err' {
  if (win.limited || win.remaining_percent <= 5) return 'err';
  if (win.remaining_percent <= 20) return 'warn';
  if (win.resets_at > currentSec && win.period_seconds > 0) {
    const remainingTimeRatio = Math.min(1, (win.resets_at - currentSec) / win.period_seconds);
    const remainingQuotaRatio = win.remaining_percent / 100;
    if (remainingQuotaRatio + 0.15 < remainingTimeRatio) return 'warn';
  }
  return 'ok';
}

export function useProviderUsage() {
  onMounted(() => {
    subscribers += 1;
    if (subscribers === 1) {
      void refreshProviderUsage(false);
      pollTimer = window.setInterval(() => {
        if (document.visibilityState === 'visible') {
          void refreshProviderUsage(false);
        }
      }, 60_000);
      tickTimer = window.setInterval(() => {
        nowSec.value = Math.floor(Date.now() / 1000);
      }, 30_000);
    }
  });

  onUnmounted(() => {
    subscribers = Math.max(0, subscribers - 1);
    if (subscribers === 0) {
      if (pollTimer !== null) {
        clearInterval(pollTimer);
        pollTimer = null;
      }
      if (tickTimer !== null) {
        clearInterval(tickTimer);
        tickTimer = null;
      }
    }
  });

  return {
    usageList,
    usageLoading,
    usageError,
    nowSec,
    usagePrefs,
    refreshProviderUsage,
    setProviderUsageVisible,
    setProviderUsagePrimaryWindow,
  };
}
