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
import type { Component } from 'vue';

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
