import type { MessageNode, MessagePart, ToolCallLog } from './types';

export function appendTextPart(
  parts: readonly MessagePart[],
  partType: 'thinking' | 'text',
  delta: string,
): MessagePart[] {
  if (!delta) return [...parts];
  const last = parts[parts.length - 1];
  if (last && last.part_type === partType) {
    const next = [...parts];
    next[next.length - 1] = { ...last, text: last.text + delta };
    return next;
  }
  return [...parts, { part_type: partType, text: delta, tool_calls: [] }];
}

export function upsertToolPart(
  parts: readonly MessagePart[],
  call: ToolCallLog,
): MessagePart[] {
  const next = parts.map((part) =>
    part.part_type === 'tools' ? { ...part, tool_calls: [...part.tool_calls] } : part,
  );

  // Update an existing running call in place if it matches by call_id or tool name.
  for (let i = next.length - 1; i >= 0; i -= 1) {
    const part = next[i];
    if (part.part_type !== 'tools') continue;
    const matchIdx = part.tool_calls.findIndex(
      (existing) =>
        (call.call_id && existing.call_id === call.call_id) ||
        (!call.call_id && existing.tool === call.tool && existing.status === 'running'),
    );
    if (matchIdx >= 0) {
      const prev = part.tool_calls[matchIdx];
      part.tool_calls[matchIdx] = {
        ...prev,
        ...call,
        detail: call.detail || prev.detail,
        arguments: call.arguments ?? prev.arguments,
      };
      return next;
    }
  }

  const last = next[next.length - 1];
  if (last && last.part_type === 'tools') {
    last.tool_calls.push(call);
    return next;
  }
  next.push({ part_type: 'tools', text: '', tool_calls: [call] });
  return next;
}

/** Minimal structural view of a tool call for child grouping (avoids cycles). */
export interface ChildBearingLike {
  child?: { id?: string } | null;
}

export type ToolCallSegment<C extends ChildBearingLike = ChildBearingLike> =
  | { type: 'tool'; call: C }
  | { type: 'child-group'; calls: C[] };

/**
 * Groups consecutive child-bearing calls (child != null) into one
 * `child-group` segment so the timeline can render one inline subagent
 * widget per delegation instead of a normal tool row per call. Every other
 * call stays its own `tool` segment, preserving order.
 */
export function groupToolCalls<C extends ChildBearingLike>(
  calls: readonly C[] | null | undefined,
): ToolCallSegment<C>[] {
  const segments: ToolCallSegment<C>[] = [];
  for (const call of calls ?? []) {
    if (call?.child != null) {
      const last = segments[segments.length - 1];
      if (last?.type === 'child-group') last.calls.push(call);
      else segments.push({ type: 'child-group', calls: [call] });
    } else if (call) {
      segments.push({ type: 'tool', call });
    }
  }
  return segments;
}

/**
 * Resolves ordered turn parts for a persisted message. Messages saved before
 * `parts` existed fall back to `[thinking?, tools?, text?]`.
 */
export function resolveMessageParts(message: MessageNode): MessagePart[] {
  const saved = (message.parts || []).filter(
    (part) =>
      (part.part_type === 'tools' && (part.tool_calls?.length ?? 0) > 0) ||
      ((part.part_type === 'thinking' || part.part_type === 'text') && part.text.trim().length > 0),
  );
  if (saved.length > 0) {
    const hasTrailingCancelOrError =
      message.content.trim().length > 0 &&
      !saved.some((part) => part.part_type === 'text' && message.content.includes(part.text.trim()));
    if (hasTrailingCancelOrError) {
      return [...saved, { part_type: 'text', text: message.content, tool_calls: [] }];
    }
    return saved;
  }

  const fallback: MessagePart[] = [];
  if (message.thinking && message.thinking.trim()) {
    fallback.push({ part_type: 'thinking', text: message.thinking, tool_calls: [] });
  }
  if (message.tool_calls && message.tool_calls.length > 0) {
    fallback.push({ part_type: 'tools', text: '', tool_calls: message.tool_calls });
  }
  if (message.content && message.content.trim()) {
    fallback.push({ part_type: 'text', text: message.content, tool_calls: [] });
  }
  return fallback;
}
