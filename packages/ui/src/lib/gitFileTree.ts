import type { GitFileChange } from '../types';

export interface GitTreeDirNode {
  kind: 'dir';
  name: string;
  path: string;
  children: GitTreeNode[];
  fileCount: number;
}

export interface GitTreeFileNode {
  kind: 'file';
  name: string;
  path: string;
  change: GitFileChange;
}

export type GitTreeNode = GitTreeDirNode | GitTreeFileNode;

export type GitTreeFlatRow =
  | {
      kind: 'dir';
      key: string;
      path: string;
      label: string;
      depth: number;
      collapsed: boolean;
      fileCount: number;
    }
  | {
      kind: 'file';
      key: string;
      name: string;
      depth: number;
      change: GitFileChange;
    };

interface MutableDir {
  name: string;
  path: string;
  dirs: Map<string, MutableDir>;
  files: GitTreeFileNode[];
}

function finalizeDir(dir: MutableDir): GitTreeDirNode {
  // Compact single-child directory chains (VS Code style: `a/b/c`).
  let cur = dir;
  let label = cur.name;
  let fullPath = cur.path;
  while (cur.files.length === 0 && cur.dirs.size === 1) {
    const only = cur.dirs.values().next().value!;
    label = label ? `${label}/${only.name}` : only.name;
    fullPath = only.path;
    cur = only;
  }

  const childDirs = [...cur.dirs.values()]
    .map(finalizeDir)
    .sort((a, b) => a.name.localeCompare(b.name));
  const childFiles = [...cur.files].sort((a, b) => a.name.localeCompare(b.name));
  const children: GitTreeNode[] = [...childDirs, ...childFiles];
  const fileCount =
    childFiles.length + childDirs.reduce((sum, item) => sum + item.fileCount, 0);

  return {
    kind: 'dir',
    name: label,
    path: fullPath,
    children,
    fileCount,
  };
}

/** Builds a sorted, single-child-compacted directory tree from flat git file paths. */
export function buildGitFileTree(files: readonly GitFileChange[]): GitTreeNode[] {
  const root: MutableDir = { name: '', path: '', dirs: new Map(), files: [] };

  for (const change of files) {
    const parts = change.path.split('/').filter(Boolean);
    if (parts.length <= 1) {
      root.files.push({
        kind: 'file',
        name: parts[0] || change.path,
        path: change.path,
        change,
      });
      continue;
    }
    let cur = root;
    let prefix = '';
    for (let i = 0; i < parts.length - 1; i++) {
      const seg = parts[i];
      prefix = prefix ? `${prefix}/${seg}` : seg;
      let next = cur.dirs.get(seg);
      if (!next) {
        next = { name: seg, path: prefix, dirs: new Map(), files: [] };
        cur.dirs.set(seg, next);
      }
      cur = next;
    }
    const fileName = parts[parts.length - 1];
    cur.files.push({
      kind: 'file',
      name: fileName,
      path: change.path,
      change,
    });
  }

  const dirs = [...root.dirs.values()]
    .map(finalizeDir)
    .sort((a, b) => a.name.localeCompare(b.name));
  const rootFiles = [...root.files].sort((a, b) => a.name.localeCompare(b.name));
  return [...dirs, ...rootFiles];
}

/** Flattens a git file tree into renderable rows respecting `collapsedDirs`. */
export function flattenGitFileTree(
  nodes: readonly GitTreeNode[],
  collapsedDirs: Readonly<Record<string, boolean>>,
  scopePrefix: string,
  depth = 0,
  out: GitTreeFlatRow[] = [],
): GitTreeFlatRow[] {
  for (const node of nodes) {
    if (node.kind === 'dir') {
      const collapsed = Boolean(collapsedDirs[node.path]);
      out.push({
        kind: 'dir',
        key: `${scopePrefix}:dir:${node.path}`,
        path: node.path,
        label: node.name,
        depth,
        collapsed,
        fileCount: node.fileCount,
      });
      if (!collapsed) {
        flattenGitFileTree(node.children, collapsedDirs, scopePrefix, depth + 1, out);
      }
    } else {
      out.push({
        kind: 'file',
        key: `${scopePrefix}:file:${node.change.path}:${node.change.old_path || ''}`,
        name: node.name,
        depth,
        change: node.change,
      });
    }
  }
  return out;
}
