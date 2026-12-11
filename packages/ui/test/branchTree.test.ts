import assert from 'node:assert/strict';
import { register } from 'node:module';
import test from 'node:test';
import type { MessageNode } from '../src/types';

register('./ts-extension-hooks.mjs', import.meta.url);
const { buildBranchTree } = await import('../src/branchTree.ts');

function msg(id: string, parent_id: string, author: 'user' | 'assistant' = 'user', minute = 0): MessageNode {
  return {
    id,
    parent_id,
    author,
    model: author === 'assistant' ? 'gemini-4-neon' : '',
    content: `msg ${id}`,
    created_at: `2026-12-12T10:${String(minute).padStart(2, '0')}:00Z`,
    status: 'done',
  };
}

test('buildBranchTree emits branch headers at fork points and marks only the fork child as branch start', () => {
  const nodes: MessageNode[] = [
    msg('u1', '', 'user', 1),
    msg('a1', 'u1', 'assistant', 2),
    // Branch 1
    msg('u2a', 'a1', 'user', 3),
    msg('a2a', 'u2a', 'assistant', 4),
    // Branch 2
    msg('u2b', 'a1', 'user', 5),
    msg('a2b', 'u2b', 'assistant', 6),
  ];

  const { rows, summary } = buildBranchTree(nodes, 'a2a', { collapseLinear: false });
  assert.equal(summary.totalMessages, 6);
  assert.equal(summary.branchCount, 2);
  assert.equal(summary.forkCount, 1);

  assert.deepEqual(
    rows.map((row) => (row.kind === 'branch-header' ? `hdr:${row.branchIndex}/${row.branchTotal}` : row.kind === 'node' ? row.node.id : 'col')),
    ['u1', 'a1', 'hdr:1/2', 'u2a', 'a2a', 'hdr:2/2', 'u2b', 'a2b'],
  );

  // Active path runs through u1 -> a1 -> Branch 1 -> u2a -> a2a, not Branch 2.
  const byKey = new Map(rows.map((row) => [row.key, row]));
  assert.equal(byKey.get('node:u1')?.onActivePath, true);
  assert.equal(byKey.get('node:a1')?.onActivePath, true);
  assert.equal(byKey.get('hdr:u2a')?.onActivePath, true);
  assert.equal(byKey.get('node:u2a')?.onActivePath, true);
  assert.equal(byKey.get('node:a2a')?.onActivePath, true);
  assert.equal(byKey.get('hdr:u2b')?.onActivePath, false);
  assert.equal(byKey.get('node:u2b')?.onActivePath, false);

  // Only fork child u2a/u2b is marked isBranchStart, not linear follower a2a/a2b.
  const u2a = byKey.get('node:u2a');
  const a2a = byKey.get('node:a2a');
  assert.ok(u2a && u2a.kind === 'node');
  assert.ok(a2a && a2a.kind === 'node');
  assert.equal(u2a.isBranchStart, true);
  assert.equal(a2a.isBranchStart, false);
  assert.equal(u2a.siblingContinues, true);

  const u2b = byKey.get('node:u2b');
  assert.ok(u2b && u2b.kind === 'node');
  assert.equal(u2b.siblingContinues, false);
});

test('buildBranchTree collapses long linear runs and expands them on request or when active head is inside', () => {
  const nodes: MessageNode[] = [
    msg('m1', '', 'user', 1),
    msg('m2', 'm1', 'assistant', 2),
    msg('m3', 'm2', 'user', 3),
    msg('m4', 'm3', 'assistant', 4),
    msg('m5', 'm4', 'user', 5),
    msg('m6', 'm5', 'assistant', 6),
  ];

  // Collapsed by default: m1, collapsed(4), m6
  const collapsed = buildBranchTree(nodes, 'm6', { collapseLinear: true });
  assert.deepEqual(
    collapsed.rows.map((r) => (r.kind === 'collapsed' ? `col:${r.hiddenCount}` : r.kind === 'node' ? r.node.id : 'hdr')),
    ['m1', 'col:4', 'm6'],
  );

  // Manually expanded run shows all 6 nodes
  const expanded = buildBranchTree(nodes, 'm6', { collapseLinear: true, expandedRunIds: new Set(['m1']) });
  assert.equal(expanded.rows.length, 6);

  // Active head inside the middle of the run prevents hiding it
  const midActive = buildBranchTree(nodes, 'm3', { collapseLinear: true });
  assert.equal(midActive.rows.length, 6);
  const m3 = midActive.rows.find((r) => r.kind === 'node' && r.node.id === 'm3');
  assert.ok(m3 && m3.kind === 'node' && m3.isActiveHead);
});

test('buildBranchTree handles multi-root trees and nested forks with accurate ancestor rails', () => {
  const nodes: MessageNode[] = [
    msg('r1', '', 'user', 1),
    msg('r1a', 'r1', 'assistant', 2),
    msg('r1b', 'r1', 'assistant', 3),
    msg('r2', '', 'user', 4),
  ];

  const { rows, summary } = buildBranchTree(nodes, 'r1b', { collapseLinear: false });
  assert.equal(summary.branchCount, 3);
  assert.equal(summary.forkCount, 2);

  // r1a is depth 2 under root 1 (which still has sibling root 2 below -> ancestorRails[0].continues === true)
  const r1aHeader = rows.find((r) => r.kind === 'branch-header' && r.branchRootId === 'r1a');
  assert.ok(r1aHeader && r1aHeader.kind === 'branch-header');
  assert.equal(r1aHeader.depth, 2);
  assert.equal(r1aHeader.ancestorRails.length, 1);
  assert.equal(r1aHeader.ancestorRails[0]?.continues, true);
  assert.equal(r1aHeader.isLastSibling, false);

  // r1b header targets r1b and is on active path
  const r1bHeader = rows.find((r) => r.kind === 'branch-header' && r.branchRootId === 'r1b');
  assert.ok(r1bHeader && r1bHeader.kind === 'branch-header');
  assert.equal(r1bHeader.isLastSibling, true);
  assert.equal(r1bHeader.onActivePath, true);
  assert.equal(r1bHeader.targetHeadId, 'r1b');
});
