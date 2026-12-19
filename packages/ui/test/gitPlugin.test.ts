import test from 'node:test';
import assert from 'node:assert/strict';
import { register } from 'node:module';
import { ref } from 'vue';

// gitPlugin.ts and loader.ts import extensionless (bundler-style).
register('./ts-extension-hooks.mjs', import.meta.url);

const { createPluginLoader, builtinUiModules } = await import('../src/plugins/loader.ts');
const { createPluginHost } = await import('../src/plugins/pluginHost.ts');
const { isPluginEnabledInList } = await import('../src/plugins/context.ts');
const { api } = await import('../src/api.ts');
import type { WorkspaceContext } from '../src/context.ts';

type AnyRecord = Record<string, unknown>;

function pluginInfo(overrides: AnyRecord = {}): AnyRecord {
  return {
    id: 'cathedral-git',
    name: 'Git',
    version: '1.0.0',
    description: 'Git status, diff, staging, branches, and commit',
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
    ...overrides,
  };
}

test('cathedral-git builtin UI module activates via PluginLoader and deactivates cleanly', async () => {
  assert.equal(typeof builtinUiModules['cathedral-git'], 'function');
  const refreshes: Array<{ silent?: boolean }> = [];
  const workspace = {
    activeProject: ref({ id: 'prj_1' }),
    refreshGitStatus: async (opts?: { silent?: boolean }) => {
      refreshes.push(opts ?? {});
    },
  } as unknown as WorkspaceContext;

  let listing: AnyRecord[] = [pluginInfo()];
  const originalListPlugins = api.listPlugins;
  api.listPlugins = (async () => ({ plugins: listing, conflicts: [] })) as never;
  const host = createPluginHost(workspace);
  const loader = createPluginLoader(host, workspace);
  try {
    await loader.sync();
    assert.equal(loader.plugins.value[0].source, 'builtin');
    assert.equal(loader.plugins.value[0].default_enabled, true);
    assert.equal(loader.plugins.value[0].id, 'cathedral-git');
    // Activation primes the git status for the active project (the
    // immediate watch plus the loader's post-sync pluginsVersion bump).
    assert.deepEqual(refreshes, [{ silent: true }, { silent: true }]);
    const primed = refreshes.length;

    // Toggling off deactivates the module: the watch stops, so later
    // syncs prime nothing, and no runtime error is recorded.
    listing = [pluginInfo({ enabled: false })];
    await loader.sync();
    await loader.sync();
    assert.equal(refreshes.length, primed);
    assert.deepEqual(loader.runtimeErrors.value, {});
  } finally {
    api.listPlugins = originalListPlugins;
    await loader.stop();
    host.dispose();
  }
});

test('isPluginEnabledInList defaults visible before sync and follows toggles', () => {
  assert.equal(isPluginEnabledInList([], 'cathedral-git'), true);
  const enabled = [{ id: 'cathedral-git', enabled: true, error_text: null }] as never;
  const disabled = [{ id: 'cathedral-git', enabled: false, error_text: null }] as never;
  assert.equal(isPluginEnabledInList(enabled, 'cathedral-git'), true);
  assert.equal(isPluginEnabledInList(disabled, 'cathedral-git'), false);
  // A cascade-disabled dependent reads disabled from the same list.
  const cascaded = [
    { id: 'cathedral-git', enabled: false, error_text: null },
    { id: 'cathedral-worktree', enabled: false, error_text: null },
  ] as never;
  assert.equal(isPluginEnabledInList(cascaded, 'cathedral-worktree'), false);
});

test('api git methods mount under the cathedral-git plugin routes', async () => {
  const urls: string[] = [];
  const originalFetch = globalThis.fetch;
  globalThis.fetch = (async (url: string) => {
    urls.push(String(url));
    return {
      ok: true,
      status: 200,
      json: async () => ({ head: 'abc', staged: [], unstaged: [], files: [], branches: [], current: 'main', root: '/r', is_git: true, changes: [], path: 'a.txt', diff: '' }),
      text: async () => '',
    };
  }) as never;
  try {
    await api.projectGitStatus('prj_1');
    await api.projectGitDiff('prj_1', 'staged', 'a.txt');
    await api.projectStage('prj_1', 'a.txt');
    await api.projectUnstage('prj_1', 'a.txt');
    await api.projectStageAll('prj_1');
    await api.projectUnstageAll('prj_1');
    await api.projectDiscard('prj_1', 'a.txt');
    await api.projectCommit('prj_1', 'msg');
    await api.projectGenerateCommitMessage('prj_1', { session_id: 'ses_1' });
    await api.projectGitBranches('prj_1');
    await api.projectGitCheckout('prj_1', 'feat/test', true);
    await api.projectGitDeleteBranch('prj_1', 'old-branch', false);
    await api.projectGitCommits('prj_1', 20, 10);
    await api.projectGitCommitDiff('prj_1', 'abc1234');
    await api.workspaceGit('prj_1');
    await api.workspaceDiff('a.txt', 'prj_1');
    await api.projectBranches('prj_1');
    assert.deepEqual(urls, [
      '/api/projects/prj_1/plugins/cathedral-git/api/git/status',
      '/api/projects/prj_1/plugins/cathedral-git/api/git/diff?scope=staged&path=a.txt',
      '/api/projects/prj_1/plugins/cathedral-git/api/git/stage',
      '/api/projects/prj_1/plugins/cathedral-git/api/git/unstage',
      '/api/projects/prj_1/plugins/cathedral-git/api/git/stage-all',
      '/api/projects/prj_1/plugins/cathedral-git/api/git/unstage-all',
      '/api/projects/prj_1/plugins/cathedral-git/api/git/discard',
      '/api/projects/prj_1/plugins/cathedral-git/api/git/commit',
      '/api/projects/prj_1/plugins/cathedral-git/api/git/commit-message',
      '/api/projects/prj_1/plugins/cathedral-git/api/git/branches',
      '/api/projects/prj_1/plugins/cathedral-git/api/git/checkout',
      '/api/projects/prj_1/plugins/cathedral-git/api/git/branch-delete',
      '/api/projects/prj_1/plugins/cathedral-git/api/git/commits?limit=20&offset=10',
      '/api/projects/prj_1/plugins/cathedral-git/api/git/commit-diff?sha=abc1234',
      '/api/plugins/cathedral-git/api/workspace/git?project=prj_1',
      '/api/plugins/cathedral-git/api/workspace/diff?project=prj_1&path=a.txt',
      '/api/projects/prj_1/plugins/cathedral-git/api/git/branches',
    ]);
  } finally {
    globalThis.fetch = originalFetch;
  }
});
