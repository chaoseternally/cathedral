import assert from 'node:assert/strict';
import test from 'node:test';
import { estimateStreamTokens, formatTps, liveStreamMetrics, messageTps } from '../src/streamMetrics.ts';
import type { StreamState } from '../src/types.ts';

function stream(patch: Partial<StreamState>): StreamState {
  return {
    active: true,
    model: 'test',
    thinking: '',
    content: '',
    started_at: 1000,
    ...patch,
  };
}

test('estimateStreamTokens mirrors the daemon len/4 heuristic', () => {
  assert.equal(estimateStreamTokens(''), 0);
  assert.equal(estimateStreamTokens('abcd'), 2);
  assert.equal(estimateStreamTokens('a'.repeat(400)), 101);
});

test('live metrics stay empty before the first token and count waiting time', () => {
  const metrics = liveStreamMetrics(stream({}), 2500);
  assert.equal(metrics.ttftMs, null);
  assert.equal(metrics.tps, null);
  assert.equal(metrics.elapsedMs, 1500);
});

test('live TTFT prefers the daemon stamp and falls back to first-delta time', () => {
  const stamped = liveStreamMetrics(stream({ first_token_at: 9000, ttft_ms: 320 }), 9500);
  assert.equal(stamped.ttftMs, 320);
  const unstamped = liveStreamMetrics(stream({ first_token_at: 1900 }), 2000);
  assert.equal(unstamped.ttftMs, 900);
});

test('live TPS needs evidence: 1s of generation and a minimum token estimate', () => {
  const early = liveStreamMetrics(stream({ first_token_at: 2000, content: 'a'.repeat(400) }), 2500);
  assert.equal(early.tps, null);
  const tiny = liveStreamMetrics(stream({ first_token_at: 2000, content: 'abcd' }), 9000);
  assert.equal(tiny.tps, null);
  const ready = liveStreamMetrics(stream({ first_token_at: 2000, content: 'a'.repeat(400) }), 4000);
  assert.ok(ready.tps !== null && Math.abs(ready.tps - 50.5) < 0.01);
});

test('live TPS counts tool-call argument characters', () => {
  const callOnly = liveStreamMetrics(stream({ first_token_at: 2000, tool_args_chars: 400 }), 4000);
  assert.ok(callOnly.tps !== null && Math.abs(callOnly.tps - 50.5) < 0.01);
  const mixed = liveStreamMetrics(
    stream({ first_token_at: 2000, thinking: 'a'.repeat(200), content: 'b'.repeat(200), tool_args_chars: 400 }),
    4000,
  );
  assert.ok(mixed.tps !== null && Math.abs(mixed.tps - (51 + 51 + 101) / 2) < 0.01);
});

test('messageTps divides reported tokens by the full persisted duration', () => {
  assert.equal(messageTps({ duration_ms: 2000, output_tokens: 100 }), 50);
  assert.equal(messageTps({ duration_ms: 0, output_tokens: 100 }), null);
  assert.equal(messageTps({ duration_ms: 2000, output_tokens: 0 }), null);
  assert.equal(messageTps({}), null);
});

test('formatTps keeps one decimal below 10 and rounds above', () => {
  assert.equal(formatTps(4.26), '4.3 tok/s');
  assert.equal(formatTps(42.6), '43 tok/s');
});
