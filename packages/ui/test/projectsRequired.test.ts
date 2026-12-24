import assert from 'node:assert/strict';
import fs from 'node:fs';
import { register } from 'node:module';
import path from 'node:path';
import test from 'node:test';
import { ref } from 'vue';
import type { LayoutNode } from '../src/layout.ts';
import type { Project, Session } from '../src/types.ts';

register('./ts-extension-hooks.mjs', import.meta.url);
const { useProjects } = await import('../src/composables/useProjects.ts');

const originalFetch = globalThis.fetch;
const originalLocation = globalThis.location;
const originalSessionStorage = globalThis.sessionStorage;
const originalHistory = globalThis.history;
const originalWindow = globalThis.window;

function installBrowserStubs(initialSearch = '') {
  const storage = new Map<string, string>();
  const url = new URL('http://localhost/' + initialSearch);
  Object.defineProperty(globalThis, 'location', {
    configurable: true,
    value: url,
  });
  Object.defineProperty(globalThis, 'sessionStorage', {
    configurable: true,
    value: {
      getItem: (k: string) => storage.get(k) ?? null,
      setItem: (k: string, v: string) => void storage.set(k, v),
      removeItem: (k: string) => void storage.delete(k),
    },
  });
  Object.defineProperty(globalThis, 'history', {
    configurable: true,
    value: {
      replaceState: (_state: unknown, _title: string, nextUrl?: string | URL | null) => {
        if (nextUrl) {
          const parsed = new URL(String(nextUrl), 'http://localhost/');
          url.pathname = parsed.pathname;
          url.search = parsed.search;
        }
      },
    },
  });
  Object.defineProperty(globalThis, 'window', {
    configurable: true,
    value: globalThis,
  });
  return { storage, url };
}

function restoreBrowserStubs() {
  globalThis.fetch = originalFetch;
  Object.defineProperty(globalThis, 'location', { configurable: true, value: originalLocation });
  Object.defineProperty(globalThis, 'sessionStorage', { configurable: true, value: originalSessionStorage });
  Object.defineProperty(globalThis, 'history', { configurable: true, value: originalHistory });
  Object.defineProperty(globalThis, 'window', { configurable: true, value: originalWindow });
}

function makeProject(patch: Partial<Project> = {}): Project {
  return {
    id: 'proj_1',
    name: 'demo',
    root_path: '/tmp/demo',
    exists: true,
    is_git: false,
    layout_json: '',
    ...patch,
  };
}

function emptyLayout(): LayoutNode {
  return { type: 'leaf', id: 'p1', activeTabId: '', tabs: [] };
}

function makeDeps(overrides: {
  refreshGitStatus?: () => Promise<void>;
  loadSessions?: (projectId?: string) => Promise<Session[]>;
  createNewChat?: () => Promise<void>;
  openChatTab?: (session: Session) => Promise<void>;
} = {}) {
  const loadCalls: Array<string | undefined> = [];
  let createCalls = 0;
  const openedTabs: Session[] = [];

  const activePaneId = ref('p1');
  const layoutRoot = ref(emptyLayout());
  const projects = useProjects({
    showNotice: () => {},
    layout: {
      layoutRoot,
      activePaneId,
      restoreLayout: (node: LayoutNode) => { layoutRoot.value = node; },
      resetLayout: () => {},
    },
    shell: { leftOpen: ref(false), leftWidth: ref(260), leftTab: ref('files') },
    sessions: {
      setSessions: () => {},
      syncSessionMessages: async () => {},
      refreshSubagentTasks: async () => {},
      loadSessions: async (projectId?: string) => {
        loadCalls.push(projectId);
        return overrides.loadSessions ? overrides.loadSessions(projectId) : [];
      },
      createNewChat: async () => {
        createCalls++;
        if (overrides.createNewChat) await overrides.createNewChat();
      },
      openChatTab: async (session: Session) => {
        openedTabs.push(session);
        if (overrides.openChatTab) await overrides.openChatTab(session);
      },
    },
    files: {
      resetCaches: () => {},
      ensureTreeIcons: () => {},
      loadTreeDir: async () => {},
      fetchCode: async () => {},
      loadDiff: async () => {},
      loadFullDiff: async () => {},
    },
    git: { refreshGitStatus: overrides.refreshGitStatus ?? (async () => {}), reset: () => {} },
    terminals: { loadTerminalConfig: async () => {}, restoreRunningTerminals: async () => {} },
  });

  return { projects, activePaneId, layoutRoot, loadCalls, getCreateCalls: () => createCalls, openedTabs };
}

test('closeProjectPicker stays open when no workspace is active, and closes once active', async () => {
  installBrowserStubs();
  globalThis.fetch = (async () =>
    ({
      ok: true,
      status: 200,
      json: async () => ({ projects: [], path: '/', parent: '', dirs: [] }),
      text: async () => '{}',
    }) as Response) as typeof fetch;

  try {
    const { projects } = makeDeps();
    projects.openProjectPicker();
    assert.equal(projects.pickerOpen.value, true);

    projects.closeProjectPicker();
    assert.equal(projects.pickerOpen.value, true);

    projects.onPickerKey({ key: 'Escape', preventDefault: () => {} } as KeyboardEvent);
    assert.equal(projects.pickerOpen.value, true);

    await projects.activateProject(makeProject());
    assert.equal(projects.pickerOpen.value, false);

    projects.openProjectPicker();
    assert.equal(projects.pickerOpen.value, true);
    projects.closeProjectPicker();
    assert.equal(projects.pickerOpen.value, false);
  } finally {
    restoreBrowserStubs();
  }
});

test('restoreProject keeps activeProject null and opens picker when candidate folder is missing', async () => {
  const { storage } = installBrowserStubs('?project=proj_missing');
  globalThis.fetch = (async () =>
    ({
      ok: true,
      status: 200,
      json: async () => ({ projects: [], path: '/', parent: '', dirs: [] }),
      text: async () => '{}',
    }) as Response) as typeof fetch;

  try {
    const { projects } = makeDeps();
    projects.projects.value = [makeProject({ id: 'proj_missing', exists: false })];
    const ok = await projects.restoreProject();
    assert.equal(ok, false);
    assert.equal(projects.activeProject.value, null);
    assert.equal(projects.pickerOpen.value, true);
    assert.equal(storage.get('cathedral.project'), undefined);
  } finally {
    restoreBrowserStubs();
  }
});

test('forgetProject on active project clears workspace, opens picker, and does not load daemon-root sessions', async () => {
  installBrowserStubs();
  globalThis.fetch = (async () =>
    ({
      ok: true,
      status: 200,
      json: async () => ({ projects: [], path: '/', parent: '', dirs: [] }),
      text: async () => '{}',
    }) as Response) as typeof fetch;

  try {
    const { projects, loadCalls } = makeDeps();
    const proj = makeProject();
    projects.projects.value = [proj];
    await projects.activateProject(proj);
    loadCalls.length = 0;

    await projects.forgetProject(proj);
    assert.equal(projects.activeProject.value, null);
    assert.equal(projects.pickerOpen.value, true);
    assert.deepEqual(loadCalls, []);
  } finally {
    restoreBrowserStubs();
  }
});

test('activateProject without saved layout creates a chat when empty or opens first chat', async () => {
  installBrowserStubs();
  try {
    const emptyCase = makeDeps({ loadSessions: async () => [] });
    await emptyCase.projects.activateProject(makeProject());
    assert.equal(emptyCase.getCreateCalls(), 1);
    assert.equal(emptyCase.openedTabs.length, 0);

    const existing: Session = {
      id: 'ses_1',
      title: 'Existing',
      workspace: '/tmp/demo',
      source_workspace: '',
      worktree_path: '',
      worktree_branch: '',
      provider: '',
      model: '',
      thinking: '',
      active_head_id: '',
      updated_at: '2026-01-01T00:00:00Z',
    };
    const populatedCase = makeDeps({ loadSessions: async () => [existing] });
    await populatedCase.projects.activateProject(makeProject());
    assert.equal(populatedCase.getCreateCalls(), 0);
    assert.equal(populatedCase.openedTabs.length, 1);
    assert.equal(populatedCase.openedTabs[0]?.id, 'ses_1');
  } finally {
    restoreBrowserStubs();
  }
});

test('ProjectPickerModal and CatModal enforce non-closable state when no workspace is active', () => {
  const pickerSrc = fs.readFileSync(path.resolve('src/components/ProjectPickerModal.vue'), 'utf8');
  const modalSrc = fs.readFileSync(path.resolve('src/ui/CatModal.vue'), 'utf8');
  assert.match(pickerSrc, /:closable="Boolean\(activeProject\)"/);
  assert.match(modalSrc, /closable\?:\s*boolean/);
  assert.match(modalSrc, /v-if="closable"/);
  assert.match(modalSrc, /@cancel\.prevent="closable && emit\('close'\)"/);
});

test('reload restores the focused plugin pane and starts chats while Git is pending', async () => {
  installBrowserStubs();
  const git = Promise.withResolvers<void>();
  try {
    const { projects, activePaneId, layoutRoot, loadCalls, openedTabs } = makeDeps({
      refreshGitStatus: () => git.promise,
    });
    const layout = {
      type: 'split', id: 'sp3', dir: 'row', ratio: 0.5,
      a: emptyLayout(),
      b: { type: 'leaf', id: 'p2', activeTabId: 'report', tabs: [
        { id: 'report', kind: 'demo.report', title: 'Report', props: { page: 2 } },
      ] },
    };
    const project = makeProject({ layout_json: JSON.stringify({ layout, activePaneId: 'p2' }) });
    const activation = projects.activateProject(project);
    await new Promise(resolve => setImmediate(resolve));
    assert.deepEqual(loadCalls, [project.id]);
    git.resolve();
    assert.equal(await activation, true);
    assert.deepEqual(layoutRoot.value, layout);
    assert.equal(activePaneId.value, 'p2');
    assert.deepEqual(openedTabs, []);
  } finally {
    git.resolve();
    restoreBrowserStubs();
  }
});
