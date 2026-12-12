import test from 'node:test';
import assert from 'node:assert/strict';
import { register } from 'node:module';
import { ref } from 'vue';

// worktreePlugin.ts and loader.ts import extensionless (bundler-style).
register('./ts-extension-hooks.mjs', import.meta.url);

const { createPluginLoader, builtinUiModules } = await import('../src/plugins/loader.ts');
const { createPluginHost } = await import('../src/plugins/pluginHost.ts');
const { api } = await import('../src/api.ts');
import type { WorkspaceContext } from '../src/context.ts';

type AnyRecord = Record<string, unknown>;

function pluginInfo(overrides: AnyRecord = {}): AnyRecord {
  return {
    id: 'cathedral-worktree',
    name: 'Git Worktrees',
    version: '1.0.0',
    description: 'Per-session isolated git worktrees',
    api_version: 1,
    source: 'builtin',
    enabled: true,
    capabilities: ['fs_read', 'fs_write'],
    entry_url: null,
    style_urls: [],
    theme_urls: [],
    shell_override: false,
    prompts_dir: null,
    error_text: null,
    has_core: true,
    core_status: 'stopped',
    core_ports: [],
    requires: ['cathedral-git'],
    dependents: [],
    ...overrides,
  };
}

test('cathedral-worktree builtin UI module activates via PluginLoader and deactivates cleanly', async () => {
  assert.equal(typeof builtinUiModules['cathedral-worktree'], 'function');
  const loads: string[] = [];
  const workspace = {
    activeProject: ref({ id: 'prj_1' }),
    loadSessions: async (projectId = '') => {
      loads.push(projectId);
      return [];
    },
  } as unknown as WorkspaceContext;

  let listing: AnyRecord[] = [pluginInfo()];
  const originalListPlugins = api.listPlugins;
  api.listPlugins = (async () => ({ plugins: listing, conflicts: [] })) as never;
  const host = createPluginHost(workspace);
  const loader = createPluginLoader(host, workspace);
  try {
    await loader.sync();
    assert.equal(loader.plugins.value[0].id, 'cathedral-worktree');
    assert.deepEqual(loader.plugins.value[0].requires, ['cathedral-git']);
    // Activation reloads sessions so worktree flags are current (the
    // immediate watch plus the loader's post-sync pluginsVersion bump).
    assert.deepEqual(loads, ['prj_1', 'prj_1']);
    const primed = loads.length;

    // Toggling off (including a cascade from cathedral-git, which the
    // backend reports as enabled=false here) stops the reload watch.
    listing = [pluginInfo({ enabled: false })];
    await loader.sync();
    await loader.sync();
    assert.equal(loads.length, primed);
    assert.deepEqual(loader.runtimeErrors.value, {});
  } finally {
    api.listPlugins = originalListPlugins;
    await loader.stop();
    host.dispose();
  }
});

test('api worktree methods mount under the cathedral-worktree plugin routes', async () => {
  const urls: string[] = [];
  const originalFetch = globalThis.fetch;
  globalThis.fetch = (async (url: string) => {
    urls.push(String(url));
    return {
      ok: true,
      status: 200,
      json: async () => ({ id: 'ses_1' }),
      text: async () => '',
    };
  }) as never;
  try {
    await api.enableWorktree('ses_1', 'main');
    await api.worktreeStatus('ses_1');
    await api.mergeWorktree('ses_1', { strategy: 'merge', auto_commit: false });
    await api.discardWorktree('ses_1', true);
    assert.deepEqual(urls, [
      '/api/plugins/cathedral-worktree/api/sessions/ses_1/worktree',
      '/api/plugins/cathedral-worktree/api/sessions/ses_1/worktree/status',
      '/api/plugins/cathedral-worktree/api/sessions/ses_1/worktree/merge',
      '/api/plugins/cathedral-worktree/api/sessions/ses_1/worktree/discard',
    ]);
  } finally {
    globalThis.fetch = originalFetch;
  }
});
