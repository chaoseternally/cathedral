import assert from 'node:assert/strict';
import test from 'node:test';
import { emptyStream, hydratedStream, streamFromActiveTurn } from '../src/activeTurn.ts';
import type { MessageNode, StreamState } from '../src/types.ts';

function activeTurn(patch: Partial<MessageNode> = {}): MessageNode {
  return {
    id: 'msg_asst',
    session_id: 'ses_1',
    parent_id: 'msg_user',
    author: 'assistant',
    model: 'fake-default',
    thinking: 'thinking so far',
    content: 'partial answer',
    tool_calls: [{ call_id: 'call_1', tool: 'read', detail: 'a.txt', status: 'ok', output: 'done' }],
    parts: [
      { part_type: 'thinking', text: 'thinking so far', tool_calls: [] },
      { part_type: 'text', text: 'partial answer', tool_calls: [] },
    ],
    created_at: '2026-01-01T00:00:00Z',
    status: 'streaming',
    ...patch,
  };
}

function liveStream(patch: Partial<StreamState> = {}): StreamState {
  return {
    active: true,
    model: 'fake-default',
    thinking: '',
    content: 'stale local text',
    tools: [],
    parts: [],
    started_at: 1000,
    ...patch,
  };
}

test('streamFromActiveTurn rebuilds the live bubble from the persisted draft', () => {
  const stream = streamFromActiveTurn(activeTurn(), 5000);
  assert.equal(stream.active, true);
  assert.equal(stream.model, 'fake-default');
  assert.equal(stream.thinking, 'thinking so far');
  assert.equal(stream.content, 'partial answer');
  assert.equal(stream.tools.length, 1);
  assert.equal(stream.tools[0].call_id, 'call_1');
  assert.equal(stream.parts.length, 2);
  assert.equal(stream.started_at, 5000);
});

test('streamFromActiveTurn defaults absent collections to empty', () => {
  const stream = streamFromActiveTurn(activeTurn({ tool_calls: undefined, parts: undefined }), 1);
  assert.deepEqual(stream.tools, []);
  assert.deepEqual(stream.parts, []);
});

test('hydratedStream replaces a stale local stream with the active turn', () => {
  const stream = hydratedStream(liveStream(), activeTurn(), 2000);
  assert.equal(stream.active, true);
  // Wholesale replacement: no stale local text survives on top of the draft.
  assert.equal(stream.content, 'partial answer');
  assert.equal(stream.started_at, 2000);
});

test('hydratedStream clears a locally active stream when the turn settled', () => {
  const stream = hydratedStream(liveStream(), null);
  assert.equal(stream.active, false);
  assert.deepEqual(stream, emptyStream());
});

test('hydratedStream leaves an idle stream alone when no turn is active', () => {
  const idle = emptyStream();
  assert.equal(hydratedStream(idle, null), idle);
  assert.equal(hydratedStream(undefined, undefined).active, false);
});
