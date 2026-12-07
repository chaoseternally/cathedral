import assert from 'node:assert/strict';
import test from 'node:test';
import { appendTextPart, resolveMessageParts, upsertToolPart } from '../src/turnParts.ts';
import type { MessageNode, MessagePart } from '../src/types.ts';

test('live stream interleaves thinking, tools, and text in chronological order', () => {
  let parts: MessagePart[] = [];
  parts = appendTextPart(parts, 'thinking', 'First thought');
  parts = appendTextPart(parts, 'thinking', ' continued');
  parts = upsertToolPart(parts, { call_id: 'c1', tool: 'read', detail: 'a.fl', status: 'running' });
  parts = upsertToolPart(parts, { call_id: 'c1', tool: 'read', detail: 'a.fl', status: 'ok', output: 'ok' });
  parts = appendTextPart(parts, 'thinking', 'Second thought');
  parts = appendTextPart(parts, 'text', 'Intermediate note');
  parts = upsertToolPart(parts, { call_id: 'c2', tool: 'edit', detail: 'a.fl', status: 'ok', output: 'edited' });
  parts = appendTextPart(parts, 'text', 'Final answer');

  assert.deepEqual(
    parts.map((p) => p.part_type),
    ['thinking', 'tools', 'thinking', 'text', 'tools', 'text'],
  );
  assert.equal(parts[0].text, 'First thought continued');
  assert.equal(parts[1].tool_calls.length, 1);
  assert.equal(parts[1].tool_calls[0].status, 'ok');
  assert.equal(parts[2].text, 'Second thought');
  assert.equal(parts[3].text, 'Intermediate note');
  assert.equal(parts[4].tool_calls[0].call_id, 'c2');
  assert.equal(parts[5].text, 'Final answer');
});

test('resolveMessageParts falls back to thinking -> tools -> text for legacy messages', () => {
  const legacy: MessageNode = {
    id: 'm1',
    session_id: 's1',
    parent_id: '',
    author: 'assistant',
    model: 'test',
    thinking: 'Legacy thought',
    content: 'Legacy reply',
    tool_calls: [{ call_id: 'c1', tool: 'read', detail: 'x', status: 'ok' }],
    created_at: '2026-12-07T00:00:00Z',
  };
  const resolved = resolveMessageParts(legacy);
  assert.deepEqual(
    resolved.map((p) => p.part_type),
    ['thinking', 'tools', 'text'],
  );
});

test('resolveMessageParts preserves saved parts and appends cancellation notice if missing', () => {
  const cancelled: MessageNode = {
    id: 'm2',
    session_id: 's1',
    parent_id: '',
    author: 'assistant',
    model: 'test',
    thinking: 'Step 1 thought',
    content: '[остановлено пользователем]',
    tool_calls: [{ call_id: 'c1', tool: 'shell', detail: 'ls', status: 'ok' }],
    parts: [
      { part_type: 'thinking', text: 'Step 1 thought', tool_calls: [] },
      { part_type: 'tools', text: '', tool_calls: [{ call_id: 'c1', tool: 'shell', detail: 'ls', status: 'ok' }] },
    ],
    created_at: '2026-12-07T00:00:00Z',
  };
  const resolved = resolveMessageParts(cancelled);
  assert.deepEqual(
    resolved.map((p) => p.part_type),
    ['thinking', 'tools', 'text'],
  );
  assert.equal(resolved[2].text, '[остановлено пользователем]');
});
