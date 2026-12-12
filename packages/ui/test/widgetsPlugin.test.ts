import test from 'node:test';
import assert from 'node:assert/strict';
import { register } from 'node:module';

// widgetsPlugin.ts and loader.ts import extensionless (bundler-style).
register('./ts-extension-hooks.mjs', import.meta.url);

const plugin = await import('../src/plugins/builtins/widgetsPlugin.ts');
const { builtinUiModules } = await import('../src/plugins/loader.ts');
const { api } = await import('../src/api.ts');
import type { CathedralUiApi } from '../src/plugins/types.ts';

const uiStub = { pluginId: 'cathedral-widgets', projectId: '' } as unknown as CathedralUiApi;

test('cathedral-widgets is registered as a builtin UI module', async () => {
  assert.equal(typeof builtinUiModules['cathedral-widgets'], 'function');
  const module = await builtinUiModules['cathedral-widgets']();
  assert.equal(typeof module.activate, 'function');
  assert.equal(typeof module.deactivate, 'function');
});

test('widgets plugin toggles the enabled flag on activate/deactivate', () => {
  assert.equal(plugin.widgetsPluginEnabled.value, false);
  plugin.activate(uiStub);
  assert.equal(plugin.widgetsPluginEnabled.value, true);

  plugin.deactivate();
  assert.equal(plugin.widgetsPluginEnabled.value, false);
  // Deactivating twice is a no-op (the host also disposes on toggle-off).
  plugin.deactivate();
  assert.equal(plugin.widgetsPluginEnabled.value, false);

  // Re-activation (re-enabling the plugin) flips the flag back on.
  plugin.activate(uiStub);
  assert.equal(plugin.widgetsPluginEnabled.value, true);
  plugin.deactivate();
  assert.equal(plugin.widgetsPluginEnabled.value, false);
});

test('api widget repair methods mount under the cathedral-widgets plugin routes', async () => {
  const urls: string[] = [];
  const originalFetch = globalThis.fetch;
  globalThis.fetch = (async (url: string) => {
    urls.push(String(url));
    return {
      ok: true,
      status: 200,
      json: async () => (urls.length === 1 ? { code: 'x', provider: 'p', model: 'm' } : { updated: true }),
      text: async () => '',
    };
  }) as never;
  try {
    await api.widgetRepair('ses 1', {
      original: '<div/>',
      original_error: 'boom',
      error: 'boom',
      attempt: 1,
      limit: 3,
    });
    await api.widgetPatch('ses/1', 'msg 1', { original_code: 'a', repaired_code: 'b' });
    assert.deepEqual(urls, [
      '/api/plugins/cathedral-widgets/api/sessions/ses%201/widget-repair',
      '/api/plugins/cathedral-widgets/api/sessions/ses%2F1/messages/msg%201/widget-patch',
    ]);
  } finally {
    globalThis.fetch = originalFetch;
  }
});
