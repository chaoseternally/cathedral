import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { createSSRApp, defineComponent, h, ref, shallowRef } from 'vue';
import { renderToString } from 'vue/server-renderer';
import { createPluginHost } from '../src/plugins/pluginHost.ts';
import { pluginHostKey, pluginLoaderKey } from '../src/plugins/context.ts';
import {
  activeDependents,
  capabilitiesOf,
  capabilityConsentDetails,
  capabilityConsentRequest,
  capabilityDetail,
  cascadeDisableMessage,
  coercePluginSettingValue,
  decodeSettingDefault,
  enableDependenciesMessage,
  missingDependencies,
  planPluginToggle,
  pluginSettingDefault,
  pluginSettingsOf,
  requiresCapabilityConsent,
  runPluginToggle,
  sortPluginsForSettings,
  sourceLabel,
  sourceTone,
} from '../src/plugins/pluginSettings.ts';
import type { WorkspaceContext } from '../src/context.ts';
import { loadSfc, srcUrl } from './sfc.ts';

type AnyRecord = Record<string, any>;

function pluginInfo(overrides: AnyRecord = {}): AnyRecord {
  return {
    id: 'p1',
    name: 'Plugin One',
    version: '1.0.0',
    description: '',
    api_version: 1,
    source: 'global',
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
    default_enabled: false,
    requires: [],
    dependents: [],
    ...overrides,
  };
}

const git = pluginInfo({
  id: 'cathedral-git',
  name: 'Git',
  source: 'builtin',
  default_enabled: true,
  enabled: true,
  dependents: ['cathedral-worktree'],
});
const worktree = pluginInfo({
  id: 'cathedral-worktree',
  name: 'Worktree',
  source: 'builtin',
  default_enabled: true,
  enabled: true,
  requires: ['cathedral-git'],
});
const prompts = pluginInfo({ id: 'cathedral-prompts', name: 'Prompts', source: 'builtin', enabled: false });
const external = pluginInfo({ id: 'ext-tool', name: 'External', source: 'global', enabled: true });
const projectPlugin = pluginInfo({ id: 'proj-tool', name: 'Project Tool', source: 'project', enabled: true });
const all = [worktree, external, git, projectPlugin, prompts];

test('source badges distinguish builtin, global and project plugins', () => {
  assert.equal(sourceLabel('builtin'), 'Built-in');
  assert.equal(sourceLabel('global'), 'Global');
  assert.equal(sourceLabel('project'), 'Project');
  assert.equal(sourceLabel(''), 'Unknown');
  assert.equal(sourceTone('builtin'), 'accent');
  assert.equal(sourceTone('project'), 'info');
  assert.equal(sourceTone('global'), 'neutral');

  const sorted = sortPluginsForSettings(all);
  assert.deepEqual(
    sorted.map((plugin) => plugin.id),
    ['cathedral-git', 'cathedral-prompts', 'cathedral-worktree', 'ext-tool', 'proj-tool'],
  );
});

test('dependency graph helpers drive cascade and enable-dependencies flows', () => {
  assert.deepEqual(activeDependents(git, all).map((p) => p.id), ['cathedral-worktree']);
  assert.deepEqual(missingDependencies(worktree, all), []);

  const gitDisabled = all.map((p) => (p.id === 'cathedral-git' ? { ...p, enabled: false } : p));
  assert.deepEqual(missingDependencies(worktree, gitDisabled), ['cathedral-git']);

  assert.deepEqual(planPluginToggle(git, false, all), {
    action: 'confirm-cascade',
    dependents: [activeDependents(git, all)[0]],
  });
  assert.deepEqual(planPluginToggle(worktree, true, gitDisabled), {
    action: 'confirm-enable-dependencies',
    missing: ['cathedral-git'],
  });
  assert.deepEqual(planPluginToggle(prompts, true, all), { action: 'proceed' });
  assert.deepEqual(planPluginToggle(external, false, all), { action: 'proceed' });

  // A dependent that is already disabled does not block disabling.
  const worktreeOff = all.map((p) => (p.id === 'cathedral-worktree' ? { ...p, enabled: false } : p));
  assert.deepEqual(planPluginToggle(git, false, worktreeOff), { action: 'proceed' });

  assert.match(cascadeDisableMessage(git, [worktree]), /Worktree/);
  assert.match(enableDependenciesMessage(worktree, ['cathedral-git']), /cathedral-git/);
});

test('capability consent details cover every known capability with labels and risk', () => {
  const known = [
    'fs_read',
    'fs_write',
    'shell',
    'net',
    'mcp',
    'subagent',
    'core_override',
    'ui_slot',
    'llm',
    'sessions_read',
    'sessions_write',
    'cron',
    'ui_ask',
    'agent_run',
    'agent_observe',
    'agent_control',
    'scopes',
  ];
  for (const capability of known) {
    const detail = capabilityDetail(capability);
    assert.equal(detail.capability, capability);
    assert.ok(detail.label.length > 0, `${capability} label`);
    assert.ok(detail.description.length > 0, `${capability} description`);
    assert.ok(['low', 'medium', 'high'].includes(detail.risk), `${capability} risk`);
    assert.ok(detail.riskLabel.length > 0, `${capability} riskLabel`);
  }
  assert.equal(capabilityDetail('shell').risk, 'high');
  assert.equal(capabilityDetail('core_override').risk, 'high');
  assert.equal(capabilityDetail('fs_read').risk, 'low');
  assert.equal(capabilityDetail('llm').label, 'Вызовы LLM');
  assert.equal(capabilityDetail('ui_ask').risk, 'low');
  // Unknown capabilities are shown, never silently hidden.
  const unknown = capabilityDetail('teleport');
  assert.equal(unknown.label, 'teleport');
  assert.equal(unknown.riskLabel, 'Неизвестное право');

  const info = pluginInfo({ capabilities: [' shell ', 'shell', '', 'net'] });
  assert.deepEqual(capabilitiesOf(info), ['shell', 'net']);
  assert.deepEqual(
    capabilityConsentDetails(info).map((detail) => detail.capability),
    ['shell', 'net'],
  );
});

test('capability consent opens for non-builtin and sensitive enables only', () => {
  const externalShell = pluginInfo({ source: 'global', enabled: false, capabilities: ['fs_read'] });
  assert.equal(requiresCapabilityConsent(externalShell, true), true);
  assert.equal(requiresCapabilityConsent(externalShell, false), false);

  const builtinLow = pluginInfo({ source: 'builtin', enabled: false, capabilities: ['fs_read', 'ui_slot'] });
  assert.equal(requiresCapabilityConsent(builtinLow, true), false);

  const builtinShell = pluginInfo({ source: 'builtin', enabled: false, capabilities: ['shell'] });
  assert.equal(requiresCapabilityConsent(builtinShell, true), true);

  const builtinNewSensitive = pluginInfo({ source: 'builtin', enabled: false, capabilities: ['cron'] });
  assert.equal(requiresCapabilityConsent(builtinNewSensitive, true), true);

  const noCaps = pluginInfo({ source: 'global', enabled: false, capabilities: [] });
  assert.equal(requiresCapabilityConsent(noCaps, true), false);
});

test('consent request lists capabilities, requires and missing dependencies', () => {
  const dep = pluginInfo({ id: 'dep', name: 'Dep', source: 'builtin', enabled: false });
  const info = pluginInfo({
    id: 'needs-dep',
    name: 'Needs Dep',
    source: 'global',
    enabled: false,
    capabilities: ['shell', 'llm'],
    requires: ['dep'],
  });
  const request = capabilityConsentRequest(info, [info, dep]);
  assert.deepEqual(
    request.capabilities.map((detail) => detail.capability),
    ['shell', 'llm'],
  );
  assert.deepEqual(request.requires, ['dep']);
  assert.deepEqual(request.missingDependencies, ['dep']);
});

test('toggle flow: cancelling consent leaves the plugin untouched, confirming enables it', async () => {
  const sensitive = pluginInfo({
    id: 'ext-shell',
    name: 'Ext Shell',
    source: 'global',
    enabled: false,
    capabilities: ['shell', 'net'],
  });
  const plugins = [sensitive];

  const applied: Array<[string, boolean, boolean]> = [];
  const seenConsents: string[][] = [];
  const cancelled = await runPluginToggle(sensitive, true, plugins, {
    confirmConsent: async (request) => {
      seenConsents.push(request.capabilities.map((detail) => detail.capability));
      return false;
    },
    confirmMessage: async () => true,
    apply: async (info, enabled, enableDependencies) => {
      applied.push([info.id, enabled, enableDependencies]);
    },
  });
  assert.equal(cancelled, 'cancelled');
  assert.deepEqual(applied, []);
  assert.deepEqual(seenConsents, [['shell', 'net']]);

  const confirmed = await runPluginToggle(sensitive, true, plugins, {
    confirmConsent: async () => true,
    confirmMessage: async () => {
      throw new Error('plain message must not show after consent');
    },
    apply: async (info, enabled, enableDependencies) => {
      applied.push([info.id, enabled, enableDependencies]);
    },
  });
  assert.equal(confirmed, 'completed');
  assert.deepEqual(applied, [['ext-shell', true, false]]);
});

test('toggle flow: consent covers missing dependencies (enable_dependencies)', async () => {
  const dep = pluginInfo({ id: 'dep', name: 'Dep', source: 'builtin', enabled: false });
  const info = pluginInfo({
    id: 'needs-dep',
    name: 'Needs Dep',
    source: 'global',
    enabled: false,
    capabilities: ['llm'],
    requires: ['dep'],
  });
  const applied: Array<[string, boolean, boolean]> = [];
  let messages = 0;
  const outcome = await runPluginToggle(info, true, [info, dep], {
    confirmConsent: async (request) => {
      assert.deepEqual(request.missingDependencies, ['dep']);
      return true;
    },
    confirmMessage: async () => {
      messages += 1;
      return true;
    },
    apply: async (plugin, enabled, enableDependencies) => {
      applied.push([plugin.id, enabled, enableDependencies]);
    },
  });
  assert.equal(outcome, 'completed');
  assert.equal(messages, 0);
  assert.deepEqual(applied, [['needs-dep', true, true]]);
});

test('toggle flow: cascade disable still confirms through the modal message', async () => {
  const applied: Array<[string, boolean, boolean]> = [];
  const messages: Array<[string, string]> = [];
  const host = {
    confirmConsent: async () => {
      throw new Error('no consent on disable');
    },
    confirmMessage: async (message: string, label: string) => {
      messages.push([message, label]);
      return messages.length > 1;
    },
    apply: async (info: AnyRecord, enabled: boolean, enableDependencies: boolean) => {
      applied.push([info.id, enabled, enableDependencies]);
    },
  };
  assert.equal(await runPluginToggle(git, false, all, host), 'cancelled');
  assert.deepEqual(applied, []);
  assert.equal(await runPluginToggle(git, false, all, host), 'completed');
  assert.deepEqual(applied, [['cathedral-git', false, false]]);
  assert.match(messages[0][0], /Worktree/);
  assert.equal(messages[0][1], 'Выключить');
});

test('declarative settings normalize both contract and manifest spellings', () => {
  assert.deepEqual(pluginSettingsOf(pluginInfo() as never), []);
  const info = pluginInfo({
    settings: [
      {
        key: 'api_url',
        label: 'API URL',
        setting_type: 'string',
        description: 'Base URL',
        default_json: '"https://example.test"',
        options: [],
        required: true,
      },
      { key: 'api_key', type: 'secret' },
      { key: 'retries', label: 'Retries', type: 'number', default_value: 3 },
      { key: 'verbose', type: 'boolean', default: true },
      { key: 'mode', type: 'select', options: ['fast', 'safe'], default_json: '"fast"' },
      { key: '', type: 'string' },
      'junk',
    ],
  }) as never;
  const fields = pluginSettingsOf(info);
  assert.deepEqual(
    fields.map((field) => [field.key, field.type]),
    [
      ['api_url', 'string'],
      ['api_key', 'secret'],
      ['retries', 'number'],
      ['verbose', 'boolean'],
      ['mode', 'select'],
    ],
  );
  assert.equal(fields[0].label, 'API URL');
  assert.equal(fields[0].required, true);
  assert.equal(fields[0].description, 'Base URL');
  assert.equal(fields[1].label, 'api_key');
  assert.equal(fields[2].default_json, '3');
  assert.equal(fields[3].default_json, 'true');
  assert.deepEqual(fields[4].options, ['fast', 'safe']);

  assert.equal(decodeSettingDefault('"abc"'), 'abc');
  assert.equal(decodeSettingDefault('42'), 42);
  assert.equal(decodeSettingDefault('null'), '');
  assert.equal(pluginSettingDefault(fields[3]), true);
  assert.equal(pluginSettingDefault(fields[1]), '');
  assert.equal(pluginSettingDefault(fields[0]), 'https://example.test');

  assert.equal(coercePluginSettingValue(fields[2], '7'), 7);
  assert.equal(coercePluginSettingValue(fields[3], 'true'), true);
  assert.equal(coercePluginSettingValue(fields[0], 'https://x.test'), 'https://x.test');
});

test('SettingsPluginsTab uses the CatModal consent dialog instead of window.confirm', () => {
  const source = readFileSync(
    new URL('../src/components/settings/SettingsPluginsTab.vue', import.meta.url),
    'utf8',
  );
  assert.equal(source.includes('window.confirm'), false);
  assert.match(source, /CatModal/);
  assert.match(source, /plugin-consent-confirm/);
  assert.match(source, /plugin-consent-cancel/);
  assert.match(source, /t\('cancel'\)/);
  assert.match(source, /runPluginToggle/);
});

const stubUi = `
import { defineComponent, h } from 'vue';
export const CatBadge = defineComponent({ props: { tone: { type: String, default: 'neutral' } }, setup: (_p, { slots }) => () => h('span', { class: 'cat-badge' }, slots.default?.()) });
export const CatButton = defineComponent({ props: { variant: { type: String, default: 'secondary' } }, setup: (_p, { slots, attrs }) => () => h('button', { class: attrs.class || 'cat-button-stub' }, slots.default?.()) });
export const CatCallout = defineComponent({ setup: (_p, { slots }) => () => h('div', {}, slots.default?.()) });
export const CatEmptyState = defineComponent({ props: { title: { type: String, default: '' } }, setup: (p) => () => h('div', {}, p.title) });
export const CatIcon = defineComponent({ props: { name: { type: String, default: '' }, size: { type: Number, default: 14 } }, setup: (p) => () => h('span', { class: 'cat-icon', 'data-icon': p.name }) });
export const CatModal = defineComponent({ props: { open: { type: Boolean, default: false }, title: { type: String, default: '' }, subtitle: { type: String, default: '' } }, setup: (p, { slots }) => () => p.open ? h('div', { class: 'cat-modal-stub' }, [h('h3', {}, p.title), slots.default?.(), slots.footer?.()]) : h('div', { class: 'cat-modal-closed' }, p.title) });
export const CatSelect = defineComponent({ props: { modelValue: { type: String, default: '' }, options: { type: Array, default: () => [] } }, setup: (p) => () => h('button', { role: 'combobox', class: 'cat-select__trigger', 'data-options': (p.options as { value: string }[]).map((o) => o.value).join(',') }, p.modelValue) });
export const CatSwitch = defineComponent({ props: { modelValue: { type: Boolean, default: false }, label: { type: String, default: '' } }, setup: (p) => () => h('button', { class: p.label ? 'cat-switch-row' : 'cat-switch-row is-bare' }, p.label) });
`;

test('SettingsPluginsTab renders source badges, graph chips and sorted rows', async () => {
  const globalRef = globalThis as AnyRecord;
  globalRef.__wave0ApiStub = { setPluginEnabled: async () => ({ enabled: true }) };
  globalRef.__wave0WorkspaceStub = { activeProject: ref(null) };
  const { component, cleanup } = await loadSfc('../src/components/settings/SettingsPluginsTab.vue', {
    specifiers: {
      '../../api': 'stub:stub-api.ts',
      '../../context': 'stub:stub-context.ts',
      '../../composables/useProviderUsage': 'stub:stub-usage.ts',
      '../../ui': 'stub:stub-ui.ts',
      '../../plugins/context': srcUrl('plugins/context.ts'),
      '../../plugins/pluginSettings': srcUrl('plugins/pluginSettings.ts'),
      '../../pluginScopes': srcUrl('pluginScopes.ts'),
    },
    stubs: {
      'stub-api.ts': `export const api = globalThis.__wave0ApiStub;`,
      'stub-context.ts': `export function useWorkspace() { return globalThis.__wave0WorkspaceStub; }`,
      'stub-usage.ts': `export async function refreshProviderUsage() {}`,
      'stub-ui.ts': stubUi,
    },
  });
  try {
    const workspace = {} as WorkspaceContext;
    const host = createPluginHost(workspace);
    const loader: AnyRecord = {
      plugins: shallowRef(all),
      conflicts: shallowRef([]),
      runtimeErrors: shallowRef({}),
      loading: ref(false),
      lastError: ref(''),
      sync: async () => {},
    };
    const app = createSSRApp(component);
    app.provide(pluginHostKey, host);
    app.provide(pluginLoaderKey, loader);
    const html = await renderToString(app);

    assert.match(html, /Built-in/);
    assert.match(html, /Global/);
    assert.match(html, /Project/);
    assert.match(html, /cathedral-git/);
    assert.match(html, /cathedral-worktree/);
    // Built-ins sort before global/project rows.
    assert.ok(html.indexOf('cathedral-git') < html.indexOf('ext-tool'));
    assert.ok(html.indexOf('ext-tool') < html.indexOf('proj-tool'));
    // Rows start collapsed and switches render bare (no wide label box).
    assert.match(html, /aria-expanded="false"/);
    assert.match(html, /cat-switch-row is-bare/);
    assert.doesNotMatch(html, />(Включён|Выключен)<\/button>/);
    // The consent modal is closed until a sensitive toggle asks for it.
    assert.match(html, /cat-modal-closed/);
    assert.doesNotMatch(html, /cat-modal-stub/);
    host.dispose();
  } finally {
    cleanup();
    delete globalRef.__wave0ApiStub;
    delete globalRef.__wave0WorkspaceStub;
  }
});

const configured = pluginInfo({
  id: 'cfg-plugin',
  name: 'Configured',
  settings: [
    {
      key: 'api_url',
      label: 'API URL',
      setting_type: 'string',
      description: 'Base URL',
      default_json: '"https://example.test"',
      options: [],
      required: true,
    },
    { key: 'api_key', label: 'API Key', type: 'secret', description: '', default_json: 'null', options: [], required: false },
    { key: 'retries', label: 'Retries', setting_type: 'number', description: '', default_json: '3', options: [], required: false },
    { key: 'verbose', label: 'Verbose', setting_type: 'boolean', description: '', default_json: 'true', options: [], required: false },
    {
      key: 'mode',
      label: 'Mode',
      setting_type: 'select',
      description: '',
      default_json: '"fast"',
      options: ['fast', 'safe'],
      required: false,
    },
  ],
});

test('SettingsPluginsTab renders an auto-generated form for declarative settings', async () => {
  const globalRef = globalThis as AnyRecord;
  const calls: AnyRecord[] = [];
  globalRef.__wave0ApiStub = {
    setPluginEnabled: async () => ({ enabled: true }),
    pluginSettings: async (id: string, projectId: string) => {
      calls.push({ method: 'GET', id, projectId });
      return {
        plugin_id: id,
        values: [
          { key: 'api_url', value: 'https://stored.test', has_value: true, is_secret: false },
          { key: 'api_key', value: '', has_value: true, is_secret: true },
          { key: 'retries', value: '5', has_value: true, is_secret: false },
          { key: 'verbose', value: 'false', has_value: true, is_secret: false },
          { key: 'mode', value: 'safe', has_value: true, is_secret: false },
        ],
      };
    },
    savePluginSettings: async (id: string, values: AnyRecord, projectId: string) => {
      calls.push({ method: 'PUT', id, values, projectId });
      return { plugin_id: id, values: [] };
    },
  };
  globalRef.__wave0WorkspaceStub = { activeProject: ref(null) };
  const { component, cleanup } = await loadSfc('../src/components/settings/SettingsPluginsTab.vue', {
    specifiers: {
      '../../api': 'stub:stub-api.ts',
      '../../context': 'stub:stub-context.ts',
      '../../composables/useProviderUsage': 'stub:stub-usage.ts',
      '../../ui': 'stub:stub-ui.ts',
      '../../plugins/context': srcUrl('plugins/context.ts'),
      '../../plugins/pluginSettings': srcUrl('plugins/pluginSettings.ts'),
      '../../pluginScopes': srcUrl('pluginScopes.ts'),
    },
    stubs: {
      'stub-api.ts': `export const api = globalThis.__wave0ApiStub;`,
      'stub-context.ts': `export function useWorkspace() { return globalThis.__wave0WorkspaceStub; }`,
      'stub-usage.ts': `export async function refreshProviderUsage() {}`,
      'stub-ui.ts': stubUi,
    },
  });
  try {
    const workspace = {} as WorkspaceContext;
    const host = createPluginHost(workspace);
    const loader: AnyRecord = {
      plugins: shallowRef([configured]),
      conflicts: shallowRef([]),
      runtimeErrors: shallowRef({}),
      loading: ref(false),
      lastError: ref(''),
      sync: async () => {},
    };
    const app = createSSRApp(component);
    app.provide(pluginHostKey, host);
    app.provide(pluginLoaderKey, loader);
    const html = await renderToString(app);

    // The form renders from the declared fields with their defaults.
    assert.match(html, /Настройки/);
    assert.match(html, /API URL/);
    assert.match(html, /API Key/);
    assert.match(html, /Retries/);
    assert.match(html, /Verbose/);
    assert.match(html, /Mode/);
    assert.match(html, /type="password"/);
    assert.match(html, /type="number"/);
    assert.match(html, /role="combobox"/);
    assert.match(html, />fast</);
    assert.match(html, /Base URL/);
    assert.match(html, /https:\/\/example\.test/);
    assert.match(html, /plugin-setting-save/);
    assert.match(html, /Сохранить/);
    // Nothing is fetched until the row is expanded.
    assert.deepEqual(calls, []);
    host.dispose();
  } finally {
    cleanup();
    delete globalRef.__wave0ApiStub;
    delete globalRef.__wave0WorkspaceStub;
  }
});
