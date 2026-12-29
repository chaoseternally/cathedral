import test from 'node:test';
import assert from 'node:assert/strict';
import { useLayout } from '../src/composables/useLayout.ts';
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

function tabWorkspace() {
  let saves = 0;
  const layout = useLayout({
    scheduleSave() { saves++; },
    focusTerminal() {},
    currentProjectId: () => 'project',
    showNotice() {},
    closeTerminal: async () => true,
  });
  const pane = (id: string, names: string[]) => ({
    type: 'leaf' as const, id, activeTabId: 'code:' + names[0], tabs: names.map(name => codeTabItem(name)),
  });
  const a = pane('p1', ['a', 'b', 'c']);
  const b = pane('p2', ['d']);
  layout.restoreLayout({ type: 'split', id: 'sp3', dir: 'row', ratio: 0.5, a, b });
  function drop(name: string, slot: number, fromPaneId = 'p1') {
    layout.dragTab.value = { fromPaneId, tabId: 'code:' + name };
    layout.onDropTab('p1', 'center', slot);
    assert.equal(layout.dragTab.value, null);
    return a.tabs.map(tab => tab.title).join('');
  }
  return { layout, a, drop, saves: () => saves };
}

test('tab strip moves tabs in both directions without switching the active tab', () => {
  const { a, drop, saves } = tabWorkspace();
  assert.equal(drop('a', 3), 'bca');
  assert.equal(drop('c', 0), 'cba');
  assert.equal(drop('c', 2), 'bca');
  assert.equal(a.activeTabId, 'code:a');
  assert.equal(saves(), 3);
});

test('dropping beside the source or dragging a stale tab does not save', () => {
  const { drop, saves } = tabWorkspace();
  assert.equal(drop('b', 1), 'abc');
  assert.equal(drop('b', 2), 'abc');
  assert.equal(drop('gone', 0), 'abc');
  assert.equal(saves(), 0);
});

test('tab strip accepts a precise cross-pane drop and collapses the empty source', () => {
  const { layout, a, drop, saves } = tabWorkspace();
  assert.equal(drop('d', 1, 'p2'), 'adbc');
  assert.equal(a.activeTabId, 'code:d');
  assert.equal(layout.layoutRoot.value.id, 'p1');
  assert.equal(saves(), 1);
});
