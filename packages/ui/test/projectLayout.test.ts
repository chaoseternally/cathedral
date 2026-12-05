import test from 'node:test';
import assert from 'node:assert/strict';
import { nextLayoutSeq, parseWorkspaceLayout } from '../src/projectLayout.ts';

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
