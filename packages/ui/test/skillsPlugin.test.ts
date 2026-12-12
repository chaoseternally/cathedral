import test from 'node:test';
import assert from 'node:assert/strict';
import { register } from 'node:module';
import { ref, watch } from 'vue';

// skillsPlugin.ts imports composerResources extensionless (bundler-style).
register('./ts-extension-hooks.mjs', import.meta.url);

const { activate, deactivate } = await import('../src/plugins/builtins/skillsPlugin.ts');
const { loadSkills, invalidateSkills } = await import('../src/composerResources.ts');
import type { CathedralUiApi } from '../src/plugins/types.ts';

function uiStub(callBackend: CathedralUiApi['callBackend']): CathedralUiApi {
  return {
    pluginId: 'cathedral-skills',
    projectId: '',
    workspace: { activeProject: ref(null) },
    vue: { watch },
    pluginsVersion: ref(0),
    callBackend,
  } as unknown as CathedralUiApi;
}

async function flush(): Promise<void> {
  await new Promise((resolve) => setTimeout(resolve, 10));
}

test('skills plugin primes the composer cache from callBackend and clears it on deactivate', async () => {
  const paths: string[] = [];
  const found = [
    { name: 'plan', description: 'Writes plans', source: 'global', location: '/h/plan/SKILL.md' },
  ];
  const ui = uiStub(async (path) => {
    paths.push(path);
    return { ok: true, json: async () => ({ skills: found }) } as Response;
  });
  const originalFetch = globalThis.fetch;
  globalThis.fetch = (async (url: string) => {
    assert.match(String(url), /\/api\/plugins\/cathedral-skills\/api\/skills$/);
    return {
      ok: false,
      status: 404,
      text: async () => 'plugin is disabled',
      json: async () => ({}),
    };
  }) as never;
  try {
    activate(ui);
    await flush();
    assert.deepEqual(paths, ['skills']);
    const primed = await loadSkills('');
    assert.deepEqual(
      primed.map((skill) => skill.name),
      ['plan'],
    );

    deactivate();
    invalidateSkills();
    // Disabled plugin: the plugin endpoint 404s and the loader degrades
    // to an empty list instead of throwing.
    const empty = await loadSkills('', true);
    assert.deepEqual(empty, []);
  } finally {
    deactivate();
    globalThis.fetch = originalFetch;
  }
});

test('skills plugin primes an empty cache when the backend route is missing', async () => {
  const ui = uiStub(async () => ({ ok: false, status: 404, json: async () => ({}) }) as Response);
  try {
    activate(ui);
    await flush();
    const primed = await loadSkills('');
    assert.deepEqual(primed, []);
  } finally {
    deactivate();
  }
});
