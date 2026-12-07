import test from 'node:test';
import assert from 'node:assert/strict';
import {
  countSubagents,
  isSubagentActive,
  sortSubagents,
  subagentDurationLabel,
  subagentDurationMs,
  subagentPreview,
  subagentWaitMs,
} from '../src/subagents.ts';
import type { SubagentStatus, SubagentTask } from '../src/types.ts';

function task(id: string, status: SubagentStatus, created: string, started = '', finished = ''): SubagentTask {
  return {
    id,
    session_id: 'ses',
    role_snapshot: { id: 'r', name: 'Scout', provider: 'fake', model: 'fake-default', policy_overrides: [] },
    prompt: 'Read AGENTS.md',
    status,
    result_text: '',
    error_text: '',
    created_at: created,
    started_at: started,
    finished_at: finished,
  };
}

test('counts expose active, queued and failed runs', () => {
  const counts = countSubagents([
    task('run', 'running', '2026-01-01T00:00:00Z'),
    task('queue', 'queued', '2026-01-01T00:00:00Z'),
    task('done', 'done', '2026-01-01T00:00:00Z'),
    task('fail', 'failed', '2026-01-01T00:00:00Z'),
    task('stop', 'cancelled', '2026-01-01T00:00:00Z'),
  ]);
  assert.deepEqual(counts, { active: 2, running: 1, queued: 1, finished: 3, failed: 1 });
  assert.equal(isSubagentActive('queued'), true);
  assert.equal(isSubagentActive('running'), true);
  assert.equal(isSubagentActive('done'), false);
});

test('sort puts active runs first, running before queued, then newest finished', () => {
  const sorted = sortSubagents([
    task('done-old', 'done', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z', '2026-01-01T00:01:00Z'),
    task('queued', 'queued', '2026-01-01T00:04:00Z'),
    task('done-new', 'done', '2026-01-01T00:02:00Z', '2026-01-01T00:02:00Z', '2026-01-01T00:03:00Z'),
    task('running', 'running', '2026-01-01T00:05:00Z', '2026-01-01T00:05:01Z'),
  ]);
  assert.deepEqual(sorted.map((item) => item.id), ['running', 'queued', 'done-new', 'done-old']);
});

test('duration starts at started_at and queue wait is measured from creation', () => {
  const now = Date.parse('2026-01-01T00:00:10Z');
  const queued = task('q', 'queued', '2026-01-01T00:00:00Z');
  const running = task('r', 'running', '2026-01-01T00:00:00Z', '2026-01-01T00:00:02Z');
  const done = task('d', 'done', '2026-01-01T00:00:00Z', '2026-01-01T00:00:02Z', '2026-01-01T00:00:08Z');
  assert.equal(subagentWaitMs(queued, now), 10000);
  assert.equal(subagentDurationMs(queued, now), 10000);
  assert.equal(subagentDurationMs(running, now), 8000);
  assert.equal(subagentDurationMs(done, now), 6000);
  assert.equal(subagentDurationLabel(done, now), '6.0s');
});

test('preview collapses whitespace and truncates long assignments', () => {
  const item = task('p', 'running', '2026-01-01T00:00:00Z');
  assert.equal(subagentPreview({ ...item, prompt: '  Read\n\n AGENTS.md  ' }), 'Read AGENTS.md');
  assert.equal(subagentPreview({ ...item, prompt: 'x'.repeat(120) }, 20).length, 20);
});
