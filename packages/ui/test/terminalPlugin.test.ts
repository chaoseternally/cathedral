import test from 'node:test';
import assert from 'node:assert/strict';
import { register } from 'node:module';
import { defineComponent, h, onMounted, ref, watch } from 'vue';

// terminalPlugin.ts imports types extensionless (bundler-style).
register('./ts-extension-hooks.mjs', import.meta.url);

const plugin = await import('../src/plugins/builtins/terminalPlugin.ts');
const { builtinUiModules } = await import('../src/plugins/loader.ts');
import type { SettingsSectionContribution } from '../src/plugins/types.ts';
import type { CathedralUiApi } from '../src/plugins/types.ts';

function uiStub(registerSettingsSection: CathedralUiApi['registerSettingsSection']): CathedralUiApi {
  return {
    pluginId: 'cathedral-terminal',
    projectId: '',
    workspace: { loadTerminalConfig: async () => undefined },
    vue: { watch, defineComponent, ref, h, onMounted },
    pluginsVersion: ref(0),
    registerSettingsSection,
  } as unknown as CathedralUiApi;
}

test('cathedral-terminal is registered as a builtin UI module', async () => {
  assert.equal(typeof builtinUiModules['cathedral-terminal'], 'function');
  const module = await builtinUiModules['cathedral-terminal']();
  assert.equal(typeof module.activate, 'function');
  assert.equal(typeof module.deactivate, 'function');
});

test('terminal plugin registers the terminal settings section and removes it on deactivate', () => {
  const sections: SettingsSectionContribution[] = [];
  let disposed = 0;
  const ui = uiStub((section) => {
    sections.push(section);
    return () => {
      disposed += 1;
    };
  });
  assert.equal(plugin.terminalPluginEnabled.value, false);
  plugin.activate(ui);
  assert.equal(plugin.terminalPluginEnabled.value, true);
  assert.equal(sections.length, 1);
  assert.equal(sections[0]?.id, 'terminal');
  assert.equal(sections[0]?.title, 'Терминал');
  assert.ok(sections[0]?.component);

  plugin.deactivate();
  assert.equal(plugin.terminalPluginEnabled.value, false);
  assert.equal(disposed, 1);
  // Deactivating twice is a no-op (the host also disposes on toggle-off).
  plugin.deactivate();
  assert.equal(disposed, 1);
  assert.equal(plugin.terminalPluginEnabled.value, false);
});

test('terminal plugin re-activation replaces the previous section registration', () => {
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
    assert.equal(plugin.terminalPluginEnabled.value, true);
  } finally {
    plugin.deactivate();
  }
  assert.equal(disposed, 2);
  assert.equal(plugin.terminalPluginEnabled.value, false);
});
