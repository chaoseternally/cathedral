// Pure helpers for the diff review UI: virtual layout, hunk line numbers,
// comment staleness and the single message sent to the agent.

import type { DiffComment, DiffFile, DiffHunk } from './types';

export const ROW_HEIGHT = 18;

/** Scroll offset that puts a 1-based line at the top of a virtualized viewer. */
export function scrollTopForLine(line: number | undefined, totalLines: number): number {
  if (!line || !Number.isFinite(line) || line < 1 || totalLines < 1) return 0;
  const index = Math.min(Math.floor(line) - 1, totalLines - 1);
  return Math.max(0, index) * ROW_HEIGHT;
}
export const HUNK_HEIGHT = 24;
export const FILE_HEADER_HEIGHT = 34;
export const BINARY_HEIGHT = 30;
export const META_HEIGHT = 18;

export interface HunkHeaderInfo {
  oldStart: number;
  oldCount: number;
  newStart: number;
  newCount: number;
}

export function parseHunkHeader(header: string): HunkHeaderInfo {
  const match = header.match(/^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@/);
  if (!match) return { oldStart: 0, oldCount: 0, newStart: 0, newCount: 0 };
  return {
    oldStart: Number(match[1]),
    oldCount: match[2] === undefined ? 1 : Number(match[2]),
    newStart: Number(match[3]),
    newCount: match[4] === undefined ? 1 : Number(match[4]),
  };
}

export type DiffRowKind = 'hunk' | 'line' | 'binary' | 'meta';
export type DiffLineKind = 'add' | 'del' | 'ctx' | 'meta';

export interface DiffRow {
  kind: DiffRowKind;
  text: string;
  /** Top inside the file body, before the file header. */
  top: number;
  height: number;
  hunkIndex?: number;
  hunkHeader?: string;
  hunkHash?: string;
  lineKind?: DiffLineKind;
  oldNo?: number | null;
  newNo?: number | null;
}

export interface DiffSection {
  file: DiffFile;
  fileIndex: number;
  /** Absolute top in the shared virtual scroll content. */
  top: number;
  height: number;
  bodyTop: number;
  bodyHeight: number;
  rows: DiffRow[];
  maxLineLength: number;
}

export interface DiffLayout {
  sections: DiffSection[];
  totalHeight: number;
}

export function fileDiffKey(path: string, scope: string): string {
  return scope + ':' + path;
}

export function formatBytes(size: number): string {
  if (!size || size < 0) return '0 B';
  if (size < 1024) return size + ' B';
  if (size < 1024 * 1024) return (size / 1024).toFixed(1).replace('.0', '') + ' KB';
  return (size / (1024 * 1024)).toFixed(1).replace('.0', '') + ' MB';
}

function isNoisePreamble(line: string): boolean {
  return (
    line.startsWith('index ') ||
    line.startsWith('--- ') ||
    line.startsWith('+++ ') ||
    line.startsWith('diff --git ')
  );
}

function hunkRows(hunk: DiffHunk, startTop: number): DiffRow[] {
  const rows: DiffRow[] = [];
  const info = parseHunkHeader(hunk.header);
  let oldNo = info.oldStart;
  let newNo = info.newStart;
  rows.push({
    kind: 'hunk',
    text: hunk.header,
    top: startTop,
    height: HUNK_HEIGHT,
    hunkIndex: hunk.index,
    hunkHeader: hunk.header,
    hunkHash: hunk.hunk_hash,
  });
  let top = startTop + HUNK_HEIGHT;
  for (const raw of hunk.lines) {
    if (raw.startsWith('\\')) {
      rows.push({ kind: 'meta', text: raw, top, height: META_HEIGHT, lineKind: 'meta' });
      top += META_HEIGHT;
      continue;
    }
    const marker = raw[0] || ' ';
    const text = raw.length > 0 ? raw.slice(1) : '';
    if (marker === '+') {
      rows.push({ kind: 'line', text, top, height: ROW_HEIGHT, lineKind: 'add', oldNo: null, newNo });
      newNo += 1;
    } else if (marker === '-') {
      rows.push({ kind: 'line', text, top, height: ROW_HEIGHT, lineKind: 'del', oldNo, newNo: null });
      oldNo += 1;
    } else {
      rows.push({ kind: 'line', text, top, height: ROW_HEIGHT, lineKind: 'ctx', oldNo, newNo });
      oldNo += 1;
      newNo += 1;
    }
    top += ROW_HEIGHT;
  }
  return rows;
}

/** Builds one virtual section per diff file. `collapsed` keys are fileDiffKey(). */
export function buildDiffLayout(files: DiffFile[], collapsed: Record<string, boolean> = {}): DiffLayout {
  const sections: DiffSection[] = [];
  let top = 0;
  files.forEach((file, fileIndex) => {
    const collapsedHere = Boolean(collapsed[fileDiffKey(file.path, file.diff_scope)]);
    const rows: DiffRow[] = [];
    let maxLineLength = file.path.length;
    if (!collapsedHere) {
      let rowTop = 0;
      if (file.is_binary) {
        rows.push({
          kind: 'binary',
          text: 'Бинарный файл · ' + formatBytes(file.size),
          top: rowTop,
          height: BINARY_HEIGHT,
        });
        rowTop += BINARY_HEIGHT;
      } else {
        if (file.truncated) {
          rows.push({
            kind: 'meta',
            text: 'Diff усечён по лимиту даемона — показана только часть изменений.',
            top: rowTop,
            height: META_HEIGHT,
            lineKind: 'meta',
          });
          rowTop += META_HEIGHT;
        }
        for (const line of file.preamble || []) {
          if (isNoisePreamble(line)) continue;
          rows.push({ kind: 'meta', text: line, top: rowTop, height: META_HEIGHT, lineKind: 'meta' });
          rowTop += META_HEIGHT;
          maxLineLength = Math.max(maxLineLength, line.length);
        }
        for (const hunk of file.hunks || []) {
          const block = hunkRows(hunk, rowTop);
          for (const row of block) {
            maxLineLength = Math.max(maxLineLength, row.text.length);
          }
          rows.push(...block);
          rowTop += block.reduce((sum, row) => sum + row.height, 0);
        }
        if (rows.length === 0) {
          rows.push({ kind: 'meta', text: 'Нет изменений для показа.', top: 0, height: META_HEIGHT, lineKind: 'meta' });
          rowTop = META_HEIGHT;
        }
      }
    }
    // Reserve room for the per-file horizontal scrollbar at the very bottom of
    // the section; vertical scrolling stays on the shared outer container.
    const bodyHeight = collapsedHere ? 0 : rows.reduce((sum, row) => sum + row.height, 0) + 10;
    const section: DiffSection = {
      file,
      fileIndex,
      top,
      height: FILE_HEADER_HEIGHT + bodyHeight,
      bodyTop: top + FILE_HEADER_HEIGHT,
      bodyHeight,
      rows,
      maxLineLength,
    };
    sections.push(section);
    top += section.height;
  });
  return { sections, totalHeight: top };
}

function lowerBoundTop<T extends { top: number }>(items: T[], y: number): number {
  let lo = 0;
  let hi = items.length;
  while (lo < hi) {
    const mid = (lo + hi) >> 1;
    if (items[mid].top < y) lo = mid + 1;
    else hi = mid;
  }
  return lo;
}

/** Rows intersecting [viewTop, viewBottom] in section-body coordinates. */
export function rowsInWindow(rows: DiffRow[], viewTop: number, viewBottom: number, overscan = 8): DiffRow[] {
  if (rows.length === 0) return [];
  const pad = overscan * ROW_HEIGHT;
  const from = viewTop - pad;
  let start = lowerBoundTop(rows, from);
  if (start > 0 && rows[start - 1].top + rows[start - 1].height > from) start -= 1;
  const out: DiffRow[] = [];
  for (let i = start; i < rows.length; i++) {
    const row = rows[i];
    if (row.top > viewBottom + pad) break;
    out.push(row);
  }
  return out;
}

/** Sections intersecting the shared vertical viewport. */
export function sectionsInWindow(
  sections: DiffSection[],
  scrollTop: number,
  viewportHeight: number,
  overscan = 240,
): DiffSection[] {
  if (sections.length === 0) return [];
  const top = scrollTop - overscan;
  const bottom = scrollTop + viewportHeight + overscan;
  let start = lowerBoundTop(sections, top);
  if (start > 0 && sections[start - 1].top + sections[start - 1].height > top) start -= 1;
  const out: DiffSection[] = [];
  for (let i = start; i < sections.length; i++) {
    const section = sections[i];
    if (section.top > bottom) break;
    if (section.top + section.height < top) continue;
    out.push(section);
  }
  return out;
}

export function findCurrentHunk(files: DiffFile[], comment: DiffComment): DiffHunk | null {
  const file = files.find((f) => f.path === comment.path && f.diff_scope === comment.scope);
  if (!file) return null;
  return file.hunks.find((hunk) => hunk.index === comment.hunk_index) || null;
}

export function isCommentStale(comment: DiffComment, files: DiffFile[]): boolean {
  const hunk = findCurrentHunk(files, comment);
  return !hunk || hunk.hunk_hash !== comment.hunk_hash;
}

export function hunkSnippet(hunk: DiffHunk, maxLines = 14): string {
  const lines = hunk.lines || [];
  const shown = lines.slice(0, maxLines);
  const out = [hunk.header, ...shown];
  if (lines.length > maxLines) out.push(`... ещё ${lines.length - maxLines} строк`);
  return out.join('\n');
}

export interface CommentDraft {
  path: string;
  old_path?: string;
  scope: string;
  hunk: DiffHunk;
  text: string;
}

export function makeDiffComment(draft: CommentDraft): DiffComment {
  return {
    id: 'dc_' + Date.now().toString(36) + '_' + Math.random().toString(36).slice(2, 8),
    path: draft.path,
    old_path: draft.old_path,
    scope: draft.scope,
    hunk_index: draft.hunk.index,
    hunk_hash: draft.hunk.hunk_hash,
    hunk_header: draft.hunk.header,
    snippet: hunkSnippet(draft.hunk),
    text: draft.text.trim(),
    created_at: Date.now(),
  };
}

export interface CommentMessageItem {
  comment: DiffComment;
  stale: boolean;
}

export function commentCount(comments: DiffComment[], path: string, scope: string): number {
  return comments.filter((comment) => comment.path === path && comment.scope === scope).length;
}

/** One message carrying every comment, its file path and the original hunk. */
export function buildDiffCommentMessage(items: CommentMessageItem[]): string {
  const parts = ['Комментарии к diff:'];
  for (const { comment, stale } of items) {
    parts.push('');
    parts.push(`## ${comment.path} (${comment.scope}, hunk ${comment.hunk_index + 1})`);
    if (stale) {
      parts.push('_Блок изменился после написания комментария; ниже исходный фрагмент._');
    }
    parts.push('```diff');
    parts.push(comment.snippet);
    parts.push('```');
    parts.push('');
    parts.push(comment.text);
  }
  return parts.join('\n').trimEnd() + '\n';
}
