import test from 'node:test';
import assert from 'node:assert/strict';
import { createSSRApp, defineComponent, h, ref, shallowRef } from 'vue';
import { renderToString } from 'vue/server-renderer';
import { createPluginHost } from '../src/plugins/pluginHost.ts';
import { pluginHostKey, pluginLoaderKey } from '../src/plugins/context.ts';
import {
  activeDependents,
  cascadeDisableMessage,
  enableDependenciesMessage,
  missingDependencies,
  planPluginToggle,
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

const stubUi = `
import { defineComponent, h } from 'vue';
export const CatBadge = defineComponent({ props: { tone: { type: String, default: 'neutral' } }, setup: (_p, { slots }) => () => h('span', { class: 'cat-badge' }, slots.default?.()) });
export const CatCallout = defineComponent({ setup: (_p, { slots }) => () => h('div', {}, slots.default?.()) });
export const CatEmptyState = defineComponent({ props: { title: { type: String, default: '' } }, setup: (p) => () => h('div', {}, p.title) });
export const CatIcon = defineComponent({ props: { name: { type: String, default: '' }, size: { type: Number, default: 14 } }, setup: (p) => () => h('span', { class: 'cat-icon', 'data-icon': p.name }) });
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
      '../../ui': 'stub:stub-ui.ts',
      '../../plugins/context': srcUrl('plugins/context.ts'),
      '../../plugins/pluginSettings': srcUrl('plugins/pluginSettings.ts'),
    },
    stubs: {
      'stub-api.ts': `export const api = globalThis.__wave0ApiStub;`,
      'stub-context.ts': `export function useWorkspace() { return globalThis.__wave0WorkspaceStub; }`,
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
    host.dispose();
  } finally {
    cleanup();
    delete globalRef.__wave0ApiStub;
    delete globalRef.__wave0WorkspaceStub;
  }
});
