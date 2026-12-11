import type { MessageNode } from './types';

/**
 * Pure layout builder for the "Ветки диалога" tree modal.
 *
 * Groups linear runs between forks, emits explicit branch headers at every
 * fork point, tracks ancestor rail continuations for `├` / `└` / `│`
 * connectors, highlights the entire active root-to-head path, and optionally
 * collapses long linear runs while keeping the active head visible.
 */

export interface RailSegment {
  /** Whether a vertical line continues through this column for a later sibling. */
  continues: boolean;
  /** Whether this rail belongs to the active path. */
  active: boolean;
}

export interface BranchHeaderRow {
  kind: 'branch-header';
  key: string;
  /** First message of this branch (the fork child). */
  branchRootId: string;
  /** Target message to activate when clicking the header (active head if on active path, else newest leaf). */
  targetHeadId: string;
  /** 1-based sibling index at this fork. */
  branchIndex: number;
  /** Total sibling branches at this fork. */
  branchTotal: number;
  /** Total messages in this branch's subtree. */
  messageCount: number;
  /** Visual nesting depth (1+ for forked branches). */
  depth: number;
  /** Rails for ancestor columns 0..depth-2. */
  ancestorRails: RailSegment[];
  /** Whether this is the last sibling at this fork (`└` vs `├`). */
  isLastSibling: boolean;
  /** Whether this branch is on the active root-to-head path. */
  onActivePath: boolean;
}

export interface BranchNodeRow {
  kind: 'node';
  key: string;
  node: MessageNode;
  depth: number;
  ancestorRails: RailSegment[];
  /** Whether the branch's own column continues to a later sibling. */
  siblingContinues: boolean;
  /** True only for the very first message of a forked branch. */
  isBranchStart: boolean;
  /** True when this node has >1 children (a fork point). */
  isForkParent: boolean;
  /** Number of child branches when `isForkParent` is true. */
  forkChildCount: number;
  /** True when this node has no children (end of a branch). */
  isLeaf: boolean;
  /** True when this node lies on the active root-to-head path. */
  onActivePath: boolean;
  /** True when this node is the exact `activeBranchHead`. */
  isActiveHead: boolean;
}

export interface BranchCollapsedRow {
  kind: 'collapsed';
  key: string;
  runId: string;
  hiddenCount: number;
  depth: number;
  ancestorRails: RailSegment[];
  siblingContinues: boolean;
  onActivePath: boolean;
}

export type BranchTreeRow = BranchHeaderRow | BranchNodeRow | BranchCollapsedRow;

export interface BranchTreeSummary {
  totalMessages: number;
  /** Number of leaf branches in the tree. */
  branchCount: number;
  /** Number of fork points (including multi-root). */
  forkCount: number;
}

export interface BranchTreeResult {
  rows: BranchTreeRow[];
  summary: BranchTreeSummary;
}

export interface BuildBranchTreeOptions {
  /** Collapse linear runs longer than 3 messages (keeping first + last). */
  collapseLinear?: boolean;
  /** Run IDs manually expanded by the user. */
  expandedRunIds?: ReadonlySet<string>;
}

function timestampMs(node: MessageNode): number {
  const parsed = Date.parse(node.created_at);
  return Number.isFinite(parsed) ? parsed : 0;
}

function sortSiblings(list: MessageNode[]): MessageNode[] {
  return list
    .map((node, order) => ({ node, order }))
    .sort((a, b) => timestampMs(a.node) - timestampMs(b.node) || a.order - b.order)
    .map((entry) => entry.node);
}

/**
 * Builds the flat, rail-annotated row list for the dialog branch tree.
 */
export function buildBranchTree(
  nodes: readonly MessageNode[],
  activeHeadId: string,
  options: BuildBranchTreeOptions = {},
): BranchTreeResult {
  if (!nodes.length) {
    return { rows: [], summary: { totalMessages: 0, branchCount: 0, forkCount: 0 } };
  }

  const collapseLinear = options.collapseLinear ?? true;
  const expandedRunIds = options.expandedRunIds ?? new Set<string>();

  const byId = new Map<string, MessageNode>();
  for (const node of nodes) byId.set(node.id, node);

  const rawChildren = new Map<string, MessageNode[]>();
  const rawRoots: MessageNode[] = [];
  for (const node of nodes) {
    const pid = node.parent_id;
    if (pid && byId.has(pid)) {
      const list = rawChildren.get(pid);
      if (list) list.push(node);
      else rawChildren.set(pid, [node]);
    } else {
      rawRoots.push(node);
    }
  }

  const children = new Map<string, MessageNode[]>();
  for (const [pid, list] of rawChildren) children.set(pid, sortSiblings(list));
  const roots = sortSiblings(rawRoots);

  // Active root-to-head path.
  const activePath = new Set<string>();
  if (activeHeadId && byId.has(activeHeadId)) {
    let cursor: MessageNode | undefined = byId.get(activeHeadId);
    while (cursor && !activePath.has(cursor.id)) {
      activePath.add(cursor.id);
      cursor = cursor.parent_id ? byId.get(cursor.parent_id) : undefined;
    }
  }

  // Memoized subtree message count and newest leaf id.
  const countMemo = new Map<string, number>();
  const leafMemo = new Map<string, string>();
  let leafCount = 0;
  let forkCount = roots.length > 1 ? 1 : 0;

  const measure = (id: string, visiting: Set<string>): number => {
    const cached = countMemo.get(id);
    if (cached !== undefined) return cached;
    if (visiting.has(id)) return 0;
    visiting.add(id);
    const kids = children.get(id) ?? [];
    if (kids.length === 0) {
      leafCount += 1;
      leafMemo.set(id, id);
      countMemo.set(id, 1);
      return 1;
    }
    if (kids.length > 1) forkCount += 1;
    let total = 1;
    for (const kid of kids) total += measure(kid.id, visiting);
    const newestKid = kids[kids.length - 1];
    leafMemo.set(id, newestKid ? (leafMemo.get(newestKid.id) ?? newestKid.id) : id);
    countMemo.set(id, total);
    return total;
  };

  const visiting = new Set<string>();
  for (const root of roots) measure(root.id, visiting);

  const rows: BranchTreeRow[] = [];
  const emitted = new Set<string>();

  const walkSegment = (
    start: MessageNode,
    depth: number,
    ancestorRails: RailSegment[],
    siblingMeta: {
      index: number;
      total: number;
      isLast: boolean;
      parentActive: boolean;
    } | null,
  ) => {
    if (emitted.has(start.id)) return;

    // Collect the maximal linear run starting at `start`.
    const run: MessageNode[] = [];
    let current: MessageNode | undefined = start;
    while (current && !emitted.has(current.id)) {
      emitted.add(current.id);
      run.push(current);
      const kids: MessageNode[] = children.get(current.id) ?? [];
      if (kids.length === 1) current = kids[0];
      else break;
    }
    if (!run.length) return;

    const first = run[0];
    const last = run[run.length - 1];
    const branchOnActivePath = activePath.has(first.id);
    const siblingContinues = siblingMeta ? !siblingMeta.isLast : false;

    if (siblingMeta) {
      rows.push({
        kind: 'branch-header',
        key: `hdr:${first.id}`,
        branchRootId: first.id,
        targetHeadId: branchOnActivePath && activeHeadId ? activeHeadId : (leafMemo.get(first.id) ?? last.id),
        branchIndex: siblingMeta.index,
        branchTotal: siblingMeta.total,
        messageCount: countMemo.get(first.id) ?? run.length,
        depth,
        ancestorRails,
        isLastSibling: siblingMeta.isLast,
        onActivePath: branchOnActivePath,
      });
    }

    const activeHeadInMiddle =
      run.length > 3 && run.slice(1, -1).some((node) => node.id === activeHeadId);
    const shouldCollapse =
      collapseLinear && run.length > 3 && !expandedRunIds.has(first.id) && !activeHeadInMiddle;

    const pushNode = (node: MessageNode, isFirstInRun: boolean) => {
      const kids = children.get(node.id) ?? [];
      rows.push({
        kind: 'node',
        key: `node:${node.id}`,
        node,
        depth,
        ancestorRails,
        siblingContinues,
        isBranchStart: Boolean(siblingMeta) && isFirstInRun,
        isForkParent: kids.length > 1,
        forkChildCount: kids.length,
        isLeaf: kids.length === 0,
        onActivePath: activePath.has(node.id),
        isActiveHead: node.id === activeHeadId,
      });
    };

    if (shouldCollapse) {
      pushNode(first, true);
      rows.push({
        kind: 'collapsed',
        key: `col:${first.id}`,
        runId: first.id,
        hiddenCount: run.length - 2,
        depth,
        ancestorRails,
        siblingContinues,
        onActivePath: activePath.has(last.id),
      });
      pushNode(last, false);
    } else {
      for (let i = 0; i < run.length; i += 1) {
        pushNode(run[i], i === 0);
      }
    }

    const forkKids = children.get(last.id) ?? [];
    if (forkKids.length > 1) {
      const nextAncestorRails: RailSegment[] =
        depth > 0
          ? [...ancestorRails, { continues: siblingContinues, active: false }]
          : ancestorRails;
      for (let i = 0; i < forkKids.length; i += 1) {
        const kid = forkKids[i];
        walkSegment(kid, depth + 1, nextAncestorRails, {
          index: i + 1,
          total: forkKids.length,
          isLast: i === forkKids.length - 1,
          parentActive: activePath.has(last.id),
        });
      }
    }
  };

  if (roots.length > 1) {
    for (let i = 0; i < roots.length; i += 1) {
      walkSegment(roots[i], 1, [], {
        index: i + 1,
        total: roots.length,
        isLast: i === roots.length - 1,
        parentActive: false,
      });
    }
  } else {
    walkSegment(roots[0], 0, [], null);
  }

  return {
    rows,
    summary: {
      totalMessages: nodes.length,
      branchCount: Math.max(1, leafCount),
      forkCount,
    },
  };
}
