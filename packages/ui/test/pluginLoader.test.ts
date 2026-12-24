import test from 'node:test';
import assert from 'node:assert/strict';
import { register } from 'node:module';
import { ref } from 'vue';

// loader.ts imports `../api` extensionless (bundler-style); resolve `.ts`.
register('./ts-extension-hooks.mjs', import.meta.url);

const { createPluginLoader, normalizePluginInfo, builtinUiModules } = await import('../src/plugins/loader.ts');
const { createPluginHost } = await import('../src/plugins/pluginHost.ts');
const { api } = await import('../src/api.ts');
import type { WorkspaceContext } from '../src/context.ts';
import type { PluginModule } from '../src/plugins/types.ts';
import { defineComponent, h } from 'vue';

type AnyRecord = Record<string, unknown>;

function pluginInfo(overrides: AnyRecord = {}): AnyRecord {
  return {
    id: 'cathedral-prompts',
    name: 'Prompts',
    version: '1.0.0',
    description: '',
    api_version: 1,
    source: 'builtin',
    enabled: true,
    capabilities: [],
    entry_url: null,
    style_urls: [],
    theme_urls: [],
    shell_override: false,
    prompts_dir: null,
    error_text: null,
    has_core: false,
    core_status: 'stopped',
    core_ports: [],
    ...overrides,
  };
}

function workspaceStub(): WorkspaceContext {
  return { activeProject: ref(null) } as unknown as WorkspaceContext;
}

test('normalizePluginInfo defaults Wave-0 graph fields defensively', () => {
  const builtin = normalizePluginInfo(pluginInfo() as never);
  assert.equal(builtin.default_enabled, true);
  assert.deepEqual(builtin.requires, []);
  assert.deepEqual(builtin.dependents, []);

  const external = normalizePluginInfo(
    pluginInfo({ id: 'ext', source: 'global', default_enabled: true, requires: ['a', 1, 'b'], dependents: 'x' }) as never,
  );
  assert.equal(external.default_enabled, true);
  assert.deepEqual(external.requires, ['a', 'b']);
  assert.deepEqual(external.dependents, []);

  const builtinOptOut = normalizePluginInfo(
    pluginInfo({ id: 'off', source: 'builtin', default_enabled: false }) as never,
  );
  assert.equal(builtinOptOut.default_enabled, false);

  const projectDefault = normalizePluginInfo(pluginInfo({ id: 'p', source: 'project' }) as never);
  assert.equal(projectDefault.default_enabled, false);

  // Older daemons omit declarative settings; the loader fills `[]` and
  // keeps a declared list untouched.
  assert.deepEqual(builtin.settings, []);
  const declared = [{ key: 'retries', label: 'Retries' }];
  const withSettings = normalizePluginInfo(pluginInfo({ settings: declared }) as never);
  assert.deepEqual(withSettings.settings, declared);
});

test('loader activates and deactivates a builtin UI module from the registry', async () => {
  const calls: string[] = [];
  const builtinModule: PluginModule = {
    activate(ui) {
      calls.push(`activate:${ui.pluginId}`);
      ui.registerSlashCommand({ name: 'prompt-cmd', description: '', execute: () => {} });
      ui.registerSlotItem('cathedral-prompts:toolbar', {
        id: 'tb',
        component: defineComponent({ setup: () => () => h('i', {}, 'tb') }),
      });
    },
    deactivate() {
      calls.push('deactivate:cathedral-prompts');
    },
  };

  let listing: AnyRecord[] = [pluginInfo()];
  const originalListPlugins = api.listPlugins;
  api.listPlugins = (async () => ({ plugins: listing, conflicts: [] })) as never;
  const host = createPluginHost(workspaceStub());
  const loader = createPluginLoader(host, workspaceStub(), {
    builtinUiModules: { 'cathedral-prompts': async () => builtinModule },
  });
  try {
    await loader.sync();
    assert.deepEqual(calls, ['activate:cathedral-prompts']);
    assert.equal(host.slashCommands.value.length, 1);
    assert.equal(host.slotItems('cathedral-prompts:toolbar').value.length, 1);
    assert.equal(loader.plugins.value[0].source, 'builtin');
    assert.equal(loader.plugins.value[0].default_enabled, true);

    // Toggling off in /api/plugins: sync deactivates the module and host
    // contributions (slash commands + sub-slot items) disappear.
    listing = [pluginInfo({ enabled: false })];
    await loader.sync();
    assert.deepEqual(calls, ['activate:cathedral-prompts', 'deactivate:cathedral-prompts']);
    assert.equal(host.slashCommands.value.length, 0);
    assert.equal(host.slotItems('cathedral-prompts:toolbar').value.length, 0);
    assert.deepEqual(loader.runtimeErrors.value, {});

    // A builtin id in the registry with an entry_url still goes through
    // the external path and must not load the builtin module.
    listing = [
      pluginInfo({ id: 'cathedral-prompts', entry_url: 'https://example.invalid/entry.js' }),
    ];
    await loader.sync();
    assert.equal(calls.length, 2);
    assert.ok(loader.runtimeErrors.value['cathedral-prompts']);
  } finally {
    api.listPlugins = originalListPlugins;
    await loader.stop();
    host.dispose();
  }
});

test('setPluginEnabled sends enable_dependencies and surfaces cascaded_disabled', async () => {
  const requests: { url: string; body: AnyRecord }[] = [];
  const originalFetch = globalThis.fetch;
  globalThis.fetch = (async (url: string, init: { body?: string }) => {
    requests.push({ url, body: JSON.parse(init.body ?? '{}') });
    return {
      ok: true,
      json: async () => ({ enabled: false, cascaded_disabled: ['cathedral-worktree'] }),
    };
  }) as never;
  try {
    const plain = await api.setPluginEnabled('cathedral-git', false, 'p1');
    assert.deepEqual(requests[0].body, { enabled: false });
    assert.match(requests[0].url, /\/api\/plugins\/cathedral-git\?project_id=p1/);
    assert.equal(plain.enabled, false);
    assert.deepEqual(plain.cascaded_disabled, ['cathedral-worktree']);

    await api.setPluginEnabled('cathedral-worktree', true, '', { enable_dependencies: true });
    assert.deepEqual(requests[1].body, { enabled: true, enable_dependencies: true });
  } finally {
    globalThis.fetch = originalFetch;
  }
});

test('cathedral-prompts builtin UI module activates via callBackend and deactivates cleanly', async () => {
  assert.equal(typeof builtinUiModules['cathedral-prompts'], 'function');
  const backendCalls: { pluginId: string; projectId: string; path: string; body?: unknown }[] = [];
  const sent: string[] = [];
  const backend = async (pluginId: string, projectId: string, path: string, init?: RequestInit) => {
    backendCalls.push({
      pluginId,
      projectId,
      path,
      body: init?.body ? JSON.parse(String(init.body)) : undefined,
    });
    if (path === '/prompts') {
      return {
        ok: true,
        status: 200,
        json: async () => ({
          prompts: [
            { name: 'review', description: 'Review code', content: 'Review $1', source: 'project', path: '/p/review.md' },
          ],
        }),
        text: async () => '',
      } as Response;
    }
    if (path === '/prompts/review/expand') {
      return {
        ok: true,
        status: 200,
        json: async () => ({ name: 'review', text: 'Review src/a.js' }),
        text: async () => '',
      } as Response;
    }
    return { ok: false, status: 404, json: async () => ({}), text: async () => 'not found' } as Response;
  };
  const workspace = {
    activeProject: ref(null),
    sendChatMessage: async (_sessionId: string, text: string) => {
      sent.push(text);
    },
  } as unknown as WorkspaceContext;

  let listing: AnyRecord[] = [pluginInfo()];
  const originalListPlugins = api.listPlugins;
  api.listPlugins = (async () => ({ plugins: listing, conflicts: [] })) as never;
  const host = createPluginHost(workspace, backend as never);
  const loader = createPluginLoader(host, workspace);
  try {
    await loader.sync();
    for (let i = 0; i < 50 && host.slashCommands.value.length === 0; i++) {
      await new Promise((resolve) => setTimeout(resolve, 5));
    }
    assert.equal(loader.plugins.value[0].source, 'builtin');
    assert.equal(loader.plugins.value[0].default_enabled, true);
    assert.equal(loader.plugins.value[0].enabled, true);
    assert.equal(host.slashCommands.value.length, 1);
    assert.equal(host.slashCommands.value[0].value.name, 'review');
    assert.ok(backendCalls.some((call) => call.pluginId === 'cathedral-prompts' && call.path === '/prompts'));

    const command = host.slashCommands.value[0].value;
    await command.execute('"src/a.js" --all', { sessionId: 's1', projectId: '' });
    assert.deepEqual(sent, ['Review src/a.js']);
    assert.ok(
      backendCalls.some(
        (call) =>
          call.path === '/prompts/review/expand' &&
          typeof call.body === 'object' &&
          (call.body as AnyRecord).args === '"src/a.js" --all',
      ),
    );

    listing = [pluginInfo({ enabled: false })];
    await loader.sync();
    assert.equal(host.slashCommands.value.length, 0);
    assert.deepEqual(loader.runtimeErrors.value, {});
  } finally {
    api.listPlugins = originalListPlugins;
    await loader.stop();
    host.dispose();
  }
});

test('loader ignores builtin plugins without a registered UI module', async () => {
  const originalListPlugins = api.listPlugins;
  api.listPlugins = (async () => ({
    plugins: [pluginInfo({ id: 'cathedral-git', name: 'Git' })],
    conflicts: [],
  })) as never;
  const host = createPluginHost(workspaceStub());
  const loader = createPluginLoader(host, workspaceStub());
  try {
    await loader.sync();
    assert.equal(loader.plugins.value.length, 1);
    assert.deepEqual(loader.runtimeErrors.value, {});
  } finally {
    api.listPlugins = originalListPlugins;
    await loader.stop();
    host.dispose();
  }
});

test('startup imports concurrently and starts hooks in list order without waiting for async activation', async () => {
  const workspace = workspaceStub();
  workspace.activeProject.value = { id: 'project' } as never;
  const calls: string[] = [];
  const original = api.listPlugins;
  api.listPlugins = (async (id: string) => {
    calls.push(id);
    return { plugins: ['a', 'b'].map(id => pluginInfo({ id })) };
  }) as never;
  const first = Promise.withResolvers<PluginModule>();
  const slow = Promise.withResolvers<void>();
  const loader = createPluginLoader(createPluginHost(workspace), workspace, {
    builtinUiModules: {
      a: () => first.promise,
      b: async () => {
        calls.push('import b');
        return { activate() { calls.push('activate b'); } };
      },
    },
  });
  try {
    const started = loader.start();
    await new Promise(resolve => setImmediate(resolve));
    assert.deepEqual(calls, ['project', 'import b']);
    first.resolve({ async activate() { calls.push('activate a'); await slow.promise; } });
    await new Promise(resolve => setImmediate(resolve));
    assert.deepEqual(calls.slice(2), ['activate a', 'activate b']);
    slow.resolve();
    await started;
  } finally {
    first.resolve({});
    slow.resolve();
    api.listPlugins = original;
    await loader.stop();
  }
});
