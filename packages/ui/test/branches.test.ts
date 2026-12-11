import assert from 'node:assert/strict';
import test from 'node:test';
import {
  chainTo,
  editResendPayload,
  groupSiblings,
  isDescendantOrSelf,
  newestLeafHead,
  rememberHead,
  resolveSiblingHead,
  siblingByOffset,
  siblingsOf,
  variantPosition,
} from '../src/branches.ts';
import type { MessageNode } from '../src/types.ts';

let seq = 0;
function msg(
  id: string,
  parentId: string,
  author: string,
  extra: Partial<MessageNode> = {},
): MessageNode {
  seq += 1;
  return {
    id,
    session_id: 'ses_1',
    parent_id: parentId,
    author,
    model: author === 'assistant' ? 'test-model' : '',
    content: id,
    created_at: `2026-12-07T13:20:${String(seq).padStart(2, '0')}Z`,
    ...extra,
  };
}

/**
 * Tree: u1 -> a1 -> u2 -> a2a
 *                \-> u2' (edited) -> a2b
 *       u1 -> a1' (regenerated) -> u3
 *       plus an error row on the head and a streaming draft.
 */
function tree(): MessageNode[] {
  seq = 0;
  return [
    msg('u1', '', 'user'),
    msg('a1', 'u1', 'assistant'),
    msg('a1b', 'u1', 'assistant'),
    msg('u2', 'a1', 'user'),
    msg('u2e', 'a1', 'user'),
    msg('a2a', 'u2', 'assistant'),
    msg('a2b', 'u2e', 'assistant'),
    msg('u3', 'a1b', 'user'),
    msg('a3', 'u3', 'assistant'),
    msg('err1', 'a3', 'error'),
    msg('draft', 'a3', 'assistant', { status: 'streaming' }),
  ];
}

test('siblings group by parent separately for user and assistant rows, ignoring error/streaming', () => {
  const nodes = tree();
  const groups = groupSiblings(nodes);
  assert.deepEqual(
    groups.get('u1\0assistant')?.map((n) => n.id),
    ['a1', 'a1b'],
  );
  assert.deepEqual(
    groups.get('a1\0user')?.map((n) => n.id),
    ['u2', 'u2e'],
  );
  // The error row and the streaming draft never become variants of a3's group.
  assert.deepEqual(siblingsOf(nodes, 'a3').map((n) => n.id), ['a3']);
  assert.deepEqual(siblingsOf(nodes, 'err1'), []);
  assert.deepEqual(siblingsOf(nodes, 'draft'), []);
  assert.deepEqual(siblingsOf(nodes, 'ghost'), []);
});

test('variantPosition is 1-based inside the sibling group', () => {
  const nodes = tree();
  assert.deepEqual(variantPosition(nodes, 'a1'), { index: 1, total: 2 });
  assert.deepEqual(variantPosition(nodes, 'a1b'), { index: 2, total: 2 });
  assert.deepEqual(variantPosition(nodes, 'u2e'), { index: 2, total: 2 });
  assert.deepEqual(variantPosition(nodes, 'u1'), { index: 1, total: 1 });
  assert.equal(variantPosition(nodes, 'err1'), null);
  assert.equal(variantPosition(nodes, 'draft'), null);
  assert.equal(variantPosition(nodes, 'ghost'), null);
});

test('siblingByOffset steps without wrapping and stops at the edges', () => {
  const nodes = tree();
  assert.equal(siblingByOffset(nodes, 'a1', 1)?.id, 'a1b');
  assert.equal(siblingByOffset(nodes, 'a1b', -1)?.id, 'a1');
  assert.equal(siblingByOffset(nodes, 'a1', -1), null);
  assert.equal(siblingByOffset(nodes, 'a1b', 1), null);
  assert.equal(siblingByOffset(nodes, 'u2', 0)?.id, 'u2');
  assert.equal(siblingByOffset(nodes, 'ghost', 1), null);
});

test('chainTo walks root-first and isDescendantOrSelf follows parent links', () => {
  const nodes = tree();
  assert.deepEqual(
    chainTo(nodes, 'a2b').map((n) => n.id),
    ['u1', 'a1', 'u2e', 'a2b'],
  );
  assert.deepEqual(chainTo(nodes, 'ghost'), []);
  assert.equal(isDescendantOrSelf(nodes, 'a3', 'a1b'), true);
  assert.equal(isDescendantOrSelf(nodes, 'a3', 'a1'), false);
  assert.equal(isDescendantOrSelf(nodes, 'a3', 'a3'), true);
});

test('newestLeafHead follows the newest child at every level', () => {
  const nodes = tree();
  assert.equal(newestLeafHead(nodes, 'a1'), 'a2b');
  assert.equal(newestLeafHead(nodes, 'a1b'), 'a3');
  assert.equal(newestLeafHead(nodes, 'u1'), 'a3');
  assert.equal(newestLeafHead(nodes, 'a3'), 'a3');
  assert.equal(newestLeafHead(nodes, 'ghost'), '');
});

test('resolveSiblingHead prefers the remembered leaf inside the subtree', () => {
  const nodes = tree();
  // u2's newest leaf is a2a, but if the user last visited a2a's subtree head
  // is a2a anyway; use a deeper memory: a2b remembered under u2e.
  assert.equal(resolveSiblingHead(nodes, 'u2e', { u2e: 'a2b' }), 'a2b');
  assert.equal(resolveSiblingHead(nodes, 'a1', { a1: 'a2a' }), 'a2a');
  // A remembered head outside the sibling subtree (or unknown) is ignored.
  assert.equal(resolveSiblingHead(nodes, 'a1', { a1: 'a3' }), 'a2b');
  assert.equal(resolveSiblingHead(nodes, 'a1', { a1: 'ghost' }), 'a2b');
  assert.equal(resolveSiblingHead(nodes, 'a1'), 'a2b');
  assert.equal(resolveSiblingHead(nodes, 'ghost'), '');
});

test('rememberHead records the leaf for every ancestor without mutating input', () => {
  const nodes = tree();
  const memory = rememberHead({}, nodes, 'a2a');
  assert.deepEqual(memory, { u1: 'a2a', a1: 'a2a', u2: 'a2a', a2a: 'a2a' });

  const before = { ...memory };
  const next = rememberHead(memory, nodes, 'a3');
  assert.deepEqual(memory, before);
  assert.equal(next.a1b, 'a3');
  assert.equal(next.u1, 'a3');
  assert.equal(next.a1, 'a2a');
  // Switching back to a1 restores its remembered leaf instead of the newest.
  assert.equal(resolveSiblingHead(nodes, 'a1', next), 'a2a');
  assert.equal(resolveSiblingHead(nodes, 'a1b', next), 'a3');
  // An empty head leaves the memory untouched (as a copy).
  assert.deepEqual(rememberHead(memory, nodes, ''), memory);
});

test('editResendPayload replays attachments, skill names and references of the original', () => {
  const message = msg('u1', '', 'user', {
    attachments: [
      {
        id: 'att_1',
        session_id: 'ses_1',
        name: 'a.png',
        mime: 'image/png',
        size: 10,
        width: 1,
        height: 1,
        has_thumbnail: false,
        created_at: '2026-12-07T13:20:00Z',
      },
      {
        id: 'att_2',
        session_id: 'ses_1',
        name: 'notes.txt',
        mime: 'text/plain',
        size: 5,
        width: 0,
        height: 0,
        has_thumbnail: false,
        created_at: '2026-12-07T13:20:00Z',
      },
    ],
    context: {
      skills: [
        { name: 'research', source: 'project', location: '/skills/research/SKILL.md', bytes: 42, content: 'body' },
      ],
      references: [
        { reference_kind: 'file', target: 'src/main.ts', status: 'ok', bytes: 3, content: 'x' },
        { reference_kind: 'session', target: 'ses_9', status: 'ok', bytes: 3, content: 'y' },
      ],
    } as MessageNode['context'],
  });
  assert.deepEqual(editResendPayload(message), {
    attachmentIds: ['att_1', 'att_2'],
    skills: ['research'],
    references: [
      { kind: 'file', target: 'src/main.ts' },
      { kind: 'session', target: 'ses_9' },
    ],
  });

  const plain = msg('u2', 'a1', 'user');
  assert.deepEqual(editResendPayload(plain), { attachmentIds: [], skills: [], references: [] });
});
