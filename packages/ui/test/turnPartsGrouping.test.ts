import assert from 'node:assert/strict';
import test from 'node:test';
import { groupToolCalls } from '../src/turnParts.ts';
import type { ToolCallLog } from '../src/types.ts';

function call(callId: string, child?: ToolCallLog['child']): ToolCallLog {
  return { call_id: callId, tool: 'agent', detail: callId, status: 'ok', child };
}

function childOf(id: string) {
  return {
    id,
    parent_session_id: 'ses_root',
    call_id: 'call_' + id,
    title: id,
    agent: 'explore',
    prompt: 'look',
    status: 'completed' as const,
    text: '',
    thinking: '',
    tools: [],
    used_tokens: 0,
    context_size: 0,
    started_at: '',
    ended_at: '',
  };
}

function shape(segments: ReturnType<typeof groupToolCalls<ToolCallLog>>): string[] {
  return segments.map((segment) =>
    segment.type === 'tool'
      ? `tool:${segment.call.call_id}`
      : `child-group:${segment.calls.map((c) => c.call_id).join(',')}`,
  );
}

test('groups consecutive child-bearing calls into one child-group', () => {
  const segments = groupToolCalls<ToolCallLog>([
    call('c1'),
    call('c2', childOf('ses_a')),
    call('c3', childOf('ses_b')),
    call('c4'),
  ]);
  assert.deepEqual(shape(segments), ['tool:c1', 'child-group:c2,c3', 'tool:c4']);
});

test('non-consecutive child calls form separate groups at their positions', () => {
  const segments = groupToolCalls<ToolCallLog>([
    call('c1', childOf('ses_a')),
    call('c2'),
    call('c3', childOf('ses_b')),
  ]);
  assert.deepEqual(shape(segments), ['child-group:c1', 'tool:c2', 'child-group:c3']);
});

test('no-child calls pass through as individual tool segments', () => {
  const segments = groupToolCalls<ToolCallLog>([call('c1'), call('c2'), call('c3')]);
  assert.deepEqual(shape(segments), ['tool:c1', 'tool:c2', 'tool:c3']);
});

test('child=null and missing child are treated as normal tool calls', () => {
  const segments = groupToolCalls<ToolCallLog>([
    call('c1', null),
    call('c2', undefined),
    call('c3', childOf('ses_a')),
    call('c4', null),
  ]);
  assert.deepEqual(shape(segments), ['tool:c1', 'tool:c2', 'child-group:c3', 'tool:c4']);
});

test('empty and nullish inputs produce no segments', () => {
  assert.deepEqual(groupToolCalls<ToolCallLog>([]), []);
  assert.deepEqual(groupToolCalls<ToolCallLog>(null), []);
  assert.deepEqual(groupToolCalls<ToolCallLog>(undefined), []);
});
