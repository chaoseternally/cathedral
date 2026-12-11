import test from 'node:test';
import assert from 'node:assert/strict';

import {
  canRestorePrompt,
  canRewind,
  checkpointForMessage,
  checkpointForRegenerate,
  formatPreviewChange,
  previewStatusLabel,
  previewTotals,
  rewindModeLabel,
} from '../src/checkpoints.ts';
import type { MessageNode, SessionCheckpoint } from '../src/types.ts';

function checkpoint(partial: Partial<SessionCheckpoint>): SessionCheckpoint {
  return {
    id: 'chk_1',
    session_id: 'ses_1',
    message_id: 'u1',
    tree_sha: 'abc',
    ref_name: 'refs/cathedral/checkpoints/ses_1/chk_1',
    kind: 'pre_turn',
    created_at: '2026-01-01T00:00:00Z',
    git_available: true,
    ...partial,
  };
}

function message(partial: Partial<MessageNode>): MessageNode {
  return {
    id: 'u1',
    session_id: 'ses_1',
    parent_id: '',
    author: 'user',
    model: '',
    content: 'prompt',
    created_at: '2026-01-01T00:00:00Z',
    ...partial,
  };
}

test('checkpointForMessage prefers the newest pre_turn bound to the message', () => {
  const list = [
    checkpoint({ id: 'chk_old', created_at: '2026-01-01T00:00:00Z' }),
    checkpoint({ id: 'chk_safety', kind: 'safety', message_id: '' }),
    checkpoint({ id: 'chk_other', message_id: 'u2' }),
    checkpoint({ id: 'chk_new', created_at: '2026-01-02T00:00:00Z' }),
  ];
  assert.equal(checkpointForMessage(list, 'u1')?.id, 'chk_new');
  assert.equal(checkpointForMessage(list, 'u2')?.id, 'chk_other');
  assert.equal(checkpointForMessage(list, 'missing'), null);
  assert.equal(checkpointForMessage(list, ''), null);
});

test('checkpointForMessage ignores safety checkpoints (empty message_id)', () => {
  const list = [checkpoint({ id: 'chk_safety', kind: 'safety', message_id: '' })];
  assert.equal(checkpointForMessage(list, 'u1'), null);
});

test('canRewind requires git and an idle session', () => {
  assert.equal(canRewind(checkpoint({}), false), true);
  assert.equal(canRewind(checkpoint({ git_available: false }), false), false);
  assert.equal(canRewind(checkpoint({}), true), false);
  assert.equal(canRewind(null, false), false);
});

test('checkpointForRegenerate resolves the parent user checkpoint of a reply', () => {
  const list = [checkpoint({ id: 'chk_u1' })];
  assert.equal(
    checkpointForRegenerate(list, message({ id: 'a1', author: 'assistant', parent_id: 'u1' }))?.id,
    'chk_u1',
  );
  assert.equal(checkpointForRegenerate(list, message({ id: 'u1' }))?.id, 'chk_u1');
  assert.equal(
    checkpointForRegenerate(list, message({ id: 'a2', author: 'assistant', parent_id: 'u9' })),
    null,
  );
});

test('preview labels and formatting speak rewind-side', () => {
  assert.equal(previewStatusLabel('added'), 'вернётся');
  assert.equal(previewStatusLabel('deleted'), 'будет удалён');
  assert.equal(previewStatusLabel('modified'), 'изменится');
  assert.equal(formatPreviewChange({ additions: 3, deletions: 1 }), '+3 −1');
  assert.equal(formatPreviewChange({ additions: 0, deletions: 0 }), '+0 −0');
});

test('previewTotals sums files when the totals are absent', () => {
  const files = [
    { path: 'a', status: 'modified', additions: 2, deletions: 1 },
    { path: 'b', status: 'added', additions: 5, deletions: 0 },
  ];
  assert.deepEqual(previewTotals({ files, additions: 0, deletions: 0 }), {
    additions: 7,
    deletions: 1,
    files: 2,
  });
  assert.deepEqual(previewTotals({ files, additions: 9, deletions: 9 }), {
    additions: 9,
    deletions: 9,
    files: 2,
  });
});

test('canRestorePrompt only for user turns in chat-moving modes', () => {
  const user = message({});
  const assistant = message({ id: 'a1', author: 'assistant', parent_id: 'u1' });
  assert.equal(canRestorePrompt(user, 'both'), true);
  assert.equal(canRestorePrompt(user, 'chat'), true);
  assert.equal(canRestorePrompt(user, 'files'), false);
  assert.equal(canRestorePrompt(assistant, 'both'), false);
  assert.equal(canRestorePrompt(null, 'both'), false);
});

test('rewind mode labels match the spec wording', () => {
  assert.equal(rewindModeLabel('both'), 'Чат + файлы');
  assert.equal(rewindModeLabel('chat'), 'Только чат');
  assert.equal(rewindModeLabel('files'), 'Только файлы');
});
