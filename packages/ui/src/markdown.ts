/**
 * Lightweight, dependency-free Markdown -> HTML renderer for chat replies.
 *
 * Everything is escaped before any formatting is applied; raw HTML is never
 * passed through and links are restricted to http(s) URLs, so the resulting
 * string is safe for `v-html`. Kept tiny on purpose (T440-friendly).
 */

const ESCAPES: Record<string, string> = {
  '&': '&amp;',
  '<': '&lt;',
  '>': '&gt;',
  '"': '&quot;',
  "'": '&#39;',
};

export function escapeHtml(raw: string): string {
  return raw.replace(/[&<>"']/g, (ch) => ESCAPES[ch] || ch);
}

function sanitizeLang(lang: string): string {
  return lang.replace(/[^\w+#.-]/g, '').slice(0, 32);
}

/**
 * Inline formatting over already-escaped text. Code spans are matched first
 * so their contents are never touched by emphasis/link rules.
 */
function renderInline(raw: string): string {
  const safe = escapeHtml(raw);
  const re = /(`[^`\n]+`)|(\*\*[^*\n]+\*\*)|(~~[^~\n]+~~)|(\*[^*\n]+\*)|(\[([^\]\n]+)\]\((https?:\/\/(?:[^\s()]|\([^\s()]*\))+)\))/g;
  return safe.replace(re, (match) => {
    if (match.startsWith('`')) return `<code>${match.slice(1, -1)}</code>`;
    if (match.startsWith('**')) return `<strong>${match.slice(2, -2)}</strong>`;
    if (match.startsWith('~~')) return `<del>${match.slice(2, -2)}</del>`;
    if (match.startsWith('*')) return `<em>${match.slice(1, -1)}</em>`;
    const link = /^\[([^\]]+)\]\((https?:\/\/(?:[^\s()]|\([^\s()]*\))+)\)$/.exec(match);
    if (link) {
      return `<a href="${link[2]}" target="_blank" rel="noopener noreferrer">${link[1]}</a>`;
    }
    return match;
  });
}

function renderCodeBlock(lang: string, code: string): string {
  const label = lang ? escapeHtml(lang) : 'code';
  return (
    '<div class="md-code">' +
    `<div class="md-code-head"><span class="mono">${label}</span>` +
    '<button type="button" class="md-copy" title="Копировать код">Копировать</button></div>' +
    `<pre><code>${escapeHtml(code)}</code></pre>` +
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
const UL = /^\s{0,3}[-*+]\s+(.*)$/;
const OL = /^\s{0,3}\d{1,9}[.)]\s+(.*)$/;

function startsBlock(lines: string[], i: number): boolean {
  const line = lines[i];
  if (!line || !line.trim()) return true;
  if (FENCE_OPEN.test(line)) return true;
  if (HEADING.test(line) || HR.test(line) || QUOTE.test(line)) return true;
  if (UL.test(line) || OL.test(line)) return true;
  if (line.includes('|') && i + 1 < lines.length && isTableSeparator(lines[i + 1])) return true;
  return false;
}

function renderBlocks(source: string): string {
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

    const orderedMatch = OL.exec(line);
    const unorderedMatch = orderedMatch ? null : UL.exec(line);
    if (orderedMatch || unorderedMatch) {
      const ordered = Boolean(orderedMatch);
      const items: string[] = [];
      while (i < lines.length) {
        const match = ordered ? OL.exec(lines[i]) : UL.exec(lines[i]);
        if (!match) break;
        items.push(`<li>${renderInline(match[1])}</li>`);
        i += 1;
      }
      out.push(ordered ? `<ol>${items.join('')}</ol>` : `<ul>${items.join('')}</ul>`);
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

  return out.join('\n');
}

/** Renders Markdown to a sanitized HTML fragment. */
export function renderMarkdown(source: string): string {
  return renderBlocks(source);
}
