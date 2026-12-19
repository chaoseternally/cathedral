import { t } from './i18n/index.ts';
/**
 * Lightweight, dependency-free Markdown -> HTML renderer for chat replies.
 *
 * Everything is escaped before any formatting is applied; raw HTML is never
 * passed through and links are restricted to http(s) URLs (plus `file://`
 * links rendered as in-app file references), so the resulting string is safe
 * for `v-html`. Kept tiny on purpose.
 */

import { highlightLine, normalizeHighlightLanguage } from './highlight';

const ESCAPES: Record<string, string> = {
  '&': '&amp;',
  '<': '&lt;',
  '>': '&gt;',
  '"': '&quot;',
  "'": '&#39;',
};

const UNESCAPES: Record<string, string> = {
  '&amp;': '&',
  '&lt;': '<',
  '&gt;': '>',
  '&quot;': '"',
  '&#39;': "'",
};

export function escapeHtml(raw: string): string {
  return raw.replace(/[&<>"']/g, (ch) => ESCAPES[ch] || ch);
}

function unescapeHtml(escaped: string): string {
  return escaped.replace(/&(?:amp|lt|gt|quot|#39);/g, (ent) => UNESCAPES[ent] || ent);
}

function sanitizeLang(lang: string): string {
  return lang.replace(/[^\w+#.-]/g, '').slice(0, 32);
}

const FILE_SEGMENT = '[A-Za-z0-9_.-]+';
// Path citations in code spans: a path with a directory part (relative to
// the project root, absolute, or `~/`-home-relative — `..` segments ride
// along in the segment class) and a short extension, or a bare file name
// with a well-known extension. Both may carry a `:line[-line]` or `#Lline`
// suffix.
const FILE_CITATION_RE = new RegExp(
  '^(' +
    '(?:~/(?:' + FILE_SEGMENT + '/)*|/(?:' + FILE_SEGMENT + '/)*|(?:' + FILE_SEGMENT + '/)+)' +
    FILE_SEGMENT + '\\.[A-Za-z0-9]{1,8}' +
    '|' + FILE_SEGMENT + '\\.(?:ts|tsx|vue|go|fl|rs|py|js|mjs|cjs|json|css|scss|html|md|yaml|yml|toml|sql|sh|txt|log)' +
    ')(?::(\\d+)(?:-\\d+)?|#L(\\d+)(?:-L?\\d+)?)?$',
);

export function parseFileCitation(inner: string): { path: string; line?: number } | null {
  if (!inner || inner.length > 512 || inner.startsWith('-')) return null;
  const match = FILE_CITATION_RE.exec(inner);
  if (!match) return null;
  const path = match[1];
  const lineRaw = match[2] || match[3];
  const line = lineRaw ? Number.parseInt(lineRaw, 10) : undefined;
  return { path, line: line && Number.isFinite(line) && line > 0 ? line : undefined };
}

/**
 * Parses a `file://` URL (with optional `#Lline[-Lline]` or `:line` suffix)
 * into a local file path and optional 1-based line number.
 */
export function parseFileUrl(url: string): { path: string; line?: number } | null {
  if (!url || url.length > 1024) return null;
  let rest: string;
  if (url.startsWith('file:///')) {
    rest = url.slice('file://'.length);
  } else if (url.startsWith('file://localhost/')) {
    rest = url.slice('file://localhost'.length);
  } else {
    return null;
  }

  let line: number | undefined;
  const hashIdx = rest.indexOf('#');
  if (hashIdx >= 0) {
    const frag = rest.slice(hashIdx + 1);
    rest = rest.slice(0, hashIdx);
    const fragLine = /^L?(\d+)(?:-L?\d+)?$/.exec(frag);
    if (fragLine) {
      const parsed = Number.parseInt(fragLine[1], 10);
      if (Number.isFinite(parsed) && parsed > 0) line = parsed;
    }
  }

  const queryIdx = rest.indexOf('?');
  if (queryIdx >= 0) rest = rest.slice(0, queryIdx);

  if (line === undefined) {
    const colonLine = /:(\d+)(?:-\d+|:\d+)?$/.exec(rest);
    if (colonLine) {
      const parsed = Number.parseInt(colonLine[1], 10);
      if (Number.isFinite(parsed) && parsed > 0) line = parsed;
      rest = rest.slice(0, colonLine.index);
    }
  }

  try {
    rest = decodeURIComponent(rest);
  } catch {
    // Malformed percent-escape: keep the raw path.
  }

  if (/^\/[A-Za-z]:\//.test(rest)) rest = rest.slice(1);
  if (!rest || rest === '/' || rest.endsWith('/')) return null;
  return { path: rest, line };
}

function renderFileRef(path: string, labelHtml: string, line?: number): string {
  const safePath = escapeHtml(path);
  const lineAttr = line ? ` data-file-line="${line}"` : '';
  return `<code class="md-file-ref" data-file-path="${safePath}"${lineAttr} role="button" tabindex="0" title="${t('open')} ${safePath}">${labelHtml}</code>`;
}

/**
 * Resolves a citation path to the canonical workspace-relative path when
 * it names a project file: an absolute path under the project root is
 * relativized, then an exact hit wins, else the shortest workspace path
 * ending in `/<path>`, else the shortest path with the same basename
 * (ties lexicographic). Absolute, `~/` and `../` paths outside the project
 * pass through untouched for the viewer read; unmatched paths are returned
 * as written so the backend error names what the agent cited.
 */
export function resolveFileCitationPath(path: string, files: readonly string[], rootPath = ''): string {
  let target = path.trim().replace(/^(\.\/)+/, '');
  if (!target) return path;
  const root = rootPath.replace(/\\/g, '/').replace(/\/+$/, '');
  if (root && target.startsWith(root + '/')) target = target.slice(root.length + 1);
  if (target.startsWith('/') || target.startsWith('~/') || target.startsWith('../') || target === '..') {
    return target;
  }
  if (files.includes(target)) return target;
  const suffix = files.filter((file) => file.endsWith('/' + target));
  const named = suffix.length ? suffix : files.filter((file) => file.split('/').pop() === target.split('/').pop());
  if (!named.length) return target;
  return [...named].sort((a, b) => a.length - b.length || a.localeCompare(b))[0];
}

/** Parses a `data-file-line` attribute value into a 1-based line number. */
export function parseFileLineAttr(value: string | undefined | null): number | undefined {
  if (!value) return undefined;
  const line = Number.parseInt(value, 10);
  return Number.isFinite(line) && line > 0 ? line : undefined;
}

const WORD_CHAR = /[A-Za-z0-9_]/;

/**
 * Underscore emphasis must not fire inside snake_case identifiers such as
 * `foo_bar_baz`: the opening marker may not follow a word character and the
 * closing marker may not be followed by one.
 */
function underscoreEmphasisOk(safe: string, offset: number, match: string, markerLength: number): boolean {
  const before = offset > 0 ? safe[offset - 1] : '';
  const after = safe[offset + match.length] || '';
  if (WORD_CHAR.test(before) || WORD_CHAR.test(after)) return false;
  const inner = match.slice(markerLength, -markerLength);
  return inner.length > 0 && !/^\s|\s$/.test(inner);
}

/**
 * Inline formatting over already-escaped text. Code spans are matched first
 * so their contents are never touched by emphasis/link rules. Escaped
 * backticks (\`) render literally and never open a code span.
 */
function renderInline(raw: string): string {
  const safe = escapeHtml(raw);
  const re =
    /(\\`)|(`[^`\n]+`)|(\*\*[^*\n]+\*\*)|(__[^\s_](?:[^\n]*?[^\s_])?__)|(~~[^~\n]+~~)|(\*[^*\n]+\*)|(_[^_\n]+_)|(\[([^\]\n]+)\]\(((?:https?|file):\/\/(?:[^\s()]|\([^\s()]*\))+)\))/g;
  return safe.replace(re, (match, escapedTick, ...rest) => {
    const offset = Number(rest[rest.length - 2]);
    if (escapedTick) return '`';
    if (match.startsWith('`')) {
      const inner = match.slice(1, -1);
      const cite = parseFileCitation(inner);
      if (cite) {
        return renderFileRef(cite.path, inner, cite.line);
      }
      return `<code>${inner}</code>`;
    }
    if (match.startsWith('**')) return `<strong>${match.slice(2, -2)}</strong>`;
    if (match.startsWith('__')) {
      if (!underscoreEmphasisOk(safe, offset, match, 2)) return match;
      return `<strong>${match.slice(2, -2)}</strong>`;
    }
    if (match.startsWith('~~')) return `<del>${match.slice(2, -2)}</del>`;
    if (match.startsWith('*')) return `<em>${match.slice(1, -1)}</em>`;
    if (match.startsWith('_')) {
      if (!underscoreEmphasisOk(safe, offset, match, 1)) return match;
      return `<em>${match.slice(1, -1)}</em>`;
    }
    const link = /^\[([^\]]+)\]\(((?:https?|file):\/\/(?:[^\s()]|\([^\s()]*\))+)\)$/.exec(match);
    if (link) {
      const url = link[2];
      if (url.startsWith('file://')) {
        const cite = parseFileUrl(unescapeHtml(url));
        if (cite) return renderFileRef(cite.path, link[1], cite.line);
        return match;
      }
      return `<a href="${url}" target="_blank" rel="noopener noreferrer">${link[1]}</a>`;
    }
    return match;
  });
}

/** Upper bounds keep streaming re-renders cheap on huge pasted blocks. */
const HIGHLIGHT_MAX_CHARS = 20000;
const HIGHLIGHT_MAX_LINES = 400;

function highlightCode(code: string, canonicalLang: string): string {
  if (canonicalLang === 'plain') return escapeHtml(code);
  const lines = code.split('\n');
  if (code.length > HIGHLIGHT_MAX_CHARS || lines.length > HIGHLIGHT_MAX_LINES) {
    return escapeHtml(code);
  }
  return lines
    .map((line) =>
      highlightLine(line, canonicalLang)
        .map((tok) => (tok.kind === 'plain' ? escapeHtml(tok.text) : `<span class="tok-${tok.kind}">${escapeHtml(tok.text)}</span>`))
        .join(''),
    )
    .join('\n');
}

function renderCodeBlock(lang: string, code: string): string {
  const label = lang ? escapeHtml(lang) : 'code';
  const canonical = normalizeHighlightLanguage(lang);
  const langAttr = canonical !== 'plain' ? ` data-lang="${canonical}"` : '';
  return (
    '<div class="md-code">' +
    `<div class="md-code-head"><span class="mono">${label}</span>` +
    `<button type="button" class="md-copy" title="${t('copyCode')}">${t('copy')}</button></div>` +
    `<pre><code${langAttr}>${highlightCode(code, canonical)}</code></pre>` +
    '</div>'
  );
}

function splitRow(line: string): string[] {
  let trimmed = line.trim();
  if (trimmed.startsWith('|')) trimmed = trimmed.slice(1);
  if (trimmed.endsWith('|')) trimmed = trimmed.slice(0, -1);
  return trimmed.split('|').map((cell) => cell.trim());
}

function isTableSeparator(line: string): boolean {
  const trimmed = line.trim();
  if (!trimmed.includes('|') || !trimmed.includes('-')) return false;
  const cells = trimmed.split('|').filter((cell) => cell.trim() !== '');
  return cells.length > 0 && cells.every((cell) => /^:?-{2,}:?$/.test(cell.trim()));
}

function renderTable(headers: string[], rows: string[][]): string {
  const head = headers.map((cell) => `<th>${renderInline(cell)}</th>`).join('');
  const body = rows
    .map((row) => {
      const cells = headers.map((_, idx) => `<td>${renderInline(row[idx] || '')}</td>`).join('');
      return `<tr>${cells}</tr>`;
    })
    .join('');
  return (
    '<div class="md-table-wrap"><table>' +
    `<thead><tr>${head}</tr></thead><tbody>${body}</tbody></table></div>`
  );
}

const FENCE_OPEN = /^\s{0,3}(`{3,}|~{3,})\s*([^`~]*)$/;
const FENCE_CLOSE = /^\s{0,3}(`{3,}|~{3,})\s*$/;
const HEADING = /^\s{0,3}(#{1,6})\s+(.*?)\s*#*\s*$/;
const HR = /^\s{0,3}([-*_])(?:\s*\1){2,}\s*$/;
const QUOTE = /^\s{0,3}>\s?/;
const UL_ITEM = /^(\s*)[-*+](\s+)(.*)$/;
const OL_ITEM = /^(\s*)(\d{1,9})[.)](\s+)(.*)$/;

interface ListItemMatch {
  ordered: boolean;
  indent: number;
  number: number;
  content: string;
  /** Column where this item's content starts (indent + marker + following spaces). */
  contentColumn: number;
}

function parseListItem(line: string): ListItemMatch | null {
  const ul = UL_ITEM.exec(line);
  if (ul) {
    return {
      ordered: false,
      indent: ul[1].length,
      number: 0,
      content: ul[3],
      contentColumn: ul[1].length + 1 + ul[2].length,
    };
  }
  const ol = OL_ITEM.exec(line);
  if (ol) {
    return {
      ordered: true,
      indent: ol[1].length,
      number: Number.parseInt(ol[2], 10),
      content: ol[4],
      contentColumn: ol[1].length + ol[2].length + 1 + ol[3].length,
    };
  }
  return null;
}

function leadingIndent(line: string): number {
  let indent = 0;
  while (indent < line.length && (line[indent] === ' ' || line[indent] === '\t')) indent += 1;
  return indent;
}

function dedent(line: string, columns: number): string {
  let strip = 0;
  while (strip < line.length && strip < columns && (line[strip] === ' ' || line[strip] === '\t')) strip += 1;
  return line.slice(strip);
}

/** Same-list items may wobble by a space of indentation; deeper means nested. */
function isSiblingItem(item: ListItemMatch, baseIndent: number, ordered: boolean): boolean {
  return item.ordered === ordered && Math.abs(item.indent - baseIndent) <= 1;
}

function renderListItem(itemLines: string[]): string {
  const html = renderBlocks(itemLines.join('\n')).join('\n').trim();
  const soleParagraph = /^<p>([\s\S]*)<\/p>$/.exec(html);
  // A greedy match over multiple paragraphs would strip the outer tags and
  // leave the markup unbalanced, so only unwrap a single paragraph.
  return soleParagraph && !soleParagraph[1].includes('</p>') ? soleParagraph[1] : html;
}

function startsBlock(lines: string[], i: number): boolean {
  const line = lines[i];
  if (!line || !line.trim()) return true;
  if (FENCE_OPEN.test(line)) return true;
  if (HEADING.test(line) || HR.test(line) || QUOTE.test(line)) return true;
  if (parseListItem(line)) return true;
  if (line.includes('|') && i + 1 < lines.length && isTableSeparator(lines[i + 1])) return true;
  return false;
}

function renderBlocks(source: string): string[] {
  const lines = String(source ?? '').replace(/\r\n?/g, '\n').split('\n');
  const out: string[] = [];
  let i = 0;

  while (i < lines.length) {
    const line = lines[i];

    if (!line.trim()) {
      i += 1;
      continue;
    }

    const fence = FENCE_OPEN.exec(line);
    if (fence) {
      const marker = fence[1][0];
      const lang = sanitizeLang((fence[2] || '').trim().split(/\s+/)[0] || '');
      const width = fence[1].length;
      const body: string[] = [];
      i += 1;
      while (i < lines.length) {
        const close = FENCE_CLOSE.exec(lines[i]);
        if (close && close[1][0] === marker && close[1].length >= width) {
          i += 1;
          break;
        }
        body.push(lines[i]);
        i += 1;
      }
      out.push(renderCodeBlock(lang, body.join('\n')));
      continue;
    }

    const heading = HEADING.exec(line);
    if (heading) {
      const level = heading[1].length;
      out.push(`<h${level}>${renderInline(heading[2])}</h${level}>`);
      i += 1;
      continue;
    }

    if (HR.test(line)) {
      out.push('<hr>');
      i += 1;
      continue;
    }

    if (QUOTE.test(line)) {
      const quoted: string[] = [];
      while (i < lines.length && QUOTE.test(lines[i])) {
        quoted.push(lines[i].replace(QUOTE, ''));
        i += 1;
      }
      out.push(`<blockquote>${quoted.map(renderInline).join('<br>')}</blockquote>`);
      continue;
    }

    if (line.includes('|') && i + 1 < lines.length && isTableSeparator(lines[i + 1])) {
      const headers = splitRow(line);
      i += 2;
      const rows: string[][] = [];
      while (i < lines.length && lines[i].trim() && lines[i].includes('|')) {
        rows.push(splitRow(lines[i]));
        i += 1;
      }
      out.push(renderTable(headers, rows));
      continue;
    }

    const firstItem = parseListItem(line);
    if (firstItem) {
      const ordered = firstItem.ordered;
      const baseIndent = firstItem.indent;
      const items: string[][] = [[firstItem.content]];
      let contentColumn = firstItem.contentColumn;
      i += 1;

      while (i < lines.length) {
        const current = lines[i];

        if (!current.trim()) {
          // A blank line does not end the list when the next line is a sibling
          // item (loose list, e.g. "1. …\n\n2. …") or belongs to the current
          // item (nested list / indented continuation after a blank).
          let nextIndex = i + 1;
          while (nextIndex < lines.length && !lines[nextIndex].trim()) nextIndex += 1;
          if (nextIndex >= lines.length) break;
          const nextItem = parseListItem(lines[nextIndex]);
          if (nextItem && isSiblingItem(nextItem, baseIndent, ordered)) {
            items.push([nextItem.content]);
            contentColumn = nextItem.contentColumn;
            i = nextIndex + 1;
            continue;
          }
          const belongsToItem = nextItem
            ? nextItem.indent > baseIndent + 1
            : leadingIndent(lines[nextIndex]) > baseIndent;
          if (!belongsToItem) break;
          items[items.length - 1].push('');
          i = nextIndex;
          continue;
        }

        const item = parseListItem(current);
        if (item && isSiblingItem(item, baseIndent, ordered)) {
          items.push([item.content]);
          contentColumn = item.contentColumn;
          i += 1;
          continue;
        }
        if (item && item.indent > baseIndent + 1) {
          // Nested list belonging to the current item.
          items[items.length - 1].push(dedent(current, contentColumn));
          i += 1;
          continue;
        }
        if (item) break;
        if (leadingIndent(current) > baseIndent) {
          // Indented continuation (extra paragraph, fenced code, …) of the item.
          items[items.length - 1].push(dedent(current, contentColumn));
          i += 1;
          continue;
        }
        if (startsBlock(lines, i)) break;
        // Lazy paragraph continuation belongs to the current item.
        items[items.length - 1].push(current);
        i += 1;
      }

      const renderedItems = items
        .map((itemLines) => {
          const task = /^\[( |x|X)\]\s+(.*)$/.exec(itemLines[0] || '');
          let checkbox = '';
          let linesForItem = itemLines;
          if (task) {
            linesForItem = [task[2], ...itemLines.slice(1)];
            checkbox = `<input type="checkbox" disabled${task[1].toLowerCase() === 'x' ? ' checked' : ''}> `;
          }
          const cls = checkbox ? ' class="md-task"' : '';
          return `<li${cls}>${checkbox}${renderListItem(linesForItem)}</li>`;
        })
        .join('');
      const startAttr = ordered && firstItem.number !== 1 ? ` start="${firstItem.number}"` : '';
      out.push(ordered ? `<ol${startAttr}>${renderedItems}</ol>` : `<ul>${renderedItems}</ul>`);
      continue;
    }

    const paragraph: string[] = [];
    while (i < lines.length && !startsBlock(lines, i)) {
      paragraph.push(lines[i]);
      i += 1;
    }
    if (paragraph.length === 0) {
      // Defensive: never loop on an unexpected block start.
      paragraph.push(line);
      i += 1;
    }
    out.push(`<p>${paragraph.map(renderInline).join('<br>')}</p>`);
  }

  return out;
}

/** Renders Markdown into an array of independent top-level HTML blocks for flicker-free streaming. */
export function renderMarkdownBlocks(source: string): string[] {
  return renderBlocks(source);
}

/** Renders Markdown to a sanitized HTML fragment. */
export function renderMarkdown(source: string): string {
  return renderBlocks(source).join('\n');
}
