/**
 * Splits assistant Markdown into plain segments and interactive widget
 * segments (fenced blocks whose info string starts with `widget` or `ui`).
 *
 * Fence rules mirror the Markdown renderer: up to three leading spaces, a
 * run of 3+ backticks, and a closing fence with at least as many backticks
 * as the opening one. A `widget` fence inside another open code fence is
 * literal Markdown content, never a widget.
 */

export type WidgetSegment =
  | { kind: 'markdown'; text: string }
  | { kind: 'widget' | 'ui'; index: number; title: string; code: string; closed: boolean };

interface FenceOpen {
  marker: '`' | '~';
  ticks: number;
  /** Trimmed info string after the tick run. */
  info: string;
}

const FENCE_OPEN = /^\s{0,3}(`{3,}|~{3,})(.*)$/;
const FENCE_CLOSE = /^\s{0,3}(`{3,}|~{3,})\s*$/;

function parseFenceOpen(line: string): FenceOpen | null {
  const match = FENCE_OPEN.exec(line);
  if (!match) return null;
  const run = match[1];
  const info = match[2] ?? '';
  // A backtick fence's info string may not contain backticks (CommonMark);
  // such a line is paragraph text, not a fence at all.
  if (run.startsWith('`') && info.includes('`')) return null;
  return { marker: run[0] as '`' | '~', ticks: run.length, info: info.trim() };
}

function isFenceClose(line: string, open: FenceOpen): boolean {
  const match = FENCE_CLOSE.exec(line);
  if (!match) return false;
  return match[1][0] === open.marker && match[1].length >= open.ticks;
}

export function parseWidgetSegments(text: string): WidgetSegment[] {
  const source = String(text ?? '');
  const lines = source.replace(/\r\n?/g, '\n').split('\n');
  const segments: WidgetSegment[] = [];
  let widgetIndex = 0;
  let foundWidget = false;

  let i = 0;
  let markdownStart = 0;

  const flushMarkdown = (end: number) => {
    if (end <= markdownStart) return;
    const chunk = lines.slice(markdownStart, end).join('\n');
    if (chunk) segments.push({ kind: 'markdown', text: chunk });
  };

  while (i < lines.length) {
    const fence = parseFenceOpen(lines[i]);
    if (!fence) {
      i += 1;
      continue;
    }

    const match = fence.marker === '`' && /^(widget|ui)(?:\s+(.*))?$/.exec(fence.info);
    if (!match) {
      // Non-widget fence: skip to (and past) its closing fence so a
      // `widget` line inside it stays literal Markdown.
      i += 1;
      while (i < lines.length && !isFenceClose(lines[i], fence)) i += 1;
      if (i < lines.length) i += 1;
      continue;
    }

    foundWidget = true;
    flushMarkdown(i);

    const codeLines: string[] = [];
    i += 1;
    let closed = false;
    while (i < lines.length) {
      if (isFenceClose(lines[i], fence)) {
        closed = true;
        i += 1;
        break;
      }
      codeLines.push(lines[i]);
      i += 1;
    }

    segments.push({
      kind: match[1] === 'ui' ? 'ui' : 'widget',
      index: widgetIndex,
      title: match[2] ?? '',
      code: codeLines.join('\n'),
      closed,
    });
    widgetIndex += 1;
    markdownStart = i;
  }

  if (!foundWidget) return [{ kind: 'markdown', text: source }];
  flushMarkdown(lines.length);
  return segments;
}

export interface UiSource {
  code: string;
  title: string;
  closed: boolean;
}

type RenderSegment = WidgetSegment | { kind: 'group'; blocks: UiSource[] };

/** Keep Markdown and arbitrary scripts outside the shared declarative frame. */
export function groupWidgets(segments: WidgetSegment[]): RenderSegment[] {
  const result: RenderSegment[] = [];
  for (const segment of segments) {
    if (segment.kind !== 'ui') {
      result.push(segment);
      continue;
    }
    const gap = result.at(-1);
    if (gap?.kind === 'markdown' && !gap.text.trim() && result.at(-2)?.kind === 'group') result.pop();
    const previous = result.at(-1);
    if (previous?.kind === 'group') previous.blocks.push(segment);
    else result.push({ kind: 'group', blocks: [segment] });
  }
  return result;
}
