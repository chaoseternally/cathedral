import test from 'node:test';
import assert from 'node:assert/strict';
import { buildGitFileTree, flattenGitFileTree } from '../src/lib/gitFileTree.ts';

test('buildGitFileTree compacts single-child directories and sorts dirs before files', () => {
  const tree = buildGitFileTree([
    { status: 'M', path: 'README.md' },
    { status: 'M', path: 'packages/ui/src/components/SidebarGit.vue' },
    { status: 'A', path: 'packages/ui/src/components/AppSidebar.vue' },
    { status: 'M', path: 'packages/core/src/Git.fl' },
  ]);

  assert.equal(tree.length, 2);
  assert.equal(tree[0].kind, 'dir');
  assert.equal(tree[0].name, 'packages');
  assert.equal(tree[0].fileCount, 3);
  assert.equal(tree[1].kind, 'file');
  assert.equal(tree[1].name, 'README.md');

  const pkgChildren = tree[0].children;
  assert.equal(pkgChildren.length, 2);
  assert.equal(pkgChildren[0].kind, 'dir');
  assert.equal(pkgChildren[0].name, 'core/src');
  assert.equal(pkgChildren[0].path, 'packages/core/src');
  assert.equal(pkgChildren[1].kind, 'dir');
  assert.equal(pkgChildren[1].name, 'ui/src/components');
  assert.equal(pkgChildren[1].path, 'packages/ui/src/components');
  assert.equal(pkgChildren[1].fileCount, 2);
});

test('flattenGitFileTree respects collapsed directories and tracks depth', () => {
  const tree = buildGitFileTree([
    { status: 'M', path: 'a/b/one.ts' },
    { status: 'M', path: 'a/b/two.ts' },
    { status: 'M', path: 'root.ts' },
  ]);

  const expanded = flattenGitFileTree(tree, {}, 'unstaged');
  assert.deepEqual(
    expanded.map((r) => `${r.kind}:${r.depth}:${r.kind === 'dir' ? r.label : r.name}`),
    ['dir:0:a/b', 'file:1:one.ts', 'file:1:two.ts', 'file:0:root.ts'],
  );

  const collapsed = flattenGitFileTree(tree, { 'a/b': true }, 'unstaged');
  assert.deepEqual(
    collapsed.map((r) => `${r.kind}:${r.depth}:${r.kind === 'dir' ? r.label : r.name}`),
    ['dir:0:a/b', 'file:0:root.ts'],
  );
});
