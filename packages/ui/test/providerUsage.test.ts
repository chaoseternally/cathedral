import test from 'node:test';
import assert from 'node:assert/strict';
import { setLocale, t } from '../src/i18n/index.ts';
import {
  PROVIDER_USAGE_PREFS_STORAGE_KEY,
  buildUsageBarItems,
  getProviderUsagePref,
  isProviderPlugin,
  loadProviderUsagePrefs,
  pickPrimaryUsageWindow,
  providerUsageDisplayLabel,
  resolveProviderUsage,
  saveProviderUsagePrefs,
  updateProviderUsagePref,
} from '../src/providerUsagePrefs.ts';
import type { ProviderUsageStatus } from '../src/types.ts';

function memoryStorage(initial: Record<string, string> = {}): Storage {
  const data = new Map(Object.entries(initial));
  return {
    get length() {
      return data.size;
    },
    clear() {
      data.clear();
    },
    getItem(key: string) {
      return data.has(key) ? data.get(key)! : null;
    },
    key(index: number) {
      return [...data.keys()][index] ?? null;
    },
    removeItem(key: string) {
      data.delete(key);
    },
    setItem(key: string, value: string) {
      data.set(key, String(value));
    },
  };
}

function makeUsage(overrides: Partial<ProviderUsageStatus> = {}): ProviderUsageStatus {
  return {
    provider: 'custom-plugin-acp',
    name: 'Custom Plugin',
    status: 'ready',
    message: '',
    checked_at: 1_000,
    windows: [
      {
        id: 'five-hour',
        label: '5 hours',
        short_label: '5h',
        used_percent: 20,
        remaining_percent: 80,
        period_seconds: 18_000,
        resets_at: 1_000 + 3600,
        limited: false,
      },
      {
        id: 'weekly',
        label: 'Week',
        short_label: 'wk',
        used_percent: 45,
        remaining_percent: 55,
        period_seconds: 604_800,
        resets_at: 1_000 + 86_400,
        limited: false,
      },
    ],
    ...overrides,
  };
}

test('load/save/update provider usage prefs persist locally and drop invalid entries', () => {
  const storage = memoryStorage();
  assert.deepEqual(loadProviderUsagePrefs(storage), {});

  let prefs = updateProviderUsagePref({}, 'codex-acp', { visible: false });
  prefs = updateProviderUsagePref(prefs, 'custom-plugin-acp', { windowId: 'five-hour' });
  saveProviderUsagePrefs(prefs, storage);

  assert.deepEqual(loadProviderUsagePrefs(storage), {
    'codex-acp': { visible: false },
    'custom-plugin-acp': { windowId: 'five-hour' },
  });

  // Resetting to defaults removes the entry cleanly.
  prefs = updateProviderUsagePref(prefs, 'codex-acp', { visible: true });
  prefs = updateProviderUsagePref(prefs, 'custom-plugin-acp', { windowId: '' });
  assert.deepEqual(prefs, {});

  // Malformed JSON and non-object shapes are ignored safely.
  storage.setItem(PROVIDER_USAGE_PREFS_STORAGE_KEY, '{not-json');
  assert.deepEqual(loadProviderUsagePrefs(storage), {});
  storage.setItem(PROVIDER_USAGE_PREFS_STORAGE_KEY, '["bad"]');
  assert.deepEqual(loadProviderUsagePrefs(storage), {});
  storage.setItem(
    PROVIDER_USAGE_PREFS_STORAGE_KEY,
    JSON.stringify({ ok: { visible: false, windowId: ' w1 ' }, bad: 'nope', empty: {} }),
  );
  assert.deepEqual(loadProviderUsagePrefs(storage), { ok: { visible: false, windowId: 'w1' } });
});

test('pickPrimaryUsageWindow respects explicit windowId and falls back to weekly then first', () => {
  const usage = makeUsage();
  assert.equal(pickPrimaryUsageWindow(usage)?.id, 'weekly');
  assert.equal(pickPrimaryUsageWindow(usage, 'five-hour')?.id, 'five-hour');
  assert.equal(pickPrimaryUsageWindow(usage, 'missing-window')?.id, 'weekly');

  const noWeekly = makeUsage({
    windows: [
      { ...usage.windows[0], id: 'daily' },
      { ...usage.windows[0], id: 'monthly' },
    ],
  });
  assert.equal(pickPrimaryUsageWindow(noWeekly)?.id, 'daily');
  assert.equal(pickPrimaryUsageWindow(noWeekly, 'monthly')?.id, 'monthly');
  assert.equal(pickPrimaryUsageWindow(makeUsage({ windows: [] })), null);
});

test('resolveProviderUsage handles Codex id when both enabled vs only openai-codex enabled', () => {
  const bothEnabled = [makeUsage({ provider: 'codex-acp', name: 'Codex' })];
  assert.equal(resolveProviderUsage(bothEnabled, 'codex-acp')?.provider, 'codex-acp');
  assert.equal(resolveProviderUsage(bothEnabled, 'openai-codex')?.provider, 'codex-acp');

  const onlyOpenAiCodex = [makeUsage({ provider: 'openai-codex', name: 'Codex' })];
  assert.equal(resolveProviderUsage(onlyOpenAiCodex, 'openai-codex')?.provider, 'openai-codex');
  assert.equal(resolveProviderUsage(onlyOpenAiCodex, 'codex-acp'), null);

  const pluginUsage = [makeUsage({ provider: 'acme-acp', name: 'Acme AI' })];
  assert.equal(resolveProviderUsage(pluginUsage, 'acme-acp')?.provider, 'acme-acp');
  assert.equal(resolveProviderUsage(pluginUsage, 'other-acp'), null);
});

test('buildUsageBarItems supports plugin providers generically without hardcoded labels', () => {
  const items = [
    makeUsage({ provider: 'opencode-go', name: 'OpenCode Go' }),
    makeUsage({ provider: 'codex-acp', name: 'Codex' }),
    makeUsage({ provider: 'acme-plugin-acp', name: 'Acme Cloud' }),
    makeUsage({ provider: 'unnamed-plugin', name: '   ' }),
    makeUsage({ provider: 'offline-plugin', name: 'Offline', status: 'unavailable' }),
  ];

  const prefs = {
    'opencode-go': { visible: false },
    'acme-plugin-acp': { windowId: 'five-hour' },
  };

  assert.equal(providerUsageDisplayLabel(items[0]), 'OpenCode Go');
  assert.equal(providerUsageDisplayLabel(items[3]), 'unnamed-plugin');

  const chips = buildUsageBarItems(items, prefs, 1_000, {
    formatResetCountdown: (resetsAt, now) => `${Math.round((resetsAt - now) / 3600)}h`,
    usagePaceTone: (win) => (win.remaining_percent < 60 ? 'warn' : 'ok'),
    localizeWindowLabel: (label) => label,
    remainingText: 'left',
    resetInText: 'reset in',
  });

  assert.deepEqual(
    chips.map((c) => ({ provider: c.provider, label: c.label, windowId: c.windowId, tone: c.tone })),
    [
      { provider: 'codex-acp', label: 'Codex', windowId: 'weekly', tone: 'warn' },
      { provider: 'acme-plugin-acp', label: 'Acme Cloud', windowId: 'five-hour', tone: 'ok' },
      { provider: 'unnamed-plugin', label: 'unnamed-plugin', windowId: 'weekly', tone: 'warn' },
    ],
  );
  assert.match(chips[1].tooltip, /Acme Cloud/);
  assert.match(chips[1].tooltip, /5 hours: left 80% \(reset in 1h\)/);
  assert.match(chips[1].tooltip, /Week: left 55% \(reset in 24h\)/);
});

test('getProviderUsagePref defaults to visible with auto window', () => {
  assert.deepEqual(getProviderUsagePref({}, 'anything'), { visible: true, windowId: '' });
});

test('isProviderPlugin matches llm_provider/acp_provider ports and provider plugin_id', () => {
  assert.equal(
    isProviderPlugin({ id: 'p-acp', core_ports: [{ port: 'acp_provider', mode: 'wrap', priority: 0 }] }),
    true,
  );
  assert.equal(
    isProviderPlugin({ id: 'p-llm', core_ports: [{ port: 'llm_provider', mode: 'wrap', priority: 0 }] }),
    true,
  );
  assert.equal(
    isProviderPlugin({ id: 'builtin-opencode', core_ports: [] }, [{ plugin_id: 'builtin-opencode' }]),
    true,
  );
  assert.equal(
    isProviderPlugin({ id: 'git-plugin', core_ports: [{ port: 'git', mode: 'wrap', priority: 0 }] }, [
      { plugin_id: 'builtin-opencode' },
    ]),
    false,
  );
});

test('usage bar config strings are localized in en and ru', () => {
  setLocale('en');
  assert.equal(t('showInUsageBar'), 'Show in top bar');
  assert.equal(t('primaryQuotaWindow'), 'Primary quota window');
  assert.equal(t('autoQuotaWindow'), 'Auto (default)');

  setLocale('ru');
  assert.equal(t('showInUsageBar'), 'Показывать в верхней панели');
  assert.equal(t('primaryQuotaWindow'), 'Основное окно лимита');
  assert.equal(t('autoQuotaWindow'), 'Авто (по умолчанию)');
});
