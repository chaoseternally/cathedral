import test from 'node:test';
import assert from 'node:assert/strict';
import {
  compareSubSlotEntries,
  createPluginHost,
  isEditableTarget,
  matchesKeybinding,
} from '../src/plugins/pluginHost.ts';
import { pluginApiPath } from '../src/api.ts';
import type { WsEvent } from '../src/types.ts';
import type { WorkspaceContext } from '../src/context.ts';
import { ref, shallowRef, type Component } from 'vue';

const workspace = {} as WorkspaceContext;
const component = (name: string) => ({ name }) as unknown as Component;

test('builtin components resolve and plugin overrides win by priority', () => {
  const host = createPluginHost(workspace);
  host.registerBuiltinComponent('builtin:composer', component('builtin'));

  const low = host.createApi('plugin:low');
  const high = host.createApi('plugin:high');
  low.overrideComponent('builtin:composer', component('low'), { priority: 5 });
  high.overrideComponent('builtin:composer', component('high'), { priority: 50 });

  assert.equal((host.resolveComponent('builtin:composer') as { name: string }).name, 'high');
  host.dispose();
});

test('two plugins overriding one builtin produce an explicit conflict', () => {
  const host = createPluginHost(workspace);
  host.registerBuiltinComponent('builtin:composer', component('builtin'));
  host.createApi('plugin:a').overrideComponent('builtin:composer', component('a'));
  host.createApi('plugin:b').overrideComponent('builtin:composer', component('b'));

  assert.deepEqual(host.overrideConflicts.value, [
    { id: 'builtin:composer', plugin_ids: ['plugin:a', 'plugin:b'] },
  ]);
  host.dispose();
});

test('deactivatePlugin removes overrides, slots and slash commands only for that plugin', () => {
  const host = createPluginHost(workspace);
  const a = host.createApi('plugin:a');
  const b = host.createApi('plugin:b');
  a.overrideComponent('builtin:composer', component('a'));
  a.registerSlashCommand({ name: 'review', description: '', execute: () => {} });
  b.registerSlashCommand({ name: 'plan', description: '', execute: () => {} });
  a.registerSidebarPanel({ id: 'panel-a', title: 'A', component: component('panel') });

  assert.equal(host.resolveComponent('builtin:composer') !== undefined, true);
  assert.equal(host.slashCommands.value.length, 2);
  assert.equal(host.sidebarPanels.value.length, 1);

  host.deactivatePlugin('plugin:a');

  assert.equal(host.resolveComponent('builtin:composer'), undefined);
  assert.deepEqual(host.slashCommands.value.map((entry) => entry.value.name), ['plan']);
  assert.equal(host.sidebarPanels.value.length, 0);
  host.dispose();
});

test('keybindings require the exact modifiers requested', () => {
  const event = (key: string, ctrl = false, shift = false) => ({
    key,
    ctrlKey: ctrl,
    metaKey: false,
    altKey: false,
    shiftKey: shift,
  });
  assert.equal(matchesKeybinding(event('k'), { key: 'K', run: () => {} }), true);
  assert.equal(matchesKeybinding(event('k', true), { key: 'k', run: () => {} }), false);
  assert.equal(matchesKeybinding(event('k', true), { key: 'k', ctrl: true, run: () => {} }), true);
  assert.equal(matchesKeybinding(event('K', true, true), { key: 'k', ctrl: true, run: () => {} }), false);
  assert.equal(
    matchesKeybinding(event('K', true, true), { key: 'k', ctrl: true, shift: true, run: () => {} }),
    true,
  );
});

test('editable targets are detected without hijacking typed text', () => {
  const target = (tagName: string, isContentEditable = false) =>
    ({ tagName, isContentEditable }) as unknown as EventTarget;
  assert.equal(isEditableTarget(target('TEXTAREA')), true);
  assert.equal(isEditableTarget(target('INPUT')), true);
  assert.equal(isEditableTarget(target('DIV', true)), true);
  assert.equal(isEditableTarget(target('DIV')), false);
  assert.equal(isEditableTarget(null), false);
});

test('slash commands and tool renderers are lookup slots', () => {
  const host = createPluginHost(workspace);
  const api = host.createApi('plugin:demo');
  let called = '';
  api.registerSlashCommand({
    name: 'review',
    description: 'Review a diff',
    execute: (args) => {
      called = args;
    },
  });
  api.registerToolRenderer('custom_tool', component('tool'));

  const command = host.slashCommands.value.find((entry) => entry.value.name === 'review');
  assert.ok(command);
  command.value.execute('HEAD~1', { sessionId: 's1', projectId: '' });
  assert.equal(called, 'HEAD~1');
  assert.equal((host.resolveToolRenderer('custom_tool') as { name: string }).name, 'tool');
  assert.equal(host.resolveToolRenderer('missing'), undefined);
  host.dispose();
});


test('plugin backend routes and events keep their project scope and dispose together', () => {
  assert.equal(pluginApiPath('demo', 'kv', ''), '/api/plugins/demo/api/kv');
  assert.equal(pluginApiPath('demo', '/kv?x=1', 'p1'), '/api/projects/p1/plugins/demo/api/kv?x=1');
  assert.throws(() => pluginApiPath('..', 'kv'));
  assert.throws(() => pluginApiPath('demo', '/../escape'));
  assert.throws(() => pluginApiPath('demo', '/%2e%2e/escape'));
  assert.throws(() => pluginApiPath('demo', '/bad%5cpath'));
  assert.throws(() => pluginApiPath('demo', '/bad%00path'));

  const host = createPluginHost(workspace);
  const api = host.createApi('demo', 'p1');
  const seen: string[] = [];
  const dispose = api.onEvent<{ n: number }>('ping', (event) => {
    seen.push(event.project_id + ':' + event.data.n);
  });
  const disposeFailing = api.onEvent('ping', () => {
    throw new Error('broken subscriber');
  });

  const frame = (plugin_id: string, project_id: string, n: number) =>
    ({ type: 'plugin:demo:ping', plugin_id, project_id, data: { n } }) as WsEvent;

  host.dispatchPluginEvent(frame('demo', 'p1', 1));
  host.dispatchPluginEvent(frame('other', 'p1', 2));
  host.dispatchPluginEvent(frame('demo', 'p2', 3));
  assert.deepEqual(seen, ['p1:1']);

  dispose();
  host.dispatchPluginEvent(frame('demo', 'p1', 4));
  assert.deepEqual(seen, ['p1:1']);

  disposeFailing();
  host.dispose();
});

test('named sub-slots sort by order, then priority, then sequence', () => {
  const host = createPluginHost(workspace);
  const api = host.createApi('cathedral-git');
  api.registerSlotItem('cathedral-git:diff-toolbar', {
    id: 'last',
    order: 2,
    component: component('last'),
  });
  api.registerSlotItem('cathedral-git:diff-toolbar', {
    id: 'first-low-priority',
    order: 1,
    priority: 1,
    component: component('first-low-priority'),
  });
  api.registerSlotItem('cathedral-git:diff-toolbar', {
    id: 'first-high-priority',
    order: 1,
    priority: 9,
    component: component('first-high-priority'),
  });
  api.registerSlotItem('cathedral-git:diff-toolbar', {
    id: 'first-later',
    order: 1,
    priority: 9,
    component: component('first-later'),
  });
  api.registerSlotItem('other-slot', { id: 'elsewhere', component: component('elsewhere') });

  const sorted = host.slotItems('cathedral-git:diff-toolbar').value;
  assert.deepEqual(
    sorted.map((entry) => entry.value.id),
    ['first-high-priority', 'first-later', 'first-low-priority', 'last'],
  );
  // resolveSlotItems is the same live view.
  assert.equal(host.resolveSlotItems('cathedral-git:diff-toolbar'), host.slotItems('cathedral-git:diff-toolbar'));
  assert.deepEqual(host.slotItems('other-slot').value.map((entry) => entry.value.id), ['elsewhere']);
  assert.deepEqual(host.slotItems('missing').value, []);
  assert.ok(compareSubSlotEntries(sorted[0], sorted[1]) < 0);
  host.dispose();
});

test('sub-slot items are cleaned up by their disposer and on deactivatePlugin', () => {
  const host = createPluginHost(workspace);
  const git = host.createApi('cathedral-git');
  const other = host.createApi('other-plugin');
  const dispose = git.registerSlotItem('cathedral-git:diff-toolbar', {
    id: 'git-item',
    component: component('git'),
  });
  other.registerSlotItem('cathedral-git:diff-toolbar', {
    id: 'other-item',
    component: component('other'),
  });

  assert.deepEqual(
    host.slotItems('cathedral-git:diff-toolbar').value.map((entry) => entry.value.id),
    ['git-item', 'other-item'],
  );

  dispose();
  dispose();
  assert.deepEqual(
    host.slotItems('cathedral-git:diff-toolbar').value.map((entry) => entry.value.id),
    ['other-item'],
  );

  host.deactivatePlugin('other-plugin');
  assert.deepEqual(host.slotItems('cathedral-git:diff-toolbar').value, []);
  host.dispose();
});

type AnyRecord = Record<string, any>;

function fakeWorkspace() {
  const sessions = shallowRef<AnyRecord[]>([
    { id: 's1', title: 'One', provider: 'fake', model: 'm1' },
    { id: 's2', title: 'Two' },
  ]);
  const drafts = ref<Record<string, string>>({ s1: 'hello draft' });
  const layoutRoot = ref<AnyRecord>({
    type: 'leaf',
    id: 'p1',
    activeTabId: null,
    tabs: [] as AnyRecord[],
  });
  const notices: string[] = [];
  const sent: Array<[string, string]> = [];
  const openedChats: string[] = [];
  const closedTabs: Array<[string, string]> = [];
  const workspace = {
    sessions,
    drafts,
    defaultChatSessionId: ref('s1'),
    layoutRoot,
    showNotice: (text: string) => notices.push(text),
    updateDraft: (sessionId: string, text: string) => {
      drafts.value = { ...drafts.value, [sessionId]: text };
    },
    sendChatMessage: async (sessionId: string, text: string) => {
      sent.push([sessionId, text]);
      return text.trim() !== '';
    },
    openChatTab: async (session: AnyRecord) => {
      openedChats.push(session.id);
    },
    createNewChat: async () => {
      sessions.value = [{ id: 's3', title: 'Сессия #3' }, ...sessions.value];
    },
    patchSession: (sessionId: string, updated: AnyRecord) => {
      sessions.value = sessions.value.map((session) => (session.id === sessionId ? updated : session));
    },
    openTab: (tab: AnyRecord) => {
      const leaf = layoutRoot.value;
      const existing = leaf.tabs.find((item: AnyRecord) => item.id === tab.id);
      if (existing) Object.assign(existing, tab);
      else leaf.tabs = [...leaf.tabs, tab];
      leaf.activeTabId = tab.id;
    },
    closeTab: async (paneId: string, tabId: string) => {
      closedTabs.push([paneId, tabId]);
      const leaf = layoutRoot.value;
      leaf.tabs = leaf.tabs.filter((item: AnyRecord) => item.id !== tabId);
    },
  } as unknown as WorkspaceContext;
  return { workspace, sessions, drafts, layoutRoot, notices, sent, openedChats, closedTabs };
}

test('composer actions read, write and send drafts for the active or a given session', async () => {
  const fake = fakeWorkspace();
  const api = createPluginHost(fake.workspace).createApi('demo');

  assert.equal(api.composer.getDraft(), 'hello draft');
  assert.equal(api.composer.getDraft('s2'), '');
  api.composer.setDraft('edited', 's2');
  assert.equal(api.composer.getDraft('s2'), 'edited');
  api.composer.setDraft('active edit');
  assert.equal(fake.drafts.value.s1, 'active edit');

  await api.composer.send();
  assert.deepEqual(fake.sent, [['s1', 'active edit']]);
  await api.composer.send('explicit text', 's2');
  assert.deepEqual(fake.sent, [
    ['s1', 'active edit'],
    ['s2', 'explicit text'],
  ]);
  await assert.rejects(() => api.composer.send('   ', 's2'), /not sent/);
});

test('session actions list, open and create sessions in the workspace', async () => {
  const fake = fakeWorkspace();
  const host = createPluginHost(fake.workspace);
  const api = host.createApi('demo');

  assert.deepEqual(api.sessions.list(), [
    { id: 's1', title: 'One', provider: 'fake', model: 'm1' },
    { id: 's2', title: 'Two' },
  ]);
  assert.equal(api.sessions.activeId(), 's1');
  api.sessions.open('s2');
  assert.deepEqual(fake.openedChats, ['s2']);
  assert.throws(() => api.sessions.open('missing'), /unknown session/);

  const created = await api.sessions.create();
  assert.equal(created, 's3');
  assert.equal(api.sessions.list()[0].id, 's3');
  host.dispose();
});

test('tab actions open plugin tabs with props and close them by id', () => {
  const fake = fakeWorkspace();
  const api = createPluginHost(fake.workspace).createApi('demo');
  api.registerTabType({ kind: 'demo:settings', component: component('settings') });

  api.tabs.open('demo:settings', { id: 'main', title: 'Demo settings', props: { tab: 'x' } });
  const leaf = fake.layoutRoot.value;
  assert.equal(leaf.tabs.length, 1);
  assert.equal(leaf.tabs[0].id, 'demo:settings:main');
  assert.equal(leaf.tabs[0].kind, 'demo:settings');
  assert.equal(leaf.tabs[0].title, 'Demo settings');
  assert.deepEqual(leaf.tabs[0].props, { tab: 'x' });

  // Re-opening retargets the same tab with refreshed title/props.
  api.tabs.open('demo:settings', { id: 'main', title: 'Renamed', props: { tab: 'y' } });
  assert.equal(leaf.tabs.length, 1);
  assert.equal(leaf.tabs[0].title, 'Renamed');
  assert.deepEqual(leaf.tabs[0].props, { tab: 'y' });

  api.tabs.close('demo:settings:main');
  assert.deepEqual(fake.closedTabs, [['p1', 'demo:settings:main']]);
  // Unknown tabs are a no-op, and an empty kind is rejected.
  api.tabs.close('missing');
  assert.equal(fake.closedTabs.length, 1);
  assert.throws(() => api.tabs.open(''), /kind is required/);
});

test('notify joins title and body onto the workspace notice', () => {
  const fake = fakeWorkspace();
  const api = createPluginHost(fake.workspace).createApi('demo');
  api.notify({ title: 'Saved', tone: 'success' });
  api.notify({ title: 'Heads up', body: 'Restart needed', tone: 'warn' });
  api.notify({ title: '', body: '' });
  assert.deepEqual(fake.notices, ['Saved', 'Heads up: Restart needed']);
});

test('actions stay inert on a workspace without session state', async () => {
  const api = createPluginHost({} as WorkspaceContext).createApi('demo');
  assert.equal(api.composer.getDraft(), '');
  assert.deepEqual(api.sessions.list(), []);
  assert.equal(api.sessions.activeId(), '');
  api.composer.setDraft('nowhere');
  api.notify({ title: 'No shell' });
  api.tabs.close('anything');
  await assert.rejects(() => api.composer.send('hi'), /no active session/);
});

test('api.components exposes frozen design-system primitives when provided', () => {
  const FakeButton = { name: 'FakeButton' };
  const FakeBadge = { name: 'FakeBadge' };
  const host = createPluginHost({} as WorkspaceContext, undefined, {
    CatButton: FakeButton,
    CatBadge: FakeBadge,
  });
  const api = host.createApi('demo');
  assert.equal(api.components.CatButton, FakeButton);
  assert.equal(api.components.CatBadge, FakeBadge);
  assert.equal(Object.isFrozen(api.components), true);

  const emptyApi = createPluginHost({} as WorkspaceContext).createApi('demo');
  assert.deepEqual(emptyApi.components, {});
});
