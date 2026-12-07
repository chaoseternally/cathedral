import test from 'node:test';
import assert from 'node:assert/strict';
import {
  approvalAgentFor,
  approvalBelongsToSession,
  approvalPreviewLabel,
  approvalStatus,
  approvalTitle,
  canResolveApproval,
  failApprovalSubmission,
  isApprovalActive,
  markApprovalSubmitting,
  markToolFinished,
  markToolStarted,
  pendingApprovalCount,
  pruneApprovals,
  reconcileApprovals,
  resolveApproval,
  upsertApproval,
} from '../src/approvals.ts';
import type { ApprovalEntry } from '../src/approvals.ts';
import type { PendingApproval, Session, SubagentTask } from '../src/types.ts';

function request(id: string, patch: Partial<PendingApproval> = {}): PendingApproval {
  return {
    id,
    session_id: 'ses-1',
    tool: 'shell',
    effect: 'shell',
    detail: 'just check',
    created_at: '2026-01-01T00:00:00Z',
    ...patch,
  };
}

function entry(id: string, patch: Partial<PendingApproval> = {}): ApprovalEntry {
  return upsertApproval([], request(id, patch))[0];
}

function session(id: string, title: string): Session {
  return {
    id,
    workspace: '/tmp/ws',
    title,
    provider: 'fake',
    model: 'fake-default',
    thinking_by_model: [],
    active_head_id: '',
    created_at: '2026-01-01T00:00:00Z',
  };
}

function subagent(id: string, sessionId: string, name: string): SubagentTask {
  return {
    id,
    session_id: sessionId,
    role_snapshot: { id: 'role-1', name, provider: 'fake', model: 'fake-default', policy_overrides: [] },
    prompt: 'Inspect the tree',
    status: 'running',
    result_text: '',
    error_text: '',
    created_at: '2026-01-01T00:00:00Z',
    started_at: '2026-01-01T00:00:01Z',
    finished_at: '',
  };
}

test('a repeated approval_requested for the same id is not duplicated', () => {
  const first = entry('apr-1');
  const list = upsertApproval([first], request('apr-1', { detail: 'just check --all' }));
  assert.equal(list.length, 1);
  assert.equal(list[0].detail, 'just check --all');
  assert.equal(list[0].phase, 'pending');
});

test('approval and denial resolve only the matching request', () => {
  const list = [entry('apr-1'), entry('apr-2', { detail: 'git status' })];
  const allowed = resolveApproval(list, 'apr-1', true, 'user', '2026-01-01T00:01:00Z');
  assert.equal(allowed[0].phase, 'approved');
  assert.equal(allowed[0].resolved_at, '2026-01-01T00:01:00Z');
  assert.equal(allowed[1].phase, 'pending');
  assert.equal(pendingApprovalCount(allowed), 1);
  const denied = resolveApproval(allowed, 'apr-2', false, 'user', '2026-01-01T00:02:00Z');
  assert.equal(denied[1].phase, 'denied');
  assert.equal(approvalStatus(denied[1]).tone, 'err');
});

test('timeout and cancellation close a request with the daemon reason', () => {
  const expired = resolveApproval([entry('apr-1')], 'apr-1', false, 'timeout');
  assert.equal(expired[0].phase, 'expired');
  assert.equal(expired[0].reason, 'timeout');

  const cancelled = resolveApproval([entry('apr-2')], 'apr-2', false, 'cancelled');
  assert.equal(cancelled[0].phase, 'cancelled');
});

test('a late or duplicate resolution cannot overwrite an observed execution state', () => {
  let list = [entry('apr-1')];
  list = resolveApproval(list, 'apr-1', true);
  list = markToolStarted(list, { session_id: 'ses-1', tool: 'shell', detail: 'just check' });
  assert.equal(list[0].phase, 'executing');
  list = resolveApproval(list, 'apr-1', false);
  assert.equal(list[0].phase, 'executing');
});

test('submitting blocks a second decision and a failed request becomes actionable again', () => {
  let list = markApprovalSubmitting([entry('apr-1')], 'apr-1', true);
  assert.equal(list[0].phase, 'submitting');
  assert.equal(canResolveApproval(list[0]), false);
  assert.equal(isApprovalActive(list[0]), true);

  list = markApprovalSubmitting(list, 'apr-1', false);
  assert.equal(list[0].submitted_allow, true);

  list = failApprovalSubmission(list, 'apr-1', 'network down');
  assert.equal(list[0].phase, 'pending');
  assert.equal(list[0].error, 'network down');
  assert.equal(canResolveApproval(list[0]), true);

  const stale = failApprovalSubmission(
    markApprovalSubmitting([entry('apr-2')], 'apr-2'),
    'apr-2',
    '404 approval not found',
    true,
  );
  assert.equal(stale[0].phase, 'expired');
});

test('tool events move the matching approval through executing to completed or failed', () => {
  let list = [resolveApproval([entry('apr-1')], 'apr-1', true)[0]];
  list = markToolStarted(list, { session_id: 'ses-1', tool: 'shell', detail: 'just check' });
  assert.equal(list[0].phase, 'executing');

  const completed = markToolFinished(list, {
    session_id: 'ses-1',
    tool: 'shell',
    detail: 'just check',
    status: 'ok',
  });
  assert.equal(completed[0].phase, 'completed');
  assert.equal(approvalStatus(completed[0]).tone, 'ok');

  const failed = markToolFinished(
    markToolStarted([resolveApproval([entry('apr-2')], 'apr-2', true)[0]], 'apr-2'),
    { session_id: 'ses-1', tool: 'shell', detail: 'just check', status: 'error' },
  );
  assert.equal(failed[0].phase, 'failed');
  assert.equal(approvalStatus(failed[0]).tone, 'err');
});

test('a tool event from another session or command does not touch the approval', () => {
  const list = resolveApproval([entry('apr-1')], 'apr-1', true);
  assert.equal(markToolStarted(list, { session_id: 'ses-2', tool: 'shell', detail: 'just check' })[0].phase, 'approved');
  assert.equal(markToolStarted(list, { session_id: 'ses-1', tool: 'shell', detail: 'rm -rf /' })[0].phase, 'approved');
});

test('reconcile expires stale local requests, revives server truth and keeps history', () => {
  const history = resolveApproval([entry('apr-old')], 'apr-old', true);
  const local = [...history, entry('apr-stale'), markApprovalSubmitting([entry('apr-busy')], 'apr-busy')[0]];
  const reconciled = reconcileApprovals(local, [request('apr-live'), request('apr-busy')]);
  const byId = Object.fromEntries(reconciled.map((item) => [item.id, item]));

  assert.equal(byId['apr-old'].phase, 'approved');
  assert.equal(byId['apr-stale'].phase, 'expired');
  assert.equal(byId['apr-busy'].phase, 'submitting');
  assert.equal(byId['apr-live'].phase, 'pending');

  const revived = reconcileApprovals(history, [request('apr-old')]);
  assert.equal(revived[0].phase, 'pending');
});

test('pruning keeps every live request and only the newest resolved history', () => {
  let list: ApprovalEntry[] = [entry('apr-live')];
  for (let index = 0; index < 5; index += 1) {
    list = resolveApproval([...list, entry(`apr-${index}`)], `apr-${index}`, true);
  }
  const pruned = pruneApprovals(list, 3);
  assert.equal(pendingApprovalCount(pruned), 1);
  assert.deepEqual(
    pruned.filter((item) => !isApprovalActive(item)).map((item) => item.id),
    ['apr-2', 'apr-3', 'apr-4'],
  );
});

test('subagent requests are attributed to the role and belong to the parent chat', () => {
  const task = subagent('task-1', 'ses-parent', 'Scout');
  const sessions = [session('ses-parent', 'Main chat')];
  const sub = entry('apr-sub', { session_id: 'task-1', tool: 'read', effect: 'fs_read', detail: 'AGENTS.md' });

  const agent = approvalAgentFor(sub, sessions, [task]);
  assert.equal(agent.name, 'Scout');
  assert.equal(agent.kind, 'subagent');
  assert.equal(agent.sessionId, 'ses-parent');
  assert.equal(agent.sessionTitle, 'Main chat');
  assert.equal(approvalBelongsToSession(sub, 'ses-parent', [task]), true);
  assert.equal(approvalBelongsToSession(sub, 'ses-other', [task]), false);
});

test('main-session requests show the chat they came from', () => {
  const entryMain = entry('apr-1');
  const agent = approvalAgentFor(entryMain, [session('ses-1', 'Refactor parser')], []);
  assert.equal(agent.name, 'Cathedral');
  assert.equal(agent.kind, 'main');
  assert.equal(agent.sessionTitle, 'Refactor parser');
  assert.equal(approvalBelongsToSession(entryMain, 'ses-1', []), true);
});

test('the same card adapts its title and preview label to the request type', () => {
  const shell = entry('apr-shell');
  assert.equal(approvalTitle(shell), 'Подтверждение команды');
  assert.equal(approvalPreviewLabel(shell), 'COMMAND');

  const write = entry('apr-write', { tool: 'write', effect: 'fs_write', detail: 'src/App.vue' });
  assert.equal(approvalTitle(write), 'Подтверждение записи');
  assert.equal(approvalPreviewLabel(write), 'PATH');

  const net = entry('apr-net', { tool: 'web_fetch', effect: 'net', detail: 'https://example.com' });
  assert.equal(approvalPreviewLabel(net), 'URL');

  const mcp = entry('apr-mcp', { tool: 'demo_note', effect: 'mcp', detail: 'note' });
  assert.equal(approvalPreviewLabel(mcp), 'TOOL');
});
