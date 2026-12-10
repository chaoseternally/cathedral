import type { MessageNode, StreamState } from './types';

/** The idle stream state of a session with no running turn. */
export function emptyStream(): StreamState {
  return { active: false, model: '', thinking: '', content: '', tools: [], parts: [] };
}

/**
 * The live bubble for a detached turn the daemon still runs: rebuilt from
 * the persisted streaming draft (`GET .../messages` → `active_turn`), so a
 * reopened tab resumes with the thinking, text and tool calls checkpointed
 * so far and later WebSocket deltas append onto exactly this state.
 */
export function streamFromActiveTurn(message: MessageNode, startedAt = Date.now()): StreamState {
  return {
    active: true,
    model: message.model || '',
    thinking: message.thinking || '',
    content: message.content || '',
    tools: message.tool_calls ? [...message.tool_calls] : [],
    parts: message.parts ? [...message.parts] : [],
    started_at: startedAt,
  };
}

/**
 * Reconciles the local stream with the daemon's word on the turn: a live
 * `active_turn` replaces the local bubble wholesale (already-flushed deltas
 * are in the draft, buffered ones are dropped by the caller), while its
 * absence after a locally active stream means the turn settled while this
 * client was away and the finished reply is already in `messages`.
 */
export function hydratedStream(
  current: StreamState | undefined,
  activeTurn: MessageNode | null | undefined,
  startedAt?: number,
): StreamState {
  if (activeTurn) return streamFromActiveTurn(activeTurn, startedAt);
  if (current?.active) return emptyStream();
  return current ?? emptyStream();
}
