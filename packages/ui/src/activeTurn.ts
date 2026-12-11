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
export function streamFromActiveTurn(
  message: MessageNode,
  startedAt = Date.now(),
  previous?: StreamState,
): StreamState {
  return {
    active: true,
    model: message.model || previous?.model || '',
    thinking: message.thinking || '',
    content: message.content || '',
    tools: message.tool_calls ? [...message.tool_calls] : [],
    parts: message.parts ? [...message.parts] : [],
    started_at: startedAt,
    first_token_at: previous?.first_token_at,
    ttft_ms: previous?.ttft_ms,
    tool_args_chars: previous?.tool_args_chars,
  };
}

/**
 * Reconciles the local stream with the daemon's word on the turn: a live
 * `active_turn` replaces the local bubble unless the local stream is already
 * strictly ahead of the HTTP snapshot (in-flight WS deltas arrived while
 * `GET .../messages` was resolving). When `activeTurn` is absent, a freshly
 * started optimistic bubble (POST still in flight, <2s old, no deltas yet)
 * is preserved; otherwise the stream clears because the turn settled.
 */
export function hydratedStream(
  current: StreamState | undefined,
  activeTurn: MessageNode | null | undefined,
  startedAt?: number,
): StreamState {
  if (activeTurn) {
    const snap = streamFromActiveTurn(activeTurn, startedAt, current);
    if (
      current?.active &&
      current.content.length > snap.content.length &&
      current.content.startsWith(snap.content) &&
      current.thinking.length >= snap.thinking.length &&
      (current.tools?.length ?? 0) >= (snap.tools?.length ?? 0)
    ) {
      return current;
    }
    return snap;
  }
  if (current?.active) {
    const isFreshOptimistic =
      !current.content &&
      !current.thinking &&
      (current.tools?.length ?? 0) === 0 &&
      !current.first_token_at &&
      typeof current.started_at === 'number' &&
      Date.now() - current.started_at < 2500;
    if (isFreshOptimistic) return current;
    return emptyStream();
  }
  return current ?? emptyStream();
}
