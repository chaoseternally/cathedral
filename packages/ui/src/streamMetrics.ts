import type { MessageNode, StreamState } from './types';

/**
 * Live TPS / TTFT for the streaming bubble. The daemon stamps an exact
 * per-step `ttft_ms` on deltas and persists exact `duration_ms` /
 * `output_tokens` on the finished message; while a step is still running the
 * provider has reported no token total yet, so the live rate divides a rough
 * text-length estimate (the same len/4 heuristic the daemon uses for the
 * fake provider) by the time since the first delta. The finished message
 * replaces the estimate with the reported totals.
 */

export interface LiveMetrics {
  /** Time to first token in ms; null until the first delta arrives. */
  ttftMs: number | null;
  /** Estimated tokens per second since the first delta; null below the evidence gate. */
  tps: number | null;
  /** Time since the turn was dispatched, for the waiting state. */
  elapsedMs: number;
}

/** Mirrors the daemon-side estimateTextTokens heuristic (len/4 + 1). */
export function estimateStreamTokens(text: string): number {
  return text ? Math.floor(text.length / 4) + 1 : 0;
}

const LIVE_MIN_GEN_MS = 1000;
const LIVE_MIN_TOKENS = 8;

export function liveStreamMetrics(
  stream: Pick<
    StreamState,
    'started_at' | 'first_token_at' | 'ttft_ms' | 'thinking' | 'content' | 'tool_args_chars'
  >,
  nowMs: number,
): LiveMetrics {
  const startedAt = stream.started_at || 0;
  const firstAt = stream.first_token_at || 0;
  const elapsedMs = startedAt ? Math.max(0, nowMs - startedAt) : 0;
  let ttftMs: number | null = null;
  if (stream.ttft_ms && stream.ttft_ms > 0) ttftMs = stream.ttft_ms;
  else if (firstAt && startedAt) ttftMs = Math.max(0, firstAt - startedAt);

  let tps: number | null = null;
  if (firstAt) {
    const genMs = nowMs - firstAt;
    const toolArgsChars = stream.tool_args_chars || 0;
    const tokens =
      estimateStreamTokens(stream.thinking || '') +
      estimateStreamTokens(stream.content || '') +
      (toolArgsChars > 0 ? Math.floor(toolArgsChars / 4) + 1 : 0);
    if (genMs >= LIVE_MIN_GEN_MS && tokens >= LIVE_MIN_TOKENS) {
      tps = (tokens * 1000) / genMs;
    }
  }
  return { ttftMs, tps, elapsedMs };
}

/** Whole-turn average over the full step duration, matching the daemon's persisted totals. */
export function messageTps(
  message: Pick<MessageNode, 'duration_ms' | 'output_tokens'>,
): number | null {
  const duration = message.duration_ms || 0;
  const tokens = message.output_tokens || 0;
  if (duration <= 0 || tokens <= 0) return null;
  return (tokens * 1000) / duration;
}

export function formatTps(tps: number): string {
  const value = tps < 10 ? tps.toFixed(1) : String(Math.round(tps));
  return `${value} tok/s`;
}
