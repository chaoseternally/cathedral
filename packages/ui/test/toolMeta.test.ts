import test from 'node:test';
import assert from 'node:assert/strict';
import type { ToolCallLog } from '../src/types.ts';
import {
  executionStatus,
  fileChangeOperation,
  formatArguments,
  formatDuration,
  groupStatus,
  operationsLabel,
  summarizeFileChanges,
  totalDuration,
} from '../src/panes/execution/toolMeta.ts';

function call(status: string, duration_ms?: number): ToolCallLog {
  return { tool: 'read', detail: '', status, duration_ms };
}

test('executionStatus maps wire statuses to timeline states and tones', () => {
  assert.deepEqual(executionStatus('running'), {
    state: 'running',
    label: 'выполняется…',
    tone: 'run',
    icon: undefined,
  });
  assert.equal(executionStatus('ok').state, 'completed');
  assert.equal(executionStatus('ok').tone, 'ok');
  assert.equal(executionStatus('error').state, 'failed');
  assert.equal(executionStatus('error').tone, 'err');
  assert.equal(executionStatus('denied').state, 'failed');
  assert.equal(executionStatus('denied').tone, 'warn');
  assert.equal(executionStatus('cancelled').state, 'cancelled');
  assert.equal(executionStatus('queued').state, 'queued');
});

test('groupStatus gives running and failure precedence over finished calls', () => {
  assert.equal(groupStatus([call('ok'), call('running'), call('error')]).state, 'running');
  assert.equal(groupStatus([call('queued'), call('error')]).state, 'failed');
  assert.equal(groupStatus([call('ok'), call('error'), call('cancelled')]).state, 'failed');
  assert.equal(groupStatus([call('cancelled'), call('cancelled')]).state, 'cancelled');
  assert.equal(groupStatus([call('ok'), call('denied')]).state, 'failed');
  assert.equal(groupStatus([call('ok'), call('ok')]).state, 'completed');
});

test('operationsLabel uses Russian plural forms', () => {
  assert.equal(operationsLabel(1), '1 операция');
  assert.equal(operationsLabel(2), '2 операции');
  assert.equal(operationsLabel(5), '5 операций');
  assert.equal(operationsLabel(11), '11 операций');
  assert.equal(operationsLabel(21), '21 операция');
  assert.equal(operationsLabel(22), '22 операции');
});

test('formatDuration hides missing durations and scales', () => {
  assert.equal(formatDuration(undefined), '');
  assert.equal(formatDuration(0), '');
  assert.equal(formatDuration(850), '850ms');
  assert.equal(formatDuration(1200), '1.2s');
  assert.equal(formatDuration(15000), '15s');
  assert.equal(formatDuration(65000), '1m 5s');
});

test('totalDuration sums only reported durations', () => {
  assert.equal(totalDuration([call('ok', 120), call('ok'), call('error', 30)]), 150);
  assert.equal(totalDuration([call('ok'), call('running')]), 0);
});

function toolCall(tool: string, args?: Record<string, unknown>, output = ''): ToolCallLog {
  return { tool, detail: '', status: 'ok', arguments: args ? JSON.stringify(args) : undefined, output };
}

test('fileChangeOperation classifies edit/write/delete/move tools', () => {
  assert.equal(fileChangeOperation(toolCall('edit')), 'edited');
  assert.equal(fileChangeOperation(toolCall('edit_file')), 'edited');
  assert.equal(fileChangeOperation(toolCall('write')), 'written');
  assert.equal(fileChangeOperation(toolCall('write_file')), 'written');
  assert.equal(fileChangeOperation(toolCall('write_to_file')), 'written');
  assert.equal(fileChangeOperation(toolCall('delete')), 'deleted');
  assert.equal(fileChangeOperation(toolCall('move')), 'moved');
  assert.equal(fileChangeOperation(toolCall('read')), null);
  assert.equal(fileChangeOperation(toolCall('shell')), null);
});

test('summarizeFileChanges includes writes without diff lines and badges them', () => {
  const changes = summarizeFileChanges([
    toolCall('write_file', { path: 'src/new.ts', content: 'hello\nworld' }),
    toolCall('read', { path: 'src/new.ts' }),
  ]);
  assert.deepEqual(changes, [
    { path: 'src/new.ts', added: 0, removed: 0, edits: 1, operation: 'written', operationLabel: 'Записан' },
  ]);
});

test('summarizeFileChanges counts edit diff lines', () => {
  const changes = summarizeFileChanges([
    toolCall('edit', { path: 'src/a.ts', old: 'one\ntwo', new: 'one\nthree\nfour' }),
  ]);
  assert.equal(changes.length, 1);
  assert.equal(changes[0].added, 3);
  assert.equal(changes[0].removed, 2);
  assert.equal(changes[0].operation, 'edited');
});

test('summarizeFileChanges badges deletes and moves (moves keyed by destination)', () => {
  const changes = summarizeFileChanges([
    toolCall('delete', { path: 'src/old.ts' }),
    toolCall('move', { path: 'src/from.ts', destination: 'src/to.ts' }),
    toolCall('move', { path: 'src/b.ts' }),
  ]);
  assert.deepEqual(
    changes.map((c) => [c.path, c.operation, c.operationLabel]),
    [
      ['src/old.ts', 'deleted', 'Удалён'],
      ['src/to.ts', 'moved', 'Перемещён'],
      ['src/b.ts', 'moved', 'Перемещён'],
    ],
  );
});

test('summarizeFileChanges aggregates repeated calls per file', () => {
  const changes = summarizeFileChanges([
    toolCall('edit', { path: 'src/a.ts', old: 'x', new: 'y' }),
    toolCall('write', { path: 'src/a.ts' }),
    toolCall('edit', { path: 'src/a.ts', old: 'y', new: 'z\nw' }),
  ]);
  assert.equal(changes.length, 1);
  assert.equal(changes[0].edits, 3);
  assert.equal(changes[0].added, 3);
  assert.equal(changes[0].removed, 2);
});

test('formatArguments pretty-prints JSON and keeps raw text', () => {
  assert.equal(formatArguments(undefined), '');
  assert.equal(formatArguments('{}'), '');
  assert.equal(formatArguments('{"path":"a,b"}'), '{\n  "path": "a,b"\n}');
  assert.equal(formatArguments('not json'), 'not json');
});
