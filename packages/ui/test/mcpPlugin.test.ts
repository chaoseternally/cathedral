import test from 'node:test';
import assert from 'node:assert/strict';
import { register } from 'node:module';
import { defineComponent, h, onMounted, ref, watch } from 'vue';

// mcpPlugin.ts imports types extensionless (bundler-style).
register('./ts-extension-hooks.mjs', import.meta.url);

const plugin = await import('../src/plugins/builtins/mcpPlugin.ts');
const { builtinUiModules } = await import('../src/plugins/loader.ts');
const { api } = await import('../src/api.ts');
import type { CathedralUiApi } from '../src/plugins/types.ts';

function uiStub(loadSkills: () => Promise<void>): CathedralUiApi {
  return {
    pluginId: 'cathedral-mcp',
    projectId: '',
    workspace: { loadSkills },
    vue: { watch, defineComponent, ref, h, onMounted },
    pluginsVersion: ref(0),
  } as unknown as CathedralUiApi;
}

test('cathedral-mcp is registered as a builtin UI module', async () => {
  assert.equal(typeof builtinUiModules['cathedral-mcp'], 'function');
  const module = await builtinUiModules['cathedral-mcp']();
  assert.equal(typeof module.activate, 'function');
  assert.equal(typeof module.deactivate, 'function');
});

test('mcp plugin sets the enabled flag on activate and clears it on deactivate', async () => {
  let loads = 0;
  const ui = uiStub(async () => {
    loads += 1;
  });
  assert.equal(plugin.mcpPluginEnabled.value, false);
  plugin.activate(ui);
  assert.equal(plugin.mcpPluginEnabled.value, true);
  assert.equal(loads, 1);

  plugin.deactivate();
  assert.equal(plugin.mcpPluginEnabled.value, false);
  // Deactivating twice is a no-op.
  plugin.deactivate();
  assert.equal(plugin.mcpPluginEnabled.value, false);
});

test('mcp plugin activation survives a failing workspace load', async () => {
  const ui = uiStub(async () => {
    throw new Error('plugin route missing');
  });
  plugin.activate(ui);
  assert.equal(plugin.mcpPluginEnabled.value, true);
  plugin.deactivate();
  assert.equal(plugin.mcpPluginEnabled.value, false);
});

test('api MCP methods mount under the cathedral-mcp plugin routes', async () => {
  const urls: string[] = [];
  const originalFetch = globalThis.fetch;
  globalThis.fetch = (async (url: string) => {
    urls.push(String(url));
    return {
      ok: true,
      status: 200,
      json: async () => ({ servers: [] }),
      text: async () => '',
    };
  }) as never;
  try {
    await api.listMCP();
    await api.addMCP({ name: 'local-mcp', command: 'echo', args: ['hello'], url: '' } as never);
    await api.deleteMCP('mcp_1/x');
    assert.deepEqual(urls, [
      '/api/plugins/cathedral-mcp/api/servers',
      '/api/plugins/cathedral-mcp/api/servers',
      '/api/plugins/cathedral-mcp/api/servers/mcp_1%2Fx',
    ]);
  } finally {
    globalThis.fetch = originalFetch;
  }
});
