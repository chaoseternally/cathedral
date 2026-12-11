import type { ContextRefPayload, MessageNode } from './types';

/**
 * Pure helpers for the message tree returned by `GET /api/sessions/:id/branches`.
 *
 * Siblings are alternate messages under the same parent: edited user messages
 * sit next to the original under the previous reply (or the root), and
 * regenerated replies sit next to the previous reply under their user message.
 * `error` rows are display-only attachments of the head and live streaming
 * drafts are progress, not history — neither counts as a variant.
 */

export interface VariantPosition {
  /** 1-based position inside the sibling group. */
  index: number;
  total: number;
}

export function isVariantNode(message: MessageNode): boolean {
  return message.author !== 'error' && message.status !== 'streaming';
}

function timestampMs(message: MessageNode): number {
  const parsed = Date.parse(message.created_at);
  return Number.isFinite(parsed) ? parsed : 0;
}

/** Variant nodes in display order: `created_at`, stable for equal stamps. */
export function sortedVariantNodes(nodes: readonly MessageNode[]): MessageNode[] {
  return nodes
    .filter(isVariantNode)
    .map((node, order) => ({ node, order }))
    .sort((a, b) => timestampMs(a.node) - timestampMs(b.node) || a.order - b.order)
    .map((entry) => entry.node);
}

function siblingKey(message: MessageNode): string {
  return `${message.parent_id ?? ''}\0${message.author}`;
}

/**
 * Groups siblings by `parent_id`, kept separate per author so a user message
 * and an assistant reply that happen to share a parent (malformed rows) never
 * become variants of each other. Keys are `${parent_id}\0${author}`.
 */
export function groupSiblings(nodes: readonly MessageNode[]): Map<string, MessageNode[]> {
  const groups = new Map<string, MessageNode[]>();
  for (const node of sortedVariantNodes(nodes)) {
    const key = siblingKey(node);
    const group = groups.get(key);
    if (group) group.push(node);
    else groups.set(key, [node]);
  }
  return groups;
}

/** All variants of `messageId` in order, including itself; empty when unknown. */
export function siblingsOf(nodes: readonly MessageNode[], messageId: string): MessageNode[] {
  const target = nodes.find((node) => node.id === messageId);
  if (!target || !isVariantNode(target)) return [];
  return groupSiblings(nodes).get(siblingKey(target)) ?? [];
}

/** 1-based `index / total` of a message among its siblings, or null. */
export function variantPosition(nodes: readonly MessageNode[], messageId: string): VariantPosition | null {
  const siblings = siblingsOf(nodes, messageId);
  const offset = siblings.findIndex((node) => node.id === messageId);
  if (offset < 0) return null;
  return { index: offset + 1, total: siblings.length };
}

/**
 * The sibling `offset` steps away from `messageId` (no wrap-around), or null
 * when the target is outside the group.
 */
export function siblingByOffset(
  nodes: readonly MessageNode[],
  messageId: string,
  offset: number,
): MessageNode | null {
  const siblings = siblingsOf(nodes, messageId);
  const current = siblings.findIndex((node) => node.id === messageId);
  if (current < 0) return null;
  return siblings[current + offset] ?? null;
}

/** Root-to-target chain of variant nodes; unknown or cyclic links end the walk. */
export function chainTo(nodes: readonly MessageNode[], targetId: string): MessageNode[] {
  const byId = new Map(sortedVariantNodes(nodes).map((node) => [node.id, node]));
  const chain: MessageNode[] = [];
  const seen = new Set<string>();
  let current = byId.get(targetId);
  while (current && !seen.has(current.id)) {
    seen.add(current.id);
    chain.unshift(current);
    current = current.parent_id ? byId.get(current.parent_id) : undefined;
  }
  return chain;
}

export function isDescendantOrSelf(
  nodes: readonly MessageNode[],
  nodeId: string,
  ancestorId: string,
): boolean {
  return chainTo(nodes, nodeId).some((node) => node.id === ancestorId);
}

/**
 * The newest leaf of `siblingId`'s subtree: at every level the newest child
 * wins, mirroring "jump to the latest continuation of that variant".
 */
export function newestLeafHead(nodes: readonly MessageNode[], siblingId: string): string {
  const sorted = sortedVariantNodes(nodes);
  const byId = new Map(sorted.map((node) => [node.id, node]));
  if (!byId.has(siblingId)) return '';
  const childrenByParent = new Map<string, MessageNode[]>();
  for (const node of sorted) {
    const parent = node.parent_id ?? '';
    const children = childrenByParent.get(parent);
    if (children) children.push(node);
    else childrenByParent.set(parent, [node]);
  }
  const seen = new Set<string>();
  let current = siblingId;
  while (!seen.has(current)) {
    seen.add(current);
    const children = childrenByParent.get(current) ?? [];
    const next = children[children.length - 1];
    if (!next) return current;
    current = next.id;
  }
  return current;
}

/**
 * The head to switch to when activating `siblingId`: the last leaf visited
 * under that sibling when one is remembered (and still inside its subtree),
 * otherwise its newest leaf.
 */
export function resolveSiblingHead(
  nodes: readonly MessageNode[],
  siblingId: string,
  rememberedHeads?: Readonly<Record<string, string>>,
): string {
  const remembered = rememberedHeads?.[siblingId];
  if (remembered && isDescendantOrSelf(nodes, remembered, siblingId)) return remembered;
  return newestLeafHead(nodes, siblingId);
}

/**
 * Records `headId` as the last visited leaf of every ancestor on its chain,
 * so switching away and back to any sibling restores where the user left it.
 * Returns a new map; the input is not mutated.
 */
export function rememberHead(
  memory: Readonly<Record<string, string>>,
  nodes: readonly MessageNode[],
  headId: string,
): Record<string, string> {
  if (!headId) return { ...memory };
  const next = { ...memory };
  for (const node of chainTo(nodes, headId)) next[node.id] = headId;
  return next;
}

/**
 * The payload an Edit & Resend of `message` replays: its attachment ids, the
 * names of its snapshotted skills and its snapshotted `@` references, so the
 * resent turn carries exactly what the original turn carried.
 */
export function editResendPayload(message: MessageNode): {
  attachmentIds: string[];
  skills: string[];
  references: ContextRefPayload[];
} {
  return {
    attachmentIds: (message.attachments ?? []).map((attachment) => attachment.id),
    skills: (message.context?.skills ?? []).map((skill) => skill.name),
    references: (message.context?.references ?? []).map((reference) => ({
      kind: reference.reference_kind,
      target: reference.target,
    })),
  };
}
