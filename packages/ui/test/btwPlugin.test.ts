import test from 'node:test';
import assert from 'node:assert/strict';
import { register } from 'node:module';
import { ref } from 'vue';

// btwPlugin.ts and loader.ts import extensionless (bundler-style).
register('./ts-extension-hooks.mjs', import.meta.url);

const { createPluginLoader, builtinUiModules } = await import('../src/plugins/loader.ts');
const { createPluginHost } = await import('../src/plugins/pluginHost.ts');
const { api } = await import('../src/api.ts');
import type { WorkspaceContext } from '../src/context.ts';

type AnyRecord = Record<string, unknown>;

function pluginInfo(overrides: AnyRecord = {}): AnyRecord {
  return {
    id: 'cathedral-btw',
    name: 'Side Chat (/btw)',
    version: '1.0.0',
    description: 'Ephemeral side-chat (/btw) running in parallel without modifying session history',
    api_version: 1,
    source: 'builtin',
    enabled: true,
    capabilities: ['net'],
    entry_url: null,
    style_urls: [],
    theme_urls: [],
    shell_override: false,
    prompts_dir: null,
    error_text: null,
    has_core: true,
    core_status: 'stopped',
    core_ports: [],
    ...overrides,
  };
}

test('cathedral-btw builtin UI module activates via PluginLoader and deactivates cleanly', async () => {
  assert.equal(typeof builtinUiModules['cathedral-btw'], 'function');
  const started: string[] = [];
  const notices: string[] = [];
  const closed: string[] = [];
  const btwBySession = ref<Record<string, unknown>>({
    ses_1: { session_id: 'ses_1', btw_id: 'btw_1', question: 'q', text: '', tools: [], status: 'running', error: '' },
  });
  const workspace = {
    activeProject: ref(null),
    btwBySession,
    startBtw: async (sessionId: string, question: string) => {
      started.push(`${sessionId}:${question}`);
    },
    showNotice: (text: string) => {
      notices.push(text);
    },
    closeBtw: (sessionId: string) => {
      closed.push(sessionId);
      btwBySession.value = { ...btwBySession.value, [sessionId]: null };
    },
  } as unknown as WorkspaceContext;

  let listing: AnyRecord[] = [pluginInfo()];
  const originalListPlugins = api.listPlugins;
  api.listPlugins = (async () => ({ plugins: listing, conflicts: [] })) as never;
  const host = createPluginHost(workspace);
  const loader = createPluginLoader(host, workspace);
  try {
    await loader.sync();
    assert.equal(loader.plugins.value[0].source, 'builtin');
    assert.equal(loader.plugins.value[0].default_enabled, true);
    assert.equal(host.slashCommands.value.length, 1);
    const command = host.slashCommands.value[0].value;
    assert.equal(command.name, 'btw');
    assert.equal(command.source, 'builtin');

    await command.execute('  что в проекте?  ', { sessionId: 'ses_1', projectId: '' });
    assert.deepEqual(started, ['ses_1:что в проекте?']);

    // A bare `/btw` keeps the draft (false) and explains instead of starting.
    const empty = await command.execute('   ', { sessionId: 'ses_1', projectId: '' });
    assert.equal(empty, false);
    assert.deepEqual(notices, ['Укажите вопрос после /btw.']);
    assert.deepEqual(started, ['ses_1:что в проекте?']);

    // Toggling off: the slash command disappears and open overlays close.
    listing = [pluginInfo({ enabled: false })];
    await loader.sync();
    assert.equal(host.slashCommands.value.length, 0);
    assert.deepEqual(closed, ['ses_1']);
    assert.deepEqual(loader.runtimeErrors.value, {});
  } finally {
    api.listPlugins = originalListPlugins;
    await loader.stop();
    host.dispose();
  }
});

test('api.startBtw/cancelBtw mount under the cathedral-btw plugin route', async () => {
  const urls: string[] = [];
  const originalFetch = globalThis.fetch;
  globalThis.fetch = (async (url: string) => {
    urls.push(String(url));
    return {
      ok: true,
      status: 200,
      json: async () => ({ btw_id: 'btw_1', session_id: 'ses_1', status: 'streaming', cancelled: false }),
      text: async () => '',
    };
  }) as never;
  try {
    await api.startBtw('ses_1', 'привет?');
    await api.cancelBtw('ses_1');
    assert.deepEqual(urls, [
      '/api/plugins/cathedral-btw/api/sessions/ses_1/btw',
      '/api/plugins/cathedral-btw/api/sessions/ses_1/btw/cancel',
    ]);
  } finally {
    globalThis.fetch = originalFetch;
  }
});
