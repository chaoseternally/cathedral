import assert from 'node:assert/strict';
import test from 'node:test';
import type { ApprovalEntry } from '../src/approvals.ts';
import {
  buildChatTimeline,
  insertMessageByParent,
  isApprovalLiveInFeed,
} from '../src/chatTimeline.ts';
import type { MessageNode } from '../src/types.ts';

function msg(id: string, author: 'user' | 'assistant', created_at: string): MessageNode {
  return {
    id,
    session_id: 'ses_1',
    parent_id: '',
    author,
    model: author === 'assistant' ? 'test-model' : '',
    content: id,
    created_at,
  };
}

function apr(id: string, phase: ApprovalEntry['phase'], created_at: string): ApprovalEntry {
  return {
    id,
    session_id: 'ses_1',
    tool: 'shell',
    effect: 'shell',
    detail: 'ls',
    created_at,
    phase,
  };
}

test('settled approvals do not pile up in the chat feed', () => {
  assert.equal(isApprovalLiveInFeed(apr('a1', 'pending', '2026-12-07T13:20:00Z')), true);
  assert.equal(isApprovalLiveInFeed(apr('a2', 'submitting', '2026-12-07T13:20:01Z')), true);
  assert.equal(isApprovalLiveInFeed(apr('a3', 'approved', '2026-12-07T13:20:02Z')), true);
  assert.equal(isApprovalLiveInFeed(apr('a4', 'executing', '2026-12-07T13:20:03Z')), true);
  assert.equal(isApprovalLiveInFeed(apr('a5', 'completed', '2026-12-07T13:20:04Z')), false);
  assert.equal(isApprovalLiveInFeed(apr('a6', 'denied', '2026-12-07T13:20:05Z')), false);
  assert.equal(isApprovalLiveInFeed(apr('a7', 'expired', '2026-12-07T13:20:06Z')), false);
  assert.equal(isApprovalLiveInFeed(apr('a8', 'cancelled', '2026-12-07T13:20:07Z')), false);
  assert.equal(isApprovalLiveInFeed(apr('a9', 'failed', '2026-12-07T13:20:08Z')), false);
});

test('insertMessageByParent keeps a steered-away reply above the steering bubble', () => {
  const user: MessageNode = { ...msg('u1', 'user', '2026-12-07T13:20:00Z') };
  const steer: MessageNode = {
    ...msg('tmp_1', 'user', '2026-12-07T13:20:05Z'),
    content: 'steer now',
  };
  const interrupted: MessageNode = {
    ...msg('a1', 'assistant', '2026-12-07T13:20:09Z'),
    parent_id: 'u1',
    thinking: 'partial thought',
  };

  const next = insertMessageByParent([user, steer], interrupted);
  assert.deepEqual(
    next.map((m) => m.id),
    ['u1', 'a1', 'tmp_1'],
  );

  // A normal reply whose parent is the last message still lands at the end.
  const appended = insertMessageByParent([user], { ...interrupted, parent_id: 'u1' });
  assert.deepEqual(
    appended.map((m) => m.id),
    ['u1', 'a1'],
  );

  // An unknown parent never reorders the feed.
  const unknown = insertMessageByParent([user, steer], { ...interrupted, parent_id: 'missing' });
  assert.deepEqual(
    unknown.map((m) => m.id),
    ['u1', 'tmp_1', 'a1'],
  );
});

test('buildChatTimeline interleaves live approvals chronologically and keeps newer ones trailing', () => {
  const messages = [
    msg('m1', 'user', '2026-12-07T13:20:00Z'),
    msg('m2', 'assistant', '2026-12-07T13:20:30Z'),
    msg('m3', 'user', '2026-12-07T13:21:00Z'),
  ];
  const approvals = [
    apr('old_done', 'completed', '2026-12-07T13:20:10Z'),
    apr('mid_live', 'executing', '2026-12-07T13:20:45Z'),
    apr('new_live', 'pending', '2026-12-07T13:21:10Z'),
  ];

  const { items, trailingApprovals } = buildChatTimeline(messages, approvals);
  assert.deepEqual(
    items.map((i) => i.key),
    ['m1', 'm2', 'apr:mid_live', 'm3'],
  );
  assert.deepEqual(
    trailingApprovals.map((a) => a.id),
    ['new_live'],
  );
});
