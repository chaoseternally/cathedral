/**
 * Pure helpers behind the composer's `/` palette and the skill chips. They only
 * describe text edits and ranking; discovery and skill content stay on the
 * daemon, so a chip always names a skill the backend will resolve.
 */

export type SlashEntryKind = 'skill' | 'prompt';

/** One row of the merged `/` palette: a skill or a prompt command. */
export interface SlashEntry {
  kind: SlashEntryKind;
  name: string;
  description: string;
  /** Skill root (`global` | `agents` | `project`) or prompt template source. */
  source: string;
  /** `SKILL.md` path for skills; empty for prompt templates. */
  location?: string;
}

export interface SlashRange {
  /** Index of the `/` that opens the palette (always a line start). */
  start: number;
  /** End of the token (exclusive); whitespace is not part of it. */
  end: number;
  /** Text between `/` and the caret. */
  query: string;
}

/**
 * Finds the `/query` token the caret is inside. `/` opens the palette only at
 * the start of a line, so a path (`src/foo/bar`) or a URL (`https://…`) typed
 * mid-sentence never turns into a command.
 */
export function activeSlash(text: string, caret: number): SlashRange | null {
  if (caret <= 0 || caret > text.length) return null;
  const lineStart = text.lastIndexOf('\n', caret - 1) + 1;
  if (text[lineStart] !== '/') return null;
  const query = text.slice(lineStart + 1, caret);
  if (/\s/.test(query)) return null;
  let end = caret;
  while (end < text.length && !/\s/.test(text[end])) end += 1;
  return { start: lineStart, end, query };
}

/** Removes a `/query` token, leaving the rest of the draft untouched. */
export function removeSlashToken(
  text: string,
  range: SlashRange,
): { text: string; caret: number } {
  const before = text.slice(0, range.start);
  const after = text.slice(range.end);
  // A token alone on its line takes the trailing newline with it, so picking a
  // skill never leaves an empty first line behind.
  const trimmed = after.startsWith('\n') && before.trim() === '' ? after.slice(1) : after;
  return { text: before + trimmed, caret: before.length };
}

const BADGE_FALLBACK = 'local';

/** The right-aligned badge of a skill row or chip. */
export function slashSourceBadge(entry: SlashEntry): string {
  const source = entry.source.trim().toLowerCase();
  return source || BADGE_FALLBACK;
}

function subsequenceScore(haystack: string, needle: string): number {
  let cursor = 0;
  let score = 0;
  for (const char of needle) {
    const hit = haystack.indexOf(char, cursor);
    if (hit === -1) return -1;
    score += 8 - Math.min(hit - cursor, 6);
    cursor = hit + 1;
  }
  return score - Math.max(0, haystack.length - needle.length);
}

function scoreEntry(entry: SlashEntry, needle: string): number {
  const name = entry.name.toLowerCase();
  const description = entry.description.toLowerCase();
  let score = -1;
  if (name === needle) score = 2000;
  else if (name.startsWith(needle)) score = 1600 - name.length;
  else if (name.includes(needle)) score = 1200 - Math.max(0, name.indexOf(needle));
  else if (description.includes(needle)) score = 800 - Math.max(0, description.indexOf(needle));
  else {
    const fuzzy = subsequenceScore(name, needle);
    if (fuzzy >= 0) score = 400 + fuzzy;
  }
  // Skills first on a tie: the palette is primarily a skill picker, prompts are
  // the compatibility path for `/name args` templates.
  if (score >= 0 && entry.kind === 'skill') score += 1;
  return score;
}

/**
 * Ranks skills and prompt commands into one list. An empty query lists every
 * skill first, then the prompt commands, both alphabetically.
 */
export function rankSlashEntries(
  entries: readonly SlashEntry[],
  query: string,
  limit = Infinity,
): SlashEntry[] {
  const needle = query.trim().toLowerCase();
  if (!needle) {
    const sorted = [...entries].sort(
      (a, b) =>
        (a.kind === b.kind ? 0 : a.kind === 'skill' ? -1 : 1) ||
        a.name.localeCompare(b.name),
    );
    return Number.isFinite(limit) && limit >= 0 ? sorted.slice(0, limit) : sorted;
  }
  const scored: { entry: SlashEntry; score: number }[] = [];
  for (const entry of entries) {
    const score = scoreEntry(entry, needle);
    if (score >= 0) scored.push({ entry, score });
  }
  scored.sort(
    (a, b) =>
      b.score - a.score ||
      a.entry.name.length - b.entry.name.length ||
      a.entry.name.localeCompare(b.entry.name),
  );
  const ranked = scored.map((row) => row.entry);
  return Number.isFinite(limit) && limit >= 0 ? ranked.slice(0, limit) : ranked;
}

/**
 * The rows the palette may show for one token. Prompt templates expand into a
 * whole message on submit, so they are offered only when `/` starts the draft;
 * a `/` on a later line picks skills, which are turn-level instructions.
 */
export function availableEntries(
  entries: readonly SlashEntry[],
  range: SlashRange | null,
): SlashEntry[] {
  if (!range) return [];
  if (range.start === 0) return [...entries];
  return entries.filter((entry) => entry.kind === 'skill');
}

/** Appends one skill name, deduplicated by name and preserving attachment order. */
export function attachSkill(attached: readonly string[], name: string): string[] {
  const value = name.trim();
  if (!value || attached.includes(value)) return [...attached];
  return [...attached, value];
}

export function detachSkill(attached: readonly string[], name: string): string[] {
  return attached.filter((entry) => entry !== name);
}

/** Toggles one skill chip: selecting an attached skill removes it. */
export function toggleSkill(attached: readonly string[], name: string): string[] {
  return attached.includes(name.trim()) ? detachSkill(attached, name) : attachSkill(attached, name);
}

/**
 * Attached skills that discovery no longer reports (deleted or renamed on
 * disk). The chip stays but is marked, and the send is refused by the daemon.
 */
export function missingSkillNames(
  attached: readonly string[],
  known: readonly SlashEntry[],
): string[] {
  const names = new Set(known.filter((entry) => entry.kind === 'skill').map((entry) => entry.name));
  return attached.filter((name) => !names.has(name));
}

/** The chip text of one attached skill. */
export function skillChipLabel(name: string): string {
  return `Skill: ${name}`;
}

/**
 * Turns discovered skills and prompt commands into one palette list. Agent
 * commands (advertised by an ACP agent for one session) join as prompts with
 * source `agent`; an agent command whose name a skill or prompt already owns
 * (case-insensitive) loses, so the existing entry keeps its behaviour.
 */
export function slashEntries(
  skills: readonly { name: string; description: string; source: string; location: string }[],
  prompts: readonly { name: string; description: string; source: string }[],
  agentCommands: readonly { name: string; description: string }[] = [],
): SlashEntry[] {
  const entries: SlashEntry[] = [
    ...skills.map((skill) => ({
      kind: 'skill' as const,
      name: skill.name,
      description: skill.description,
      source: skill.source,
      location: skill.location,
    })),
    ...prompts.map((prompt) => ({
      kind: 'prompt' as const,
      name: prompt.name,
      description: prompt.description,
      source: prompt.source,
    })),
  ];
  const taken = new Set(entries.map((entry) => entry.name.trim().toLowerCase()));
  for (const command of agentCommands) {
    const key = (command.name || '').trim().toLowerCase();
    if (!key || taken.has(key)) continue;
    taken.add(key);
    entries.push({
      kind: 'prompt' as const,
      name: command.name,
      description: command.description,
      source: 'agent',
    });
  }
  return entries;
}
