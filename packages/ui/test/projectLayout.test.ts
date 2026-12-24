import test from 'node:test';
import assert from 'node:assert/strict';
import { codeTabItem } from '../src/layout.ts';
import { nextLayoutSeq, parseWorkspaceLayout, serializeWorkspaceLayout } from '../src/projectLayout.ts';

test('codeTabItem carries an optional target line', () => {
  assert.deepEqual(codeTabItem('src/App.vue', 42), {
    id: 'code:src/App.vue',
    kind: 'code',
    title: 'App.vue',
    filePath: 'src/App.vue',
    line: 42,
  });
  assert.deepEqual(codeTabItem('src/App.vue'), {
    id: 'code:src/App.vue',
    kind: 'code',
    title: 'App.vue',
    filePath: 'src/App.vue',
  });
  assert.equal('line' in codeTabItem('src/App.vue', 0), false);
  assert.equal('line' in codeTabItem('src/App.vue', -1), false);
});

test('nextLayoutSeq advances past the highest pane and split id in a restored tree', () => {
  const raw = JSON.stringify({
    version: 1,
    activePaneId: 'p4',
    leftOpen: true,
    leftWidth: 245,
    leftTab: 'chats',
    layout: {
      type: 'split',
      id: 'sp5',
      dir: 'col',
      ratio: 0.5,
      a: { type: 'leaf', id: 'p1', activeTabId: 'chat:1', tabs: [{ id: 'chat:1', kind: 'chat', title: 'Chat' }] },
      b: { type: 'leaf', id: 'p4', activeTabId: 'diff:a', tabs: [{ id: 'diff:a', kind: 'diff', title: 'Diff' }] },
    },
  });
  const parsed = parseWorkspaceLayout(raw);
  assert.ok(parsed);
  assert.equal(nextLayoutSeq(parsed.layout), 6);
});

test('parseWorkspaceLayout deduplicates colliding pane and split ids', () => {
  const raw = JSON.stringify({
    version: 1,
    activePaneId: 'p2',
    leftOpen: true,
    leftWidth: 245,
    leftTab: 'chats',
    layout: {
      type: 'split',
      id: 'sp3',
      dir: 'col',
      ratio: 0.5,
      a: {
        type: 'split',
        id: 'sp3',
        dir: 'row',
        ratio: 0.5,
        a: { type: 'leaf', id: 'p1', activeTabId: null, tabs: [] },
        b: { type: 'leaf', id: 'p2', activeTabId: null, tabs: [] },
      },
      b: { type: 'leaf', id: 'p2', activeTabId: null, tabs: [] },
    },
  });
  const parsed = parseWorkspaceLayout(raw);
  assert.ok(parsed);
  const ids = new Set<string>();
  const collect = (node: typeof parsed.layout) => {
    assert.equal(ids.has(node.id), false, `duplicate id ${node.id}`);
    ids.add(node.id);
    if (node.type === 'split') {
      collect(node.a);
      collect(node.b);
    }
  };
  collect(parsed.layout);
  assert.equal(ids.size, 5);
});

test('plugin tabs survive reload alongside chat before registration', () => {
  const tabs = [
    { id: 'chat:1', kind: 'chat', title: 'Chat', sessionId: '1' },
    { id: 'report', kind: 'demo.report', title: 'Report', props: { filters: ['open'] } },
  ];
  const raw = serializeWorkspaceLayout({
    activePaneId: 'p2', leftOpen: true, leftWidth: 245, leftTab: 'chats',
    layout: { type: 'leaf', id: 'p2', activeTabId: 'report', tabs },
  });
  assert.deepEqual(parseWorkspaceLayout(raw), JSON.parse(raw));
  assert.equal(parseWorkspaceLayout(raw.replace('demo.report', ' ')), null);
});
