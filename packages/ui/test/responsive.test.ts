import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import {
  MIN_SPLIT_PANE_HEIGHT,
  MIN_SPLIT_PANE_WIDTH,
  SIDEBAR_OVERLAY_MAX_WIDTH,
  pickCompactLeaf,
  shouldCompactSplit,
} from '../src/responsive.ts';
import { collectLeaves, type LayoutNode } from '../src/layout.ts';
import { useUiShell } from '../src/composables/useUiShell.ts';
import { useLayout } from '../src/composables/useLayout.ts';

function twoPaneTree(): LayoutNode {
  return {
    type: 'split',
    id: 'sp1',
    dir: 'row',
    ratio: 0.5,
    a: {
      type: 'leaf',
      id: 'p1',
      activeTabId: 'chat:one',
      tabs: [{ id: 'chat:one', kind: 'chat', title: 'One', sessionId: 'one' }],
    },
    b: {
      type: 'leaf',
      id: 'p2',
      activeTabId: 'code:a.ts',
      tabs: [{ id: 'code:a.ts', kind: 'code', title: 'a.ts', filePath: 'a.ts' }],
    },
  };
}

test('sidebar overlays the main column and closes on selection only on small screens', () => {
  const media = Object.assign(new EventTarget(), { matches: true });
  const original = globalThis.window;
  globalThis.window = { matchMedia(query) {
    assert.equal(query, `(max-width: ${SIDEBAR_OVERLAY_MAX_WIDTH}px)`);
    return media;
  } };
  try {
    const shell = useUiShell({ onChange() {} });
    const overlayGrid = shell.gridCols.value;
    shell.closeLeftIfOverlay();
    assert.equal(shell.leftOpen.value, false);
    assert.equal(shell.gridCols.value, overlayGrid);
    media.matches = false;
    media.dispatchEvent(new Event('change'));
    shell.leftOpen.value = true;
    shell.closeLeftIfOverlay();
    assert.equal(shell.leftOpen.value, true);
    assert.notEqual(shell.gridCols.value, overlayGrid);
    shell.dispose();
    media.matches = true;
    media.dispatchEvent(new Event('change'));
    assert.equal(shell.sidebarOverlay.value, false);
  } finally {
    if (original === undefined) delete globalThis.window;
    else globalThis.window = original;
  }
});

test('a split compacts only when both sides fall below the usable minimum', () => {
  assert.equal(shouldCompactSplit('row', 342, 800), true, '390px phone minus activity bar');
  assert.equal(shouldCompactSplit('row', MIN_SPLIT_PANE_WIDTH * 2 - 1, 800), true);
  assert.equal(shouldCompactSplit('row', MIN_SPLIT_PANE_WIDTH * 2, 800), false);
  assert.equal(shouldCompactSplit('row', 527, 720), false, 'two ~260px panes stay usable');
  assert.equal(shouldCompactSplit('col', 390, MIN_SPLIT_PANE_HEIGHT * 2 - 1), true);
  assert.equal(shouldCompactSplit('col', 390, MIN_SPLIT_PANE_HEIGHT * 2), false);
  assert.equal(shouldCompactSplit('row', 0, 0), false);
});

test('compact split shows the active leaf and leaves the layout tree untouched', () => {
  const tree = twoPaneTree();
  const snapshot = JSON.parse(JSON.stringify(tree));
  assert.equal(pickCompactLeaf(tree, 'p2')?.id, 'p2');
  assert.equal(pickCompactLeaf(tree, 'p1')?.id, 'p1');
  assert.equal(pickCompactLeaf(tree, 'missing')?.id, 'p1');
  assert.deepEqual(tree, snapshot);
  assert.deepEqual(collectLeaves(tree).map((leaf) => leaf.id), ['p1', 'p2']);
});

test('activatePane switches the compact split without mutating the layout', () => {
  const layout = useLayout({
    showNotice() {},
    closeTerminal: async () => true,
    scheduleSave() {},
    focusTerminal() {},
    currentProjectId: () => 'prj',
  });
  const tree = twoPaneTree();
  layout.restoreLayout(tree);
  const snapshot = JSON.parse(JSON.stringify(layout.layoutRoot.value));
  layout.activatePane('p2');
  assert.equal(layout.activePaneId.value, 'p2');
  assert.deepEqual(layout.layoutRoot.value, snapshot);
  layout.activatePane('no-such-pane');
  assert.equal(layout.activePaneId.value, 'p2');
});

test('responsive shell, chat metadata and composer rules remain in the stylesheet', () => {
  const css = fs.readFileSync(path.resolve(import.meta.dirname, '../src/styles.css'), 'utf8');
  assert.match(css, /\.workspace--overlay/);
  assert.match(css, /\.sidebar-backdrop/);
  assert.match(css, /\.split-node\.split-node--compact/);
  assert.match(css, /@container chat \(max-width: 540px\)/);
  assert.match(css, /@container composer \(max-width: 440px\)/);
  assert.match(css, /\.msg-meta-right[\s\S]*?flex-wrap: wrap/);
  assert.match(css, /\.composer-bottom \{ flex-wrap: wrap;/);
});
