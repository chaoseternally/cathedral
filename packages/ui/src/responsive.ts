// Layout breakpoints and helpers shared by the shell, split panes and tests.
import { collectLeaves, findLeaf, type LeafNode, type LayoutNode } from './layout.ts';

/** Below this viewport width the sidebar floats over the workspace instead of
 * taking a grid column, so the main pane never gets squeezed to ~100px. */
export const SIDEBAR_OVERLAY_MAX_WIDTH = 720;

/** Minimum usable width/height for one side of a split. Once both sides can
 * no longer reach it, the split collapses to the active pane plus a switcher. */
export const MIN_SPLIT_PANE_WIDTH = 240;
export const MIN_SPLIT_PANE_HEIGHT = 220;

export function shouldCompactSplit(
  dir: 'row' | 'col',
  width: number,
  height: number,
): boolean {
  if (!Number.isFinite(width) || !Number.isFinite(height)) return false;
  if (dir === 'row') return width > 0 && width < MIN_SPLIT_PANE_WIDTH * 2;
  return height > 0 && height < MIN_SPLIT_PANE_HEIGHT * 2;
}

/**
 * Picks the leaf a compact split should show: the one holding the active pane
 * when it belongs to this subtree, otherwise the first leaf. The layout tree is
 * never mutated, so widening the viewport restores every pane and its ratio.
 */
export function pickCompactLeaf(node: LayoutNode, activePaneId: string): LeafNode | null {
  if (node.type === 'leaf') return node;
  const active = activePaneId ? findLeaf(node, activePaneId) : null;
  return active ?? collectLeaves(node)[0] ?? null;
}
