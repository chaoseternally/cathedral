import test from 'node:test';
import assert from 'node:assert/strict';
import { register } from 'node:module';
import { defineComponent, h, onMounted, ref, watch } from 'vue';

// hooksPlugin.ts imports types extensionless (bundler-style).
register('./ts-extension-hooks.mjs', import.meta.url);

const plugin = await import('../src/plugins/builtins/hooksPlugin.ts');
const { builtinUiModules } = await import('../src/plugins/loader.ts');
import type { SettingsSectionContribution } from '../src/plugins/types.ts';
import type { CathedralUiApi } from '../src/plugins/types.ts';

function uiStub(registerSettingsSection: CathedralUiApi['registerSettingsSection']): CathedralUiApi {
  return {
    pluginId: 'cathedral-hooks',
    projectId: '',
    workspace: { loadHooks: async () => undefined },
    vue: { watch, defineComponent, ref, h, onMounted },
    pluginsVersion: ref(0),
    registerSettingsSection,
  } as unknown as CathedralUiApi;
}

test('cathedral-hooks is registered as a builtin UI module', async () => {
  assert.equal(typeof builtinUiModules['cathedral-hooks'], 'function');
  const module = await builtinUiModules['cathedral-hooks']();
  assert.equal(typeof module.activate, 'function');
  assert.equal(typeof module.deactivate, 'function');
});

test('hooks plugin registers the hooks settings section and removes it on deactivate', () => {
  const sections: SettingsSectionContribution[] = [];
  let disposed = 0;
  const ui = uiStub((section) => {
    sections.push(section);
    return () => {
      disposed += 1;
    };
  });
  plugin.activate(ui);
  assert.equal(sections.length, 1);
  assert.equal(sections[0]?.id, 'hooks');
  assert.equal(sections[0]?.title, 'Хуки');
  assert.ok(sections[0]?.component);

  plugin.deactivate();
  assert.equal(disposed, 1);
  // Deactivating twice is a no-op (the host also disposes on toggle-off).
  plugin.deactivate();
  assert.equal(disposed, 1);
});

test('hooks plugin re-activation replaces the previous section registration', () => {
  const sections: SettingsSectionContribution[] = [];
  let disposed = 0;
  const ui = uiStub((section) => {
    sections.push(section);
    return () => {
      disposed += 1;
    };
  });
  try {
    plugin.activate(ui);
    plugin.activate(ui);
    assert.equal(sections.length, 2);
    assert.equal(disposed, 1);
  } finally {
    plugin.deactivate();
  }
  assert.equal(disposed, 2);
});
