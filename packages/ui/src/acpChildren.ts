import type { AcpChildSnapshot, ToolCallLog } from './types';

/**
 * Minimal structural view of a message for child collection. The real
 * `MessageNode` satisfies it (its tool calls are mutable arrays where this
 * type asks for readonly ones); keeping the collector structural also lets
 * tests feed plain fixtures without building whole messages.
 */
export interface MessageLike {
  tool_calls?: readonly ToolCallLog[] | null;
  parts?: readonly { tool_calls?: readonly ToolCallLog[] | null }[] | null;
}

const TERMINAL_CHILD_STATUSES = new Set(['completed', 'failed', 'cancelled', 'interrupted']);

/** Whether a child snapshot is terminal (ended) rather than still running. */
export function acpChildIsEnded(child: AcpChildSnapshot | null | undefined): boolean {
  return Boolean(child) && TERMINAL_CHILD_STATUSES.has(child!.status);
}

/**
 * Collects the ACP child snapshots visible in one session: the ones
 * persisted on parent tool calls inside `messages` (top-level `tool_calls`
 * and inside `parts`, scanned in message order so a later occurrence of the
 * same child — a fresher checkpoint — wins) overlaid with the live-only
 * snapshots, which are fresher still and win on the same id.
 *
 * Result is sorted by `started_at` ascending (ISO strings compare
 * lexicographically); children without a start time sort last, and ties
 * keep collection order (the sort is stable).
 */
export function collectAcpChildren(
  messages: readonly MessageLike[],
  live: readonly AcpChildSnapshot[],
): AcpChildSnapshot[] {
  const byId = new Map<string, AcpChildSnapshot>();

  const add = (call: ToolCallLog | null | undefined): void => {
    const child = call?.child;
    if (child && child.id) byId.set(child.id, child);
  };

  for (const message of messages ?? []) {
    for (const call of message?.tool_calls ?? []) add(call);
    for (const part of message?.parts ?? []) {
      for (const call of part?.tool_calls ?? []) add(call);
    }
  }
  for (const child of live ?? []) {
    if (child && child.id) byId.set(child.id, child);
  }

  return [...byId.values()].sort((a, b) => {
    const aStart = a.started_at || '';
    const bStart = b.started_at || '';
    if (aStart && bStart) return aStart < bStart ? -1 : aStart > bStart ? 1 : 0;
    if (aStart) return -1;
    if (bStart) return 1;
    return 0;
  });
}
