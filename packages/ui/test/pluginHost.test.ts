import test from 'node:test';
import assert from 'node:assert/strict';
import { createPluginHost, isEditableTarget, matchesKeybinding } from '../src/plugins/pluginHost.ts';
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
