import assert from 'node:assert/strict';
import test from 'node:test';
import {
  DEFAULT_VISIBLE_TURNS,
  EXPAND_CHUNK_TURNS,
  clampVisibleCount,
  expandVisibleCount,
  findTurnIndexByMessageId,
  sliceTailWindow,
  splitMessagesIntoTurns,
  splitTimelineIntoTurns,
  summarizeTurns,
  turnPreview,
  visibleCountToRevealTurn,
} from '../src/chatWindow.ts';
import { buildChatTimeline } from '../src/chatTimeline.ts';
import type { MessageNode } from '../src/types.ts';

function msg(
  id: string,
  author: 'user' | 'assistant' | 'error',
  content = id,
  extra: Partial<MessageNode> = {},
): MessageNode {
  return {
    id,
    session_id: 'ses_1',
    parent_id: '',
    author,
    model: author === 'user' ? '' : 'test-model',
    content,
    created_at: '2026-12-07T13:20:00Z',
    ...extra,
  };
}

function branch(turnCount: number): MessageNode[] {
  const messages: MessageNode[] = [];
  for (let i = 1; i <= turnCount; i += 1) {
    messages.push(msg(`u${i}`, 'user', `question ${i}`));
    messages.push(msg(`a${i}`, 'assistant', `answer ${i}`));
  }
  return messages;
}

test('splitMessagesIntoTurns opens a new turn at each user message', () => {
  const turns = splitMessagesIntoTurns(branch(3));
  assert.deepEqual(
    turns.map((t) => t.map((m) => m.id)),
    [['u1', 'a1'], ['u2', 'a2'], ['u3', 'a3']],
  );
  // A leading assistant row still forms its own (userless) turn.
  const withLead = splitMessagesIntoTurns([msg('a0', 'assistant'), msg('u1', 'user'), msg('a1', 'assistant')]);
  assert.deepEqual(withLead.map((t) => t.map((m) => m.id)), [['a0'], ['u1', 'a1']]);
  assert.deepEqual(splitMessagesIntoTurns([]), []);
});

test('splitTimelineIntoTurns keeps interleaved approvals inside their turn', () => {
  const messages = branch(2).map((m, i) => ({
    ...m,
    created_at: `2026-12-07T13:20:${String(i * 10).padStart(2, '0')}Z`,
  }));
  const { items } = buildChatTimeline(messages, [
    {
      id: 'apr1',
      session_id: 'ses_1',
      tool: 'shell',
      effect: 'shell',
      detail: 'ls',
      created_at: '2026-12-07T13:20:15Z',
      phase: 'pending',
    },
  ]);
  const turns = splitTimelineIntoTurns(items);
  assert.equal(turns.length, 2);
  assert.equal(turns[0].userMessage?.id, 'u1');
  assert.deepEqual(turns[0].messages.map((m) => m.id), ['u1', 'a1']);
  assert.ok(turns[0].items.some((i) => i.key === 'apr:apr1'));
});

test('tail window mounts only the last N turns and reports the hidden rest', () => {
  const turns = splitMessagesIntoTurns(branch(20));
  const { visible, hiddenCount, startIndex } = sliceTailWindow(turns, DEFAULT_VISIBLE_TURNS);
  assert.equal(visible.length, 6);
  assert.equal(hiddenCount, 14);
  assert.equal(startIndex, 14);
  assert.equal(visible[0][0].id, 'u15');
  assert.equal(visible[visible.length - 1][0].id, 'u20');

  // The initial window never exceeds the branch, and a 0/NaN count falls back.
  assert.equal(sliceTailWindow(turns, 99).hiddenCount, 0);
  assert.equal(sliceTailWindow(turns, 0).visible.length, 6);
  assert.deepEqual(sliceTailWindow([], 6), { visible: [], hiddenCount: 0, startIndex: 0 });
});

test('expanding grows by one chunk and clamps at the branch head', () => {
  assert.equal(expandVisibleCount(6, 20), 6 + EXPAND_CHUNK_TURNS);
  assert.equal(expandVisibleCount(18, 20), 20);
  assert.equal(expandVisibleCount(20, 20), 20);
  assert.equal(clampVisibleCount(Number.NaN, 3), 3);
});

test('revealing a turn sizes the window from the initial size in chunk steps', () => {
  // Already inside the tail: keep the initial window.
  assert.equal(visibleCountToRevealTurn(19, 20), 6);
  assert.equal(visibleCountToRevealTurn(14, 20), 6);
  // One turn before the tail needs exactly one extra chunk.
  assert.equal(visibleCountToRevealTurn(13, 20), 12);
  // The first turn reveals everything, growing in steps of 6 (6 -> 12 -> 18 -> 20 clamped).
  assert.equal(visibleCountToRevealTurn(0, 20), 20);
  assert.equal(visibleCountToRevealTurn(0, 13), 13);
  // Out-of-range indices clamp instead of producing nonsense windows.
  assert.equal(visibleCountToRevealTurn(999, 20), 6);
  assert.equal(visibleCountToRevealTurn(-5, 20), 20);
  assert.equal(visibleCountToRevealTurn(0, 0), 0);
});

test('findTurnIndexByMessageId locates user and reply messages', () => {
  const turns = splitTimelineIntoTurns(buildChatTimeline(branch(3), []).items);
  assert.equal(findTurnIndexByMessageId(turns, 'u2'), 1);
  assert.equal(findTurnIndexByMessageId(turns, 'a3'), 2);
  assert.equal(findTurnIndexByMessageId(turns, 'missing'), -1);
});

test('summaries carry one entry per user turn with preview, time and status', () => {
  const messages = [
    msg('u1', 'user', '  hello\n   world  '),
    msg('a1', 'assistant', 'ok'),
    msg('u2', 'user', 'second question'),
    msg('a2', 'assistant', '', { status: 'error' }),
    msg('u3', 'user', 'third'),
    msg('a3', 'assistant', '', { status: 'interrupted' }),
    msg('u4', 'user', 'fourth'),
  ];
  const turns = splitTimelineIntoTurns(buildChatTimeline(messages, []).items);
  const summaries = summarizeTurns(turns);
  assert.deepEqual(summaries.map((s) => s.messageId), ['u1', 'u2', 'u3', 'u4']);
  assert.deepEqual(summaries.map((s) => s.turnIndex), [0, 1, 2, 3]);
  assert.equal(summaries[0].preview, 'hello world');
  assert.equal(summaries[0].status, null);
  assert.equal(summaries[0].statusLabel, null);
  assert.equal(summaries[1].status, 'error');
  assert.equal(summaries[1].statusLabel, 'ошибка');
  assert.equal(summaries[2].status, 'interrupted');
  assert.equal(summaries[2].statusLabel, 'прервано');
  assert.ok(summaries[0].timeLabel.length > 0);
});

test('an error-authored reply also marks its turn as failed', () => {
  const turns = splitTimelineIntoTurns(
    buildChatTimeline([msg('u1', 'user'), msg('e1', 'error', 'boom')], []).items,
  );
  assert.equal(summarizeTurns(turns)[0].status, 'error');
});

test('preview collapses whitespace and truncates with an ellipsis', () => {
  assert.equal(turnPreview('a  b\n c'), 'a b c');
  const long = 'x'.repeat(200);
  const preview = turnPreview(long);
  assert.equal(preview.length, 80);
  assert.ok(preview.endsWith('…'));
  assert.equal(turnPreview('', 10), '');
});
