// Per-project workspace layout: pane tree + open tabs, persisted through
// PUT /api/projects/:id/layout and restored on project switch or reload.
import type { LayoutNode, TabItem } from './layout';

export interface WorkspaceLayout {
  version: 1;
  layout: LayoutNode;
  activePaneId: string;
  leftOpen: boolean;
  leftWidth: number;
  leftTab: string;
}

const TAB_KINDS: Record<string, true> = {
  chat: true,
  context: true,
  diff: true,
  'full-diff': true,
  'commit-diff': true,
  code: true,
  terminal: true,
  'acp-child': true,
};
const MAX_DEPTH = 12;

function isValidTab(value: unknown): value is TabItem {
  if (!value || typeof value !== 'object') return false;
  const tab = value as Partial<TabItem>;
  return (
    typeof tab.id === 'string' &&
    tab.id.length > 0 &&
    typeof tab.title === 'string' &&
    typeof tab.kind === 'string' &&
    TAB_KINDS[tab.kind] === true &&
    (tab.line === undefined || (typeof tab.line === 'number' && Number.isFinite(tab.line) && tab.line > 0))
  );
}

function isValidLeaf(value: Record<string, unknown>): boolean {
  if (!Array.isArray(value.tabs) || value.tabs.length > 50 || !value.tabs.every(isValidTab)) return false;
  return typeof value.id === 'string' && (value.activeTabId === null || typeof value.activeTabId === 'string');
}

function isValidNode(value: unknown, depth: number): boolean {
  if (!value || typeof value !== 'object' || depth > MAX_DEPTH) return false;
  const node = value as Record<string, unknown>;
  if (node.type === 'leaf') return isValidLeaf(node);
  if (node.type === 'split') {
    return (
      typeof node.id === 'string' &&
      (node.dir === 'row' || node.dir === 'col') &&
      typeof node.ratio === 'number' &&
      Number.isFinite(node.ratio) &&
      isValidNode(node.a, depth + 1) &&
      isValidNode(node.b, depth + 1)
    );
  }
  return false;
}

/** Returns the next unused numeric suffix for layout node IDs (`pN` / `spN`). */
export function nextLayoutSeq(node: LayoutNode): number {
  let max = 1;
  const visit = (n: LayoutNode) => {
    const m = n.id.match(/(\d+)$/);
    if (m) max = Math.max(max, Number(m[1]));
    if (n.type === 'split') {
      visit(n.a);
      visit(n.b);
    }
  };
  visit(node);
  return max + 1;
}

function dedupeNodeIds(root: LayoutNode): LayoutNode {
  const seen = new Set<string>();
  let next = nextLayoutSeq(root);
  const visit = (n: LayoutNode): LayoutNode => {
    let id = n.id;
    if (!id || seen.has(id)) {
      const prefix = n.type === 'leaf' ? 'p' : 'sp';
      do {
        id = prefix + next++;
      } while (seen.has(id));
    }
    seen.add(id);
    if (n.type === 'leaf') return id === n.id ? n : { ...n, id };
    const a = visit(n.a);
    const b = visit(n.b);
    return id === n.id && a === n.a && b === n.b ? n : { ...n, id, a, b };
  };
  return visit(root);
}

/** Parses a stored layout, returning null when it is absent or malformed. */
export function parseWorkspaceLayout(raw: string): WorkspaceLayout | null {
  if (!raw.trim()) return null;
  let parsed: unknown;
  try {
    parsed = JSON.parse(raw);
  } catch {
    return null;
  }
  if (!parsed || typeof parsed !== 'object') return null;
  const state = parsed as Partial<WorkspaceLayout>;
  if (!isValidNode(state.layout, 0)) return null;
  const layout = dedupeNodeIds(state.layout as LayoutNode);
  const rawLeftTab = typeof state.leftTab === 'string' && state.leftTab ? state.leftTab : 'chats';
  // The old «Задачи» tab was renamed to «Кроны»; normalize persisted layouts.
  const leftTab = rawLeftTab === 'jobs' ? 'crons' : rawLeftTab;
  const leftWidth = typeof state.leftWidth === 'number' && state.leftWidth >= 160 && state.leftWidth <= 800 ? Math.round(state.leftWidth) : 245;
  return {
    version: 1,
    layout,
    activePaneId: typeof state.activePaneId === 'string' ? state.activePaneId : 'p1',
    leftOpen: typeof state.leftOpen === 'boolean' ? state.leftOpen : true,
    leftWidth,
    leftTab,
  };
}

/** Serializes the current workspace state for PUT /api/projects/:id/layout. */
export function serializeWorkspaceLayout(state: Omit<WorkspaceLayout, 'version'>): string {
  return JSON.stringify({ version: 1, ...state });
}
