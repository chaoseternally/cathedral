import type { ExtendedPluginInfo, ProviderStatus, ProviderUsageStatus, ProviderUsageWindow } from './types';

export interface ProviderUsageBarPref {
  visible?: boolean;
  windowId?: string;
}

export type ProviderUsageBarPrefs = Record<string, ProviderUsageBarPref>;

export interface ResolvedProviderUsagePref {
  visible: boolean;
  windowId: string;
}

export interface ProviderUsageBarChip {
  provider: string;
  label: string;
  windowId: string;
  remaining: number;
  countdown: string;
  tone: 'ok' | 'warn' | 'err';
  tooltip: string;
}

export const PROVIDER_USAGE_PREFS_STORAGE_KEY = 'cathedral.providerUsageBarPrefs';

function defaultStorage(): Storage | null {
  try {
    return (globalThis as { localStorage?: Storage }).localStorage ?? null;
  } catch {
    return null;
  }
}

export function loadProviderUsagePrefs(storage: Storage | null = defaultStorage()): ProviderUsageBarPrefs {
  if (!storage) return {};
  try {
    const raw = storage.getItem(PROVIDER_USAGE_PREFS_STORAGE_KEY);
    if (!raw) return {};
    const parsed: unknown = JSON.parse(raw);
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return {};
    const out: ProviderUsageBarPrefs = {};
    for (const [id, entry] of Object.entries(parsed)) {
      if (!id || !entry || typeof entry !== 'object' || Array.isArray(entry)) continue;
      const candidate = entry as Record<string, unknown>;
      const clean: ProviderUsageBarPref = {};
      if (typeof candidate.visible === 'boolean') clean.visible = candidate.visible;
      if (typeof candidate.windowId === 'string' && candidate.windowId.trim()) {
        clean.windowId = candidate.windowId.trim();
      }
      if (Object.keys(clean).length > 0) out[id] = clean;
    }
    return out;
  } catch {
    return {};
  }
}

export function saveProviderUsagePrefs(
  prefs: ProviderUsageBarPrefs,
  storage: Storage | null = defaultStorage(),
): void {
  if (!storage) return;
  try {
    storage.setItem(PROVIDER_USAGE_PREFS_STORAGE_KEY, JSON.stringify(prefs));
  } catch {
    // Blocked storage only drops persistence; current session keeps working.
  }
}

export function getProviderUsagePref(prefs: ProviderUsageBarPrefs, usageId: string): ResolvedProviderUsagePref {
  const entry = prefs[usageId];
  return {
    visible: entry?.visible ?? true,
    windowId: entry?.windowId ?? '',
  };
}

export function updateProviderUsagePref(
  prefs: ProviderUsageBarPrefs,
  usageId: string,
  patch: Partial<ResolvedProviderUsagePref>,
): ProviderUsageBarPrefs {
  if (!usageId) return prefs;
  const current = getProviderUsagePref(prefs, usageId);
  const nextVisible = patch.visible ?? current.visible;
  const nextWindowId = (patch.windowId ?? current.windowId).trim();
  const next: ProviderUsageBarPrefs = { ...prefs };
  if (nextVisible && !nextWindowId) {
    delete next[usageId];
    return next;
  }
  const clean: ProviderUsageBarPref = {};
  if (!nextVisible) clean.visible = false;
  if (nextWindowId) clean.windowId = nextWindowId;
  next[usageId] = clean;
  return next;
}

/**
 * Resolves the `/api/providers/usage` entry for a provider card.
 * Codex reports `codex-acp` when both `codex-acp` and `openai-codex` are enabled,
 * and `openai-codex` when only `openai-codex` is enabled.
 */
export function resolveProviderUsage(
  usageList: readonly ProviderUsageStatus[],
  providerId: string,
): ProviderUsageStatus | null {
  const exact = usageList.find((u) => u.provider === providerId);
  if (exact) return exact;
  if (providerId === 'openai-codex') {
    return usageList.find((u) => u.provider === 'codex-acp') ?? null;
  }
  return null;
}

export function pickPrimaryUsageWindow(
  item: ProviderUsageStatus,
  preferredWindowId = '',
): ProviderUsageWindow | null {
  if (!item.windows.length) return null;
  if (preferredWindowId) {
    const selected = item.windows.find((w) => w.id === preferredWindowId);
    if (selected) return selected;
  }
  return item.windows.find((w) => w.id === 'weekly' || w.id.endsWith('-weekly')) ?? item.windows[0];
}

/** Generic label derived solely from the usage payload (no hardcoded provider map). */
export function providerUsageDisplayLabel(item: Pick<ProviderUsageStatus, 'provider' | 'name'>): string {
  return item.name.trim() || item.provider;
}

export function buildUsageBarItems(
  usageList: readonly ProviderUsageStatus[],
  prefs: ProviderUsageBarPrefs,
  nowSec: number,
  helpers: {
    formatResetCountdown: (resetsAt: number, currentSec: number) => string;
    usagePaceTone: (win: ProviderUsageWindow, currentSec: number) => 'ok' | 'warn' | 'err';
    localizeWindowLabel: (label: string) => string;
    remainingText: string;
    resetInText: string;
  },
): ProviderUsageBarChip[] {
  const out: ProviderUsageBarChip[] = [];
  for (const item of usageList) {
    if (item.status !== 'ready' || !item.windows.length) continue;
    const pref = getProviderUsagePref(prefs, item.provider);
    if (!pref.visible) continue;
    const win = pickPrimaryUsageWindow(item, pref.windowId);
    if (!win) continue;
    const label = providerUsageDisplayLabel(item);
    const lines = [label];
    for (const w of item.windows) {
      const cd = helpers.formatResetCountdown(w.resets_at, nowSec);
      const rem = Math.round(w.remaining_percent);
      lines.push(
        `${helpers.localizeWindowLabel(w.label)}: ${helpers.remainingText} ${rem}%${cd ? ` (${helpers.resetInText} ${cd})` : ''}`,
      );
    }
    out.push({
      provider: item.provider,
      label,
      windowId: win.id,
      remaining: win.remaining_percent,
      countdown: helpers.formatResetCountdown(win.resets_at, nowSec),
      tone: helpers.usagePaceTone(win, nowSec),
      tooltip: lines.join('\n'),
    });
  }
  return out;
}

export function isProviderPlugin(
  info: Pick<ExtendedPluginInfo, 'id' | 'core_ports'>,
  providers: readonly Pick<ProviderStatus, 'plugin_id'>[] = [],
): boolean {
  if (providers.some((provider) => provider.plugin_id === info.id)) return true;
  const ports = Array.isArray(info.core_ports) ? info.core_ports : [];
  return ports.some((binding) => binding.port === 'llm_provider' || binding.port === 'acp_provider');
}
