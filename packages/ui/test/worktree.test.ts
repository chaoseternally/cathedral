import assert from 'node:assert/strict';
import test from 'node:test';
import {
  branchOptions,
  buildMergePayload,
  canEnableWorktree,
  discardNeedsForce,
  isWorktreeSession,
  parseWorktreeActionError,
  withoutWorktree,
  worktreeStatusLabel,
} from '../src/worktree.ts';
import type { Session, WorktreeStatus } from '../src/types.ts';

function session(extra: Partial<Session> = {}): Session {
  return {
    id: 'ses_1',
    workspace: '/proj',
    title: 't',
    provider: 'fake',
    model: 'm',
    thinking_by_model: [],
    active_head_id: '',
    created_at: '2026-01-01T00:00:00Z',
    ...extra,
  };
}

function status(extra: Partial<WorktreeStatus> = {}): WorktreeStatus {
  return {
    enabled: true,
    worktree_path: '/data/worktrees/prj/ses_1',
    worktree_branch: 'cathedral/abc',
    base_branch: 'main',
    source_workspace: '/proj',
    dirty_files: 0,
    dirty_file_paths: [],
    ahead_commits: 0,
    conflicts_hint: null,
    ...extra,
  };
}

test('worktree sessions are recognised and cleared back to the source workspace', () => {
  const wt = session({
    workspace: '/data/worktrees/prj/ses_1',
    worktree_path: '/data/worktrees/prj/ses_1',
    worktree_branch: 'cathedral/abc',
    base_branch: 'main',
    source_workspace: '/proj',
  });
  assert.equal(isWorktreeSession(wt), true);
  assert.equal(isWorktreeSession(session()), false);
  const cleared = withoutWorktree(wt);
  assert.equal(cleared.workspace, '/proj');
  assert.equal(cleared.worktree_path, '');
  assert.equal(cleared.worktree_branch, '');
});

test('enable is offered only before the first message and never twice', () => {
  assert.equal(canEnableWorktree(session()), true);
  assert.equal(canEnableWorktree(session({ active_head_id: 'msg_1' })), false);
  assert.equal(canEnableWorktree(session({ worktree_branch: 'cathedral/x' })), false);
  assert.equal(canEnableWorktree(null), false);
});

test('status label counts dirty files and ahead commits against the base', () => {
  assert.equal(worktreeStatusLabel(status()), 'чисто → main');
  assert.equal(
    worktreeStatusLabel(status({ dirty_files: 1, ahead_commits: 2 })),
    '1 файл измен. · 2 коммита → main',
  );
  assert.equal(
    worktreeStatusLabel(status({ dirty_files: 5, ahead_commits: 1 })),
    '5 файлов измен. · 1 коммит → main',
  );
  assert.equal(worktreeStatusLabel(null), '');
  assert.equal(worktreeStatusLabel(status({ enabled: false })), '');
});

test('discard needs force when dirty or ahead', () => {
  assert.equal(discardNeedsForce(status()), false);
  assert.equal(discardNeedsForce(status({ dirty_files: 2 })), true);
  assert.equal(discardNeedsForce(status({ ahead_commits: 1 })), true);
  assert.equal(discardNeedsForce(null), false);
});

test('merge payload omits empty messages and keeps auto-commit explicit', () => {
  assert.deepEqual(buildMergePayload({ strategy: 'merge', commitMessage: '  ', autoCommit: false }), {
    strategy: 'merge',
    auto_commit: false,
  });
  assert.deepEqual(
    buildMergePayload({ strategy: 'squash', commitMessage: ' feat ', autoCommit: true }),
    { strategy: 'squash', commit_message: 'feat', auto_commit: true },
  );
});

test('structured 409 bodies parse out of fetch failure messages', () => {
  const body = {
    ok: false,
    message: 'merge conflict',
    dirty: false,
    dirty_files: 0,
    ahead_commits: 3,
    source_dirty_files: 0,
    conflict_files: ['src/a.ts'],
    conflicts_hint: 'resolve in worktree',
    requires_force: false,
  };
  const parsed = parseWorktreeActionError(new Error(`409 ${JSON.stringify(body)}`));
  assert.deepEqual(parsed, body);
  assert.equal(parseWorktreeActionError(new Error('409 {"error":"nope"}')), null);
  assert.equal(parseWorktreeActionError(new Error('network down')), null);
});

test('branch options put the current branch first without duplicating it', () => {
  assert.deepEqual(branchOptions(['dev', 'main', 'feat'], 'main'), ['main', 'dev', 'feat']);
  assert.deepEqual(branchOptions(['dev'], ''), ['dev']);
});
