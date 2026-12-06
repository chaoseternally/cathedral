/**
 * Pure helpers behind the composer's @ mentions and attachments. They only
 * describe text edits and resource lookup; the daemon's workspace listing is
 * the source of truth, so a mention is always a real workspace path.
 */

export type ResourceKind = 'file' | 'dir';

export interface ComposerResource {
  path: string;
  name: string;
  kind: ResourceKind;
}

export interface MentionRange {
  /** Index of the `@` that starts the token. */
  start: number;
  /** End of the token (exclusive); whitespace is not part of it. */
  end: number;
  /** Text between `@` and the caret. */
  query: string;
}

export interface ExtractedMention {
  resource: ComposerResource;
  start: number;
  end: number;
}

const MENTION_BOUNDARY = /[\s([{"'`]/;

/** Normalizes a workspace-relative path without ever escaping the root. */
export function cleanResourcePath(raw: string): string {
  const path = raw
    .trim()
    .replace(/\\/g, '/')
    .replace(/\/+/g, '/')
    .replace(/^\.\//, '')
    .replace(/^\/+/, '');
  return path.replace(/\/+$/, '');
}

/** Builds file and folder targets from the daemon's flat workspace file list. */
export function resourceTargets(files: readonly string[]): ComposerResource[] {
  const fileSet = new Set<string>();
  const dirSet = new Set<string>();
  for (const raw of files) {
    const path = cleanResourcePath(raw);
    if (!path) continue;
    fileSet.add(path);
    const parts = path.split('/');
    for (let index = 1; index < parts.length; index += 1) {
      dirSet.add(parts.slice(0, index).join('/'));
    }
  }
  const targets: ComposerResource[] = [];
  for (const path of fileSet) {
    targets.push({ path, name: path.slice(path.lastIndexOf('/') + 1), kind: 'file' });
  }
  for (const path of dirSet) {
    targets.push({ path, name: path.slice(path.lastIndexOf('/') + 1), kind: 'dir' });
  }
  return targets;
}

/**
 * Finds the `@…` token the caret is inside. A token must start at a boundary
 * so `mail@example.com` never opens the picker.
 */
export function activeMention(text: string, caret: number): MentionRange | null {
  if (caret <= 0 || caret > text.length) return null;
  const at = text.lastIndexOf('@', caret - 1);
  if (at === -1) return null;
  if (at > 0 && !MENTION_BOUNDARY.test(text[at - 1])) return null;
  const query = text.slice(at + 1, caret);
  if (/[\s]/.test(query)) return null;
  let end = caret;
  while (end < text.length && !/\s/.test(text[end])) end += 1;
  return { start: at, end, query };
}

/** Replaces a mention token with `@path` and returns the next caret offset. */
export function insertMention(
  text: string,
  range: MentionRange,
  path: string,
): { text: string; caret: number } {
  const tail = text.slice(range.end);
  const needsSpace = tail.length === 0 || !/^[\s]/.test(tail);
  const insertion = '@' + path + (needsSpace ? ' ' : '');
  return {
    text: text.slice(0, range.start) + insertion + tail,
    caret: range.start + insertion.length,
  };
}

const MENTION_TRAILING = /[\s.,;:!?)\]}'"`]/;

/**
 * The longest known path starting right after `@`, so file names with spaces
 * and paths that are prefixes of one another still resolve correctly.
 */
function knownMentionAt(
  text: string,
  at: number,
  known: ReadonlyMap<string, ComposerResource>,
): ExtractedMention | null {
  let best: ExtractedMention | null = null;
  for (const [path, resource] of known) {
    if (!text.startsWith(path, at + 1)) continue;
    const end = at + 1 + path.length;
    if (end < text.length && !MENTION_TRAILING.test(text[end])) continue;
    if (!best || path.length > best.end - best.start - 1) {
      best = { resource, start: at, end };
    }
  }
  return best;
}

/** Returns one entry per referenced path, in first-occurrence order. */
export function extractMentions(
  text: string,
  known: ReadonlyMap<string, ComposerResource>,
): ExtractedMention[] {
  const found: ExtractedMention[] = [];
  const seen = new Set<string>();
  let at = text.indexOf('@');
  while (at !== -1) {
    if (at > 0 && !MENTION_BOUNDARY.test(text[at - 1])) {
      at = text.indexOf('@', at + 1);
      continue;
    }
    const hit = knownMentionAt(text, at, known);
    if (!hit) {
      at = text.indexOf('@', at + 1);
      continue;
    }
    if (!seen.has(hit.resource.path)) {
      seen.add(hit.resource.path);
      found.push(hit);
    }
    at = text.indexOf('@', hit.end);
  }
  return found;
}

function subsequenceScore(haystack: string, needle: string): number {
  let cursor = 0;
  let streak = 0;
  let score = 0;
  for (const char of needle) {
    const hit = haystack.indexOf(char, cursor);
    if (hit === -1) return -1;
    streak = hit === cursor ? streak + 1 : 0;
    score += 10 + streak * 3 - Math.min(hit - cursor, 8);
    cursor = hit + 1;
  }
  return score - Math.max(0, haystack.length - needle.length);
}

/**
 * Fuzzy ranking over path and file/folder name. Exact prefix matches win,
 * then substring matches, then subsequences. Empty queries list files first.
 */
export function rankResources(
  resources: readonly ComposerResource[],
  query: string,
  limit = 10,
): ComposerResource[] {
  const needle = query.trim().toLowerCase();
  if (!needle) {
    return [...resources]
      .sort(
        (a, b) =>
          a.path.length - b.path.length ||
          (a.kind === b.kind ? 0 : a.kind === 'file' ? -1 : 1) ||
          a.path.localeCompare(b.path),
      )
      .slice(0, limit);
  }
  const scored: { resource: ComposerResource; score: number }[] = [];
  for (const resource of resources) {
    const path = resource.path.toLowerCase();
    const name = resource.name.toLowerCase();
    let score = -1;
    if (path === needle) score = 2000;
    else if (path.startsWith(needle)) score = 1600 - path.length;
    else if (name.startsWith(needle)) score = 1500 - name.length;
    else if (path.includes(needle)) score = 1200 - Math.max(0, path.indexOf(needle));
    else if (name.includes(needle)) score = 1100 - Math.max(0, name.indexOf(needle));
    else {
      const subsequence = subsequenceScore(path, needle);
      if (subsequence >= 0) score = 400 + subsequence;
    }
    if (score >= 0) scored.push({ resource, score });
  }
  scored.sort(
    (a, b) =>
      b.score - a.score ||
      a.resource.path.length - b.resource.path.length ||
      a.resource.path.localeCompare(b.resource.path),
  );
  return scored.slice(0, limit).map((entry) => entry.resource);
}

/** Strips quoting, file:// prefixes and the project root from a dropped path. */
export function normalizeDroppedPath(raw: string, rootPath = ''): string {
  let path = raw.trim().replace(/^["'`]+|["'`]+$/g, '').replace(/\\/g, '/');
  if (!path) return '';
  if (path.startsWith('file://')) {
    try {
      path = decodeURIComponent(new URL(path).pathname);
    } catch {
      path = path.slice('file://'.length);
    }
  }
  const root = rootPath.replace(/\\/g, '/').replace(/\/+$/, '');
  if (path.startsWith('/')) {
    if (root && path.startsWith(root + '/')) path = path.slice(root.length + 1);
    else return '';
  }
  path = path.replace(/^\.\//, '').replace(/\/+/g, '/').replace(/^\/+/, '').replace(/\/+$/, '');
  return path;
}

/**
 * Matches one dropped path against the workspace. An absolute path may be
 * relative to the project root; a bare file name is accepted only when it is
 * unambiguous.
 */
export function matchDroppedResource(
  resources: readonly ComposerResource[],
  raw: string,
  rootPath = '',
): ComposerResource | null {
  const path = normalizeDroppedPath(raw, rootPath);
  if (!path) return null;
  const exact = resources.find((resource) => resource.path === path);
  if (exact) return exact;
  if (path.includes('/')) return null;
  const byName = resources.filter((resource) => resource.name === path);
  return byName.length === 1 ? byName[0] : null;
}
