import test from 'node:test';
import assert from 'node:assert/strict';
import {
  FILE_HEADER_HEIGHT,
  HUNK_HEIGHT,
  ROW_HEIGHT,
  buildDiffCommentMessage,
  buildDiffLayout,
  hunkSnippet,
  isCommentStale,
  makeDiffComment,
  rowsInWindow,
  scrollTopForLine,
  sectionsInWindow,
} from '../src/diffReview.ts';
import type { DiffComment, DiffFile } from '../src/types.ts';

function diffFile(overrides: Partial<DiffFile> = {}): DiffFile {
  return {
    path: 'src/math.ts',
    diff_scope: 'unstaged',
    is_binary: false,
    size: 120,
    truncated: false,
    preamble: ['index 111..222 100644', '--- a/src/math.ts', '+++ b/src/math.ts'],
    hunks: [
      {
        index: 0,
        header: '@@ -10,2 +10,3 @@',
        hunk_hash: 'hash-a',
        lines: [' const keep = 1;', '-const old = 2;', '+const fresh = 2;', '+const extra = 3;'],
      },
    ],
    ...overrides,
  };
}

test('scrollTopForLine targets a 1-based line and clamps to the file', () => {
  assert.equal(scrollTopForLine(1, 100), 0);
  assert.equal(scrollTopForLine(12, 100), 11 * ROW_HEIGHT);
  assert.equal(scrollTopForLine(500, 100), 99 * ROW_HEIGHT);
  assert.equal(scrollTopForLine(undefined, 100), 0);
  assert.equal(scrollTopForLine(0, 100), 0);
  assert.equal(scrollTopForLine(5, 0), 0);
});

test('buildDiffLayout numbers hunk lines for old and new sides', () => {
  const layout = buildDiffLayout([diffFile()]);
  assert.equal(layout.sections.length, 1);
  const section = layout.sections[0];
  const lines = section.rows.filter((row) => row.kind === 'line');
  assert.deepEqual(
    lines.map((row) => [row.lineKind, row.oldNo, row.newNo]),
    [
      ['ctx', 10, 10],
      ['del', 11, null],
      ['add', null, 11],
      ['add', null, 12],
    ],
  );
  const hunk = section.rows[0];
  assert.equal(hunk.kind, 'hunk');
  assert.equal(hunk.height, HUNK_HEIGHT);
  assert.equal(section.top, 0);
  assert.equal(section.bodyTop, FILE_HEADER_HEIGHT);
  assert.equal(section.bodyHeight, HUNK_HEIGHT + 4 * ROW_HEIGHT + 10);
  assert.equal(layout.totalHeight, FILE_HEADER_HEIGHT + section.bodyHeight);
});

test('collapsed files keep only the header height', () => {
  const file = diffFile();
  const key = file.diff_scope + ':' + file.path;
  const layout = buildDiffLayout([file], { [key]: true });
  assert.equal(layout.sections[0].height, FILE_HEADER_HEIGHT);
  assert.equal(layout.sections[0].rows.length, 0);
  assert.equal(layout.totalHeight, FILE_HEADER_HEIGHT);
});

test('binary files render one placeholder row with the size', () => {
  const layout = buildDiffLayout([
    diffFile({ is_binary: true, size: 2048, hunks: [] }),
  ]);
  const rows = layout.sections[0].rows;
  assert.equal(rows.length, 1);
  assert.equal(rows[0].kind, 'binary');
  assert.match(rows[0].text, /2 KB/);
});

test('rowsInWindow returns only the visible slice with overscan', () => {
  const section = buildDiffLayout([diffFile()]).sections[0];
  const visible = rowsInWindow(section.rows, HUNK_HEIGHT + ROW_HEIGHT * 2, HUNK_HEIGHT + ROW_HEIGHT * 3, 0);
  assert.deepEqual(
    visible.map((row) => row.kind),
    ['line', 'line'],
  );
  assert.deepEqual(sectionsInWindow([section], 0, 80), [section]);
  const after = { ...section, top: 5000, bodyTop: 5034 };
  assert.deepEqual(sectionsInWindow([after], 0, 80), []);
});

test('comment staleness follows the hunk hash, not just the hunk index', () => {
  const file = diffFile();
  const comment: DiffComment = {
    id: 'c1',
    path: file.path,
    scope: file.diff_scope,
    hunk_index: 0,
    hunk_hash: 'hash-a',
    hunk_header: file.hunks[0].header,
    snippet: 'old snippet',
    text: 'Почему так?',
    created_at: 1,
  };
  assert.equal(isCommentStale(comment, [file]), false);
  const changed: DiffFile = {
    ...file,
    hunks: [{ ...file.hunks[0], hunk_hash: 'hash-b' }],
  };
  assert.equal(isCommentStale(comment, [changed]), true);
  assert.equal(isCommentStale(comment, []), true);
});

test('a comment keeps the hunk index, hash and a bounded snippet', () => {
  const file = diffFile();
  const longHunk = {
    ...file.hunks[0],
    lines: Array.from({ length: 30 }, (_, i) => '+line ' + i),
  };
  const comment = makeDiffComment({
    path: file.path,
    scope: file.diff_scope,
    hunk: longHunk,
    text: '  проверить  ',
  });
  assert.equal(comment.hunk_index, 0);
  assert.equal(comment.hunk_hash, 'hash-a');
  assert.equal(comment.text, 'проверить');
  assert.match(comment.snippet, /@@ -10,2 \+10,3 @@/);
  assert.match(comment.snippet, /ещё 16 строк/);
  assert.equal(hunkSnippet(longHunk, 2).split('\n').length, 4);
});

test('the sent message includes each path, hunk fragment and stale confirmation note', () => {
  const file = diffFile();
  const comment = makeDiffComment({
    path: file.path,
    scope: file.diff_scope,
    hunk: file.hunks[0],
    text: 'Заменить на константу.',
  });
  const text = buildDiffCommentMessage([{ comment, stale: true }]);
  assert.match(text, /^Комментарии к diff:/);
  assert.match(text, /## src\/math\.ts \(unstaged, hunk 1\)/);
  assert.match(text, /Блок изменился после написания комментария/);
  assert.match(text, /\+const fresh = 2;/);
  assert.match(text, /Заменить на константу\./);
  assert.match(text, /```diff/);
});
