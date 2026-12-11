import assert from 'node:assert/strict';
import test from 'node:test';
import { acpChildIsEnded, collectAcpChildren, type MessageLike } from '../src/acpChildren.ts';
import type { AcpChildSnapshot, MessageNode, ToolCallLog } from '../src/types.ts';

function makeChild(overrides: Partial<AcpChildSnapshot> = {}): AcpChildSnapshot {
  return {
    id: 'ses_child',
    parent_session_id: 'ses_root',
    call_id: 'call_1',
    title: 'scout',
    agent: 'explore',
    prompt: 'look around',
    status: 'completed',
    text: 'finding',
    thinking: '',
    tools: [],
    used_tokens: 0,
    context_size: 0,
    started_at: '2026-12-11T10:00:00Z',
    ended_at: '2026-12-11T10:01:00Z',
    ...overrides,
  };
}

function callWith(child?: AcpChildSnapshot | null): ToolCallLog {
  return { call_id: 'call_1', tool: 'agent', detail: 'scout', status: 'ok', output: 'finding', child };
}

function message(overrides: Partial<MessageNode> = {}): MessageNode {
  return {
    id: 'm1',
    session_id: 's1',
    parent_id: '',
    author: 'assistant',
    model: 'test',
    content: '',
    created_at: '2026-12-11T10:00:00Z',
    ...overrides,
  };
}

test('collects a child from top-level tool_calls', () => {
  const children = collectAcpChildren([message({ tool_calls: [callWith(makeChild())] })], []);
  assert.equal(children.length, 1);
  assert.equal(children[0].id, 'ses_child');
  assert.equal(children[0].text, 'finding');
});

test('collects a child from parts tool_calls', () => {
  const children = collectAcpChildren(
    [
      message({
        parts: [{ part_type: 'tools', text: '', tool_calls: [callWith(makeChild({ id: 'ses_part' }))] }],
      }),
    ],
    [],
  );
  assert.equal(children.length, 1);
  assert.equal(children[0].id, 'ses_part');
});

test('later message occurrence wins for the same child id', () => {
  const stale = makeChild({ text: 'stale', status: 'running', ended_at: '' });
  const fresh = makeChild({ text: 'fresh', status: 'completed' });
  const children = collectAcpChildren(
    [message({ id: 'm1', tool_calls: [callWith(stale)] }), message({ id: 'm2', tool_calls: [callWith(fresh)] })],
    [],
  );
  assert.equal(children.length, 1);
  assert.equal(children[0].text, 'fresh');
  assert.equal(children[0].status, 'completed');
});

test('live overlay wins over the persisted snapshot', () => {
  const persisted = makeChild({ text: 'persisted snapshot' });
  const live = makeChild({ text: 'live snapshot', status: 'running', ended_at: '' });
  const children = collectAcpChildren([message({ tool_calls: [callWith(persisted)] })], [live]);
  assert.equal(children.length, 1);
  assert.equal(children[0].text, 'live snapshot');
  assert.equal(children[0].status, 'running');
});

test('live-only children are included', () => {
  const children = collectAcpChildren([], [makeChild({ id: 'ses_live' })]);
  assert.equal(children.length, 1);
  assert.equal(children[0].id, 'ses_live');
});

test('sorts by started_at ascending with empty start last', () => {
  const late = makeChild({ id: 'ses_late', started_at: '2026-12-11T12:00:00Z' });
  const early = makeChild({ id: 'ses_early', started_at: '2026-12-11T09:00:00Z' });
  const undated = makeChild({ id: 'ses_undated', started_at: '' });
  const children = collectAcpChildren(
    [message({ tool_calls: [callWith(late), callWith(undated), callWith(early)] })],
    [],
  );
  assert.deepEqual(
    children.map((child) => child.id),
    ['ses_early', 'ses_late', 'ses_undated'],
  );
});

test('ignores entries without a child (or without a child id)', () => {
  const messages: MessageLike[] = [
    message({ tool_calls: [callWith(undefined), callWith(null), callWith(makeChild({ id: '' }))] }),
    message({ parts: [{ part_type: 'tools', text: '', tool_calls: [{ call_id: 'c2', tool: 'read', detail: 'x', status: 'ok' }] }] }),
  ];
  assert.deepEqual(collectAcpChildren(messages, []), []);
});

test('empty inputs collect nothing', () => {
  assert.deepEqual(collectAcpChildren([], []), []);
  assert.deepEqual(collectAcpChildren([message()], []), []);
});

test('acpChildIsEnded distinguishes running from terminal statuses', () => {
  assert.equal(acpChildIsEnded(makeChild({ status: 'running' })), false);
  assert.equal(acpChildIsEnded(makeChild({ status: 'completed' })), true);
  assert.equal(acpChildIsEnded(makeChild({ status: 'interrupted' })), true);
  assert.equal(acpChildIsEnded(null), false);
  assert.equal(acpChildIsEnded(undefined), false);
});
