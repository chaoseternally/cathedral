import test from 'node:test';
import assert from 'node:assert/strict';
import { register } from 'node:module';
import { createSSRApp, defineComponent, h, onMounted, ref, watch } from 'vue';
import { renderToString } from 'vue/server-renderer';
import { loadSfc, srcUrl } from './sfc.ts';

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

test('SettingsRolesTab renders expandable role rows', async () => {
  const globalRef = globalThis as Record<string, unknown>;
  globalRef.__subagentsRolesWorkspaceStub = {
    roles: ref([
      {
        id: 'role_1',
        name: 'Planner',
        provider: 'opencode-go',
        model: 'm1',
        thinking: 'high',
        policy_overrides: [],
        prompt: 'Plan carefully',
      },
    ]),
    newRoleName: ref(''),
    newRoleProvider: ref('opencode-go'),
    newRoleModel: ref(''),
    newRoleThinking: ref(''),
    newRolePrompt: ref(''),
    roleProviderOptions: ref([{ value: 'opencode-go', label: 'OpenCode Go' }]),
    roleModelOptions: ref([{ value: 'm1', label: 'Model 1' }]),
    roleThinkingOptions: ref([{ value: '', label: 'Без thinking' }, { value: 'high', label: 'high' }]),
    roleModelsFor: () => [{ value: 'm1', label: 'Model 1' }],
    roleThinkingFor: () => [{ value: '', label: 'Без thinking' }, { value: 'high', label: 'high' }],
    providerName: (id: string) => id,
    modelName: (_provider: string, id: string) => id,
    addRole: async () => {},
    updateRole: async () => {},
    removeRole: async () => {},
  };
  const { component, cleanup } = await loadSfc('../src/components/settings/SettingsRolesTab.vue', {
    specifiers: {
      '../../context': 'stub:stub-context.ts',
      '../../SelectMenu.vue': 'stub:stub-select.ts',
      '../../ui': 'stub:stub-ui.ts',
      '../../policy': srcUrl('policy.ts'),
      '../PolicyRuleList.vue': 'stub:stub-policy-rules.ts',
    },
    stubs: {
      'stub-context.ts': `export function useWorkspace() { return globalThis.__subagentsRolesWorkspaceStub; }`,
      'stub-select.ts': `import { defineComponent, h } from 'vue'; export default defineComponent({ props: ['modelValue', 'options'], setup() { return () => h('div', { class: 'select-stub' }); } });`,
      'stub-policy-rules.ts': `import { defineComponent, h } from 'vue'; export default defineComponent({ props: ['levels', 'allowInherit', 'ariaLabelPrefix'], setup() { return () => h('div', { class: 'policy-rules-stub' }); } });`,
      'stub-ui.ts': `
        import { defineComponent, h } from 'vue';
        const passthrough = (tag) => defineComponent({
          props: ['modelValue', 'disabled', 'variant', 'size', 'iconOnly', 'name', 'title', 'icon', 'description', 'rows', 'placeholder'],
          setup(props, { slots, attrs }) { return () => h(tag, attrs, slots.default?.()); },
        });
        export const CatButton = passthrough('button');
        export const CatEmptyState = passthrough('div');
        export const CatIcon = passthrough('span');
        export const CatInput = passthrough('input');
        export const CatTextarea = passthrough('textarea');
      `,
    },
  });
  try {
    const html = await renderToString(createSSRApp(component));
    assert.match(html, /Planner/);
    assert.match(html, /aria-expanded="false"/);
    assert.match(html, /role-toggle/);
  } finally {
    delete globalRef.__subagentsRolesWorkspaceStub;
    cleanup();
  }
});

test('role policy helpers map effective subagent tools and overrides', async () => {
  const policy = await import('../src/policy.ts');
  const levels = policy.roleOverridesToLevels([
    { effect: 'fs_write', level: 'allow' },
    { effect: 'net', level: 'deny' },
    { effect: 'bogus', level: 'allow' },
  ]);
  assert.deepEqual(levels, { fs_write: 'allow', net: 'deny' });
  assert.deepEqual(policy.levelsToRoleOverrides(levels), [
    { effect: 'fs_write', level: 'allow' },
    { effect: 'net', level: 'deny' },
  ]);
  assert.equal(policy.effectiveSubagentLevel('shell', {}, policy.DEFAULT_POLICY_LEVELS), 'deny');
  assert.equal(policy.effectiveSubagentLevel('subagent', { subagent: 'allow' }), 'deny');
  const tools = policy.allowedToolsForRole(levels, policy.DEFAULT_POLICY_LEVELS);
  assert.ok(tools.includes('read'));
  assert.ok(tools.includes('use_skill'));
  assert.ok(tools.includes('write'));
  assert.ok(!tools.includes('shell'));
  assert.ok(!tools.includes('web_fetch'));
  assert.ok(!tools.includes('subagent_spawn'));
});

test('PolicyRuleList renders effect metadata and an inherit choice', async () => {
  const { component, cleanup } = await loadSfc('../src/components/PolicyRuleList.vue', {
    specifiers: { '../policy': srcUrl('policy.ts') },
  });
  try {
    const html = await renderToString(
      createSSRApp(component, {
        levels: { fs_write: 'allow' },
        allowInherit: true,
        ariaLabelPrefix: 'Политика роли Scout',
      }),
    );
    assert.match(html, /По умолчанию/);
    assert.match(html, /read, glob, grep, use_skill/);
    assert.match(html, /subagent_spawn/);
    assert.match(html, /aria-label="Политика роли Scout: Запись и правка"/);
  } finally {
    cleanup();
  }
});
