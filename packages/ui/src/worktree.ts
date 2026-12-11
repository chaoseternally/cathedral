import type { Session, WorktreeActionResult, WorktreeStatus } from './types';

/** True when the session runs in an isolated git worktree. */
export function isWorktreeSession(session: Session | null | undefined): boolean {
  return Boolean(session?.worktree_path || session?.worktree_branch);
}

/** The session with every worktree field cleared (after a discard). */
export function withoutWorktree(session: Session): Session {
  return {
    ...session,
    workspace: session.source_workspace || session.workspace,
    worktree_path: '',
    worktree_branch: '',
    base_branch: '',
    source_workspace: '',
  };
}

/** Enabling after creation is only offered before the first message. */
export function canEnableWorktree(session: Session | null | undefined): boolean {
  if (!session || isWorktreeSession(session)) return false;
  return !session.active_head_id;
}

function pluralRu(n: number, forms: [string, string, string]): string {
  const mod10 = n % 10;
  const mod100 = n % 100;
  if (mod10 === 1 && mod100 !== 11) return forms[0];
  if (mod10 >= 2 && mod10 <= 4 && (mod100 < 10 || mod100 >= 20)) return forms[1];
  return forms[2];
}

/** Compact header label: dirty files and ahead commits against the base. */
export function worktreeStatusLabel(status: WorktreeStatus | null | undefined): string {
  if (!status?.enabled) return '';
  const parts: string[] = [];
  if (status.dirty_files > 0) {
    parts.push(
      `${status.dirty_files} ${pluralRu(status.dirty_files, ['файл', 'файла', 'файлов'])} измен.` ,
    );
  }
  if (status.ahead_commits > 0) {
    parts.push(
      `${status.ahead_commits} ${pluralRu(status.ahead_commits, ['коммит', 'коммита', 'коммитов'])}`,
    );
  }
  const base = status.base_branch ? ` → ${status.base_branch}` : '';
  return (parts.length ? parts.join(' · ') : 'чисто') + base;
}

/** Discard without force would lose uncommitted or unmerged work. */
export function discardNeedsForce(status: WorktreeStatus | null | undefined): boolean {
  return Boolean(status && (status.dirty_files > 0 || status.ahead_commits > 0));
}

export interface MergeFormState {
  strategy: 'merge' | 'squash';
  commitMessage: string;
  autoCommit: boolean;
}

export interface MergePayload {
  strategy: 'merge' | 'squash';
  commit_message?: string;
  auto_commit: boolean;
}

/** The exact merge request body; empty fields are omitted, never blank. */
export function buildMergePayload(form: MergeFormState): MergePayload {
  const message = form.commitMessage.trim();
  return {
    strategy: form.strategy,
    ...(message ? { commit_message: message } : {}),
    auto_commit: form.autoCommit,
  };
}

/** Parse a structured 409 body out of a jsonFetch failure message. */
export function parseWorktreeActionError(err: unknown): WorktreeActionResult | null {
  const raw = err instanceof Error ? err.message : String(err);
  const brace = raw.indexOf('{');
  if (brace < 0) return null;
  try {
    const parsed = JSON.parse(raw.slice(brace)) as Partial<WorktreeActionResult>;
    if (typeof parsed.ok !== 'boolean') return null;
    return {
      ok: parsed.ok,
      message: typeof parsed.message === 'string' ? parsed.message : '',
      dirty: Boolean(parsed.dirty),
      dirty_files: Number(parsed.dirty_files ?? 0),
      ahead_commits: Number(parsed.ahead_commits ?? 0),
      source_dirty_files: Number(parsed.source_dirty_files ?? 0),
      conflict_files: Array.isArray(parsed.conflict_files) ? parsed.conflict_files : [],
      conflicts_hint: typeof parsed.conflicts_hint === 'string' ? parsed.conflicts_hint : null,
      requires_force: Boolean(parsed.requires_force),
    };
  } catch {
    return null;
  }
}

/** Branch options for the base picker; the current branch comes first. */
export function branchOptions(branches: string[], current: string): string[] {
  const rest = branches.filter((b) => b !== current);
  return current ? [current, ...rest] : rest;
}
