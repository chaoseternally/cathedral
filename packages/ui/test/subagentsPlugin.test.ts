import test from 'node:test';
import assert from 'node:assert/strict';
import { register } from 'node:module';
import { defineComponent, h, onMounted, ref, watch } from 'vue';

// subagentsPlugin.ts imports types extensionless (bundler-style).
register('./ts-extension-hooks.mjs', import.meta.url);

const plugin = await import('../src/plugins/builtins/subagentsPlugin.ts');
const { builtinUiModules } = await import('../src/plugins/loader.ts');
import type { SettingsSectionContribution } from '../src/plugins/types.ts';
import type { CathedralUiApi } from '../src/plugins/types.ts';

function uiStub(registerSettingsSection: CathedralUiApi['registerSettingsSection']): CathedralUiApi {
  return {
    pluginId: 'cathedral-subagents',
    projectId: '',
    workspace: { loadRoles: async () => undefined },
    vue: { watch, defineComponent, ref, h, onMounted },
    pluginsVersion: ref(0),
    registerSettingsSection,
  } as unknown as CathedralUiApi;
}

test('cathedral-subagents is registered as a builtin UI module', async () => {
  assert.equal(typeof builtinUiModules['cathedral-subagents'], 'function');
  const module = await builtinUiModules['cathedral-subagents']();
  assert.equal(typeof module.activate, 'function');
  assert.equal(typeof module.deactivate, 'function');
});

test('subagents plugin registers the roles settings section and removes it on deactivate', () => {
  const sections: SettingsSectionContribution[] = [];
  let disposed = 0;
  const ui = uiStub((section) => {
    sections.push(section);
    return () => {
      disposed += 1;
    };
  });
  assert.equal(plugin.subagentsPluginEnabled.value, false);
  plugin.activate(ui);
  assert.equal(plugin.subagentsPluginEnabled.value, true);
  assert.equal(sections.length, 1);
  assert.equal(sections[0]?.id, 'roles');
  assert.equal(sections[0]?.title, 'Роли сабагентов');
  assert.ok(sections[0]?.component);

  plugin.deactivate();
  assert.equal(plugin.subagentsPluginEnabled.value, false);
  assert.equal(disposed, 1);
  // Deactivating twice is a no-op (the host also disposes on toggle-off).
  plugin.deactivate();
  assert.equal(disposed, 1);
  assert.equal(plugin.subagentsPluginEnabled.value, false);
});

test('subagents plugin re-activation replaces the previous section registration', () => {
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
    assert.equal(plugin.subagentsPluginEnabled.value, true);
  } finally {
    plugin.deactivate();
  }
  assert.equal(disposed, 2);
  assert.equal(plugin.subagentsPluginEnabled.value, false);
});
