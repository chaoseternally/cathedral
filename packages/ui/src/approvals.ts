import { localizeSessionTitle, t } from './i18n/index.ts';
import type { AcpChildSnapshot, PendingApproval, Session, SubagentTask } from './types';

/**
 * UI-side lifecycle of one permission request. The daemon owns the queue and
 * the authorization decision; this only mirrors what the runtime reported so
 * the conversation can show waiting, resolution and the following execution
 * without ever inventing a successful approval.
 */
export type ApprovalPhase =
  | 'pending'
  | 'submitting'
  | 'approved'
  | 'denied'
  | 'expired'
  | 'cancelled'
  | 'executing'
  | 'completed'
  | 'failed';

export interface ApprovalEntry extends PendingApproval {
  phase: ApprovalPhase;
  resolved_at?: string;
  /** `user`, `timeout` or `cancelled` when the daemon said why it closed. */
  reason?: string;
  /** Last local/transport error; cleared by a successful transition. */
  error?: string;
  /** Which button the in-flight submission came from. */
  submitted_allow?: boolean;
}

export type ApprovalTone = 'neutral' | 'accent' | 'ok' | 'warn' | 'err' | 'info';

export interface ApprovalStatusView {
  label: string;
  tone: ApprovalTone;
}

export interface ApprovalAgent {
  name: string;
  kind: 'main' | 'subagent' | 'unknown';
  /** Chat session the request belongs to (the parent for a subagent). */
  sessionId: string;
  sessionTitle: string;
}

export interface ToolPhaseEvent {
  session_id?: string;
  tool?: string;
  detail?: string;
  status?: string;
}

const ACTIVE_PHASES: readonly ApprovalPhase[] = ['pending', 'submitting'];

export function isApprovalActive(entry: ApprovalEntry): boolean {
  return ACTIVE_PHASES.includes(entry.phase);
}

export function isApprovalWaiting(entry: ApprovalEntry): boolean {
  return entry.phase === 'pending';
}

export function pendingApprovals(list: readonly ApprovalEntry[]): ApprovalEntry[] {
  return list.filter(isApprovalActive);
}

export function pendingApprovalCount(list: readonly ApprovalEntry[]): number {
  return list.reduce((count, entry) => (isApprovalActive(entry) ? count + 1 : count), 0);
}

/** Request metadata never overwrites a phase the UI already observed. */
export function upsertApproval(
  list: readonly ApprovalEntry[],
  approval: PendingApproval,
): ApprovalEntry[] {
  const existing = list.find((entry) => entry.id === approval.id);
  if (!existing) return [...list, { ...approval, phase: 'pending' }];
  return list.map((entry) =>
    entry.id === approval.id
      ? {
          ...approval,
          phase: entry.phase,
          resolved_at: entry.resolved_at,
          reason: entry.reason,
          error: entry.error,
        }
      : entry,
  );
}

export function markApprovalSubmitting(
  list: readonly ApprovalEntry[],
  id: string,
  allow = true,
): ApprovalEntry[] {
  return list.map((entry) =>
    entry.id === id && entry.phase === 'pending'
      ? { ...entry, phase: 'submitting', submitted_allow: allow, error: undefined }
      : entry,
  );
}

/**
 * Applies a daemon resolution. Only a request that is still waiting can move;
 * a duplicate or late event keeps the state already shown.
 */
export function resolveApproval(
  list: readonly ApprovalEntry[],
  id: string,
  allow: boolean,
  reason = 'user',
  now = new Date().toISOString(),
): ApprovalEntry[] {
  return list.map((entry) => {
    if (entry.id !== id || !isApprovalActive(entry)) return entry;
    const phase: ApprovalPhase =
      reason === 'timeout'
        ? 'expired'
        : reason === 'cancelled'
          ? 'cancelled'
          : allow
            ? 'approved'
            : 'denied';
    return { ...entry, phase, reason, resolved_at: now, error: undefined, submitted_allow: undefined };
  });
}

/**
 * A failed POST leaves the request actionable again: the daemon still has it
 * unless the error says it was already resolved.
 */
export function failApprovalSubmission(
  list: readonly ApprovalEntry[],
  id: string,
  message: string,
  stale = false,
): ApprovalEntry[] {
  return list.map((entry) => {
    if (entry.id !== id || entry.phase !== 'submitting') return entry;
    return {
      ...entry,
      phase: stale ? 'expired' : 'pending',
      reason: stale ? 'stale' : entry.reason,
      resolved_at: stale ? new Date().toISOString() : entry.resolved_at,
      error: message,
      submitted_allow: undefined,
    };
  });
}

function matchesTool(entry: ApprovalEntry, event: ToolPhaseEvent): boolean {
  if (entry.session_id && event.session_id && entry.session_id !== event.session_id) return false;
  if (entry.tool && event.tool && entry.tool !== event.tool) return false;
  if (entry.detail && event.detail && entry.detail !== event.detail) return false;
  return true;
}

function lastMatchingIndex(
  list: readonly ApprovalEntry[],
  event: ToolPhaseEvent,
  phases: readonly ApprovalPhase[],
): number {
  for (let index = list.length - 1; index >= 0; index -= 1) {
    const entry = list[index];
    if (phases.includes(entry.phase) && matchesTool(entry, event)) return index;
  }
  return -1;
}

/** The approved request whose tool is now running becomes `executing`. */
export function markToolStarted(
  list: readonly ApprovalEntry[],
  event: ToolPhaseEvent,
): ApprovalEntry[] {
  const index = lastMatchingIndex(list, event, ['approved', 'submitting']);
  if (index < 0) return [...list];
  return list.map((entry, i) => (i === index ? { ...entry, phase: 'executing' } : entry));
}

/** The matching execution settles as completed, cancelled or failed. */
export function markToolFinished(
  list: readonly ApprovalEntry[],
  event: ToolPhaseEvent,
): ApprovalEntry[] {
  const index = lastMatchingIndex(list, event, ['executing', 'approved', 'submitting']);
  if (index < 0) return [...list];
  const status = (event.status || '').toLowerCase();
  const phase: ApprovalPhase =
    status === 'cancelled' || status === 'canceled'
      ? 'cancelled'
      : status === 'ok' || status === 'success' || status === 'completed' || status === 'done'
        ? 'completed'
        : 'failed';
  return list.map((entry, i) =>
    i === index
      ? {
          ...entry,
          phase,
          resolved_at: entry.resolved_at || new Date().toISOString(),
          error: phase === 'failed' ? entry.error || t('toolFailed') : undefined,
        }
      : entry,
  );
}

/**
 * Reconciles a reconnect with the daemon's live queue: requests missing from
 * the server are stale, and a server row the UI thought was resolved wins
 * because the daemon only removes a row after accepting the decision.
 */
export function reconcileApprovals(
  local: readonly ApprovalEntry[],
  server: readonly PendingApproval[],
  now = new Date().toISOString(),
): ApprovalEntry[] {
  const serverIds = new Set(server.map((entry) => entry.id));
  const reconciled = local.map((entry) => {
    if (serverIds.has(entry.id)) {
      if (isApprovalActive(entry)) return entry;
      return { ...entry, phase: 'pending' as const, resolved_at: undefined, reason: undefined, error: undefined, submitted_allow: undefined };
    }
    if (entry.phase !== 'pending') return entry;
    return {
      ...entry,
      phase: 'expired' as const,
      reason: 'stale',
      resolved_at: now,
      error: t('requestIsNoLongerActive'),
    };
  });
  return server.reduce(upsertApproval, reconciled);
}

/** Keeps every live request and only the newest resolved ones. */
export function pruneApprovals(list: readonly ApprovalEntry[], maxResolved = 40): ApprovalEntry[] {
  const resolved = list.filter((entry) => !isApprovalActive(entry));
  if (resolved.length <= maxResolved) return [...list];
  const keep = new Set(resolved.slice(resolved.length - maxResolved).map((entry) => entry.id));
  return list.filter((entry) => isApprovalActive(entry) || keep.has(entry.id));
}

/**
 * A subagent approval carries the subagent task id as its session id, so it
 * belongs to the parent chat that launched the task.
 */
export function approvalBelongsToSession(
  entry: ApprovalEntry,
  sessionId: string,
  tasks: readonly SubagentTask[],
  acpChildren?: readonly AcpChildSnapshot[],
): boolean {
  if (!entry.session_id) return true;
  if (entry.session_id === sessionId) return true;
  const task = tasks.find((item) => item.id === entry.session_id);
  if (task?.session_id === sessionId) return true;
  if (acpChildren?.some((child) => child.id === entry.session_id)) return true;
  return false;
}

export function approvalAgentFor(
  entry: ApprovalEntry,
  sessions: readonly Session[],
  tasks: readonly SubagentTask[],
  acpChildren?: readonly AcpChildSnapshot[],
): ApprovalAgent {
  const task = tasks.find((item) => item.id === entry.session_id);
  if (task) {
    const parent = sessions.find((session) => session.id === task.session_id);
    return {
      name: (task.role_snapshot?.name || '').trim() || t('subagentName'),
      kind: 'subagent',
      sessionId: task.session_id,
      sessionTitle: parent?.title || t('anotherChat'),
    };
  }
  const acpChild = acpChildren?.find((child) => child.id === entry.session_id);
  if (acpChild) {
    return {
      name: (acpChild.title || acpChild.agent || t('acpSubagent')).trim(),
      kind: 'subagent',
      sessionId: acpChild.id,
      sessionTitle: '',
    };
  }
  const session = sessions.find((item) => item.id === entry.session_id);
  if (session) {
    return { name: 'Cathedral', kind: 'main', sessionId: session.id, sessionTitle: localizeSessionTitle(session.title) };
  }
  return {
    name: 'Cathedral',
    kind: entry.session_id ? 'unknown' : 'main',
    sessionId: entry.session_id,
    sessionTitle: '',
  };
}

const EFFECT_TITLES: Record<string, string> = {
  get shell() { return t('commandApproval'); },
  get fs_read() { return t('readApproval'); },
  get fs_write() { return t('writeApproval'); },
  get net() { return t('networkApproval'); },
  get mcp() { return t('mcpApproval'); },
  get subagent() { return t('subagentApproval'); },
  get acp() { return t('acpApproval'); },
};

export function approvalTitle(entry: ApprovalEntry): string {
  return EFFECT_TITLES[entry.effect] || (entry.tool ? `${t('confirmation')} ${entry.tool}` : t('requestApproval'));
}

/** Contextual uppercase label above the request detail. */
export function approvalPreviewLabel(entry: ApprovalEntry): string {
  if (isCommandApproval(entry)) return 'COMMAND';
  switch (entry.effect) {
    case 'fs_read':
    case 'fs_write':
      return 'PATH';
    case 'net':
      return 'URL';
    case 'mcp':
    case 'acp':
      return 'TOOL';
    case 'subagent':
      return 'ROLE';
    default:
      return 'DETAIL';
  }
}

/** Shell commands deserve a code block; other details are plain text. */
export function isCommandApproval(entry: ApprovalEntry): boolean {
  const tool = (entry.tool || '').toLowerCase();
  return entry.effect === 'shell' || tool === 'shell' || tool === 'bash' || tool === 'execute';
}

export function approvalStatus(entry: ApprovalEntry): ApprovalStatusView {
  switch (entry.phase) {
    case 'pending':
      return { label: t('awaitingDecision'), tone: 'warn' };
    case 'submitting':
      return { label: t('sending'), tone: 'warn' };
    case 'approved':
      return { label: t('allowed'), tone: 'ok' };
    case 'denied':
      return { label: t('denied'), tone: 'err' };
    case 'expired':
      return { label: t('expired'), tone: 'neutral' };
    case 'cancelled':
      return { label: t('cancelledStatus'), tone: 'neutral' };
    case 'executing':
      return { label: t('runningProgress'), tone: 'accent' };
    case 'completed':
      return { label: t('completed'), tone: 'ok' };
    case 'failed':
      return { label: t('executionFailed'), tone: 'err' };
    default:
      return { label: entry.phase, tone: 'neutral' };
  }
}

export function canResolveApproval(entry: ApprovalEntry): boolean {
  return entry.phase === 'pending';
}
