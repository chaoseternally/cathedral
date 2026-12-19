// Workspace pane tree: the data model shared by the persistent layout, the
// recursive <SplitPane> grid and the project-layout serializer.

export type BuiltinTabKind =
  | 'chat'
  | 'context'
  | 'diff'
  | 'full-diff'
  | 'commit-diff'
  | 'code'
  | 'terminal'
  | 'acp-child';

export interface TabItem {
  id: string;
  kind: BuiltinTabKind | (string & {});
  title: string;
  sessionId?: string;
  filePath?: string;
  /** 1-based target line for code tabs opened from a file citation. */
  line?: number;
  scope?: string;
  commitSha?: string;
  terminalId?: string;
  /** Plugin-tab payload, handed to the tab component as part of the tab. */
  props?: Record<string, unknown>;
}

/** Builds the code tab for `path`, optionally aimed at a 1-based line. */
export function codeTabItem(path: string, line?: number): TabItem {
  const target = line && Number.isFinite(line) && line > 0 ? Math.floor(line) : undefined;
  return {
    id: 'code:' + path,
    kind: 'code',
    title: path.split('/').pop() || path,
    filePath: path,
    ...(target ? { line: target } : {}),
  };
}

export type LeafNode = { type: 'leaf'; id: string; tabs: TabItem[]; activeTabId: string | null };
export type SplitNode = {
  type: 'split';
  id: string;
  dir: 'row' | 'col';
  ratio: number;
  a: LayoutNode;
  b: LayoutNode;
};

export type LayoutNode = LeafNode | SplitNode;

export function collectLeaves(node: LayoutNode, out: LeafNode[] = []): LeafNode[] {
  if (node.type === 'leaf') out.push(node);
  else {
    collectLeaves(node.a, out);
    collectLeaves(node.b, out);
  }
  return out;
}

export function findLeaf(node: LayoutNode, id: string): LeafNode | null {
  if (node.type === 'leaf') return node.id === id ? node : null;
  return findLeaf(node.a, id) || findLeaf(node.b, id);
}

export function hasNodeId(node: LayoutNode, id: string): boolean {
  if (node.id === id) return true;
  if (node.type === 'leaf') return false;
  return hasNodeId(node.a, id) || hasNodeId(node.b, id);
}

export function findSplit(node: LayoutNode, id: string): SplitNode | null {
  if (node.type === 'leaf') return null;
  if (node.id === id) return node;
  return findSplit(node.a, id) || findSplit(node.b, id);
}

export function replaceNode(root: LayoutNode, targetId: string, repl: LayoutNode): LayoutNode {
  if (root.id === targetId) return repl;
  if (root.type === 'leaf') return root;
  return { ...root, a: replaceNode(root.a, targetId, repl), b: replaceNode(root.b, targetId, repl) };
}

export function removeLeaf(root: LayoutNode, leafId: string): LayoutNode {
  if (root.type === 'leaf') return root;
  if (root.a.type === 'leaf' && root.a.id === leafId) return root.b;
  if (root.b.type === 'leaf' && root.b.id === leafId) return root.a;
  return { ...root, a: removeLeaf(root.a, leafId), b: removeLeaf(root.b, leafId) };
}

export function activeTabOf(leaf: LayoutNode): TabItem | null {
  if (leaf.type !== 'leaf') return null;
  return leaf.tabs.find((tab) => tab.id === leaf.activeTabId) || leaf.tabs[0] || null;
}
