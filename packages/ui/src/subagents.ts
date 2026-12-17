import { t } from './i18n/index.ts';
import { executionStatus, formatDuration } from './panes/execution/toolMeta.ts';
import type { SubagentTask } from './types';

export interface SubagentCounts {
  active: number;
  running: number;
  queued: number;
  finished: number;
  failed: number;
}

/** Queued and running runs are the ones the user is waiting on. */
export function isSubagentActive(status: string): boolean {
  const state = executionStatus(status).state;
  return state === 'queued' || state === 'running';
}

export function countSubagents(tasks: readonly SubagentTask[]): SubagentCounts {
  let running = 0;
  let queued = 0;
  let failed = 0;
  for (const task of tasks) {
    if (task.status === 'running') running += 1;
    else if (task.status === 'queued') queued += 1;
    if (task.status === 'failed') failed += 1;
  }
  return {
    active: running + queued,
    running,
    queued,
    finished: tasks.length - running - queued,
    failed,
  };
}

function timestamp(value?: string): number {
  if (!value) return 0;
  const parsed = Date.parse(value);
  return Number.isFinite(parsed) ? parsed : 0;
}

/** Active runs first (running before queued), then the newest finished ones. */
export function sortSubagents(tasks: readonly SubagentTask[]): SubagentTask[] {
  return [...tasks].sort((a, b) => {
    const aActive = isSubagentActive(a.status);
    const bActive = isSubagentActive(b.status);
    if (aActive !== bActive) return aActive ? -1 : 1;
    if (aActive) {
      const aRank = a.status === 'running' ? 0 : 1;
      const bRank = b.status === 'running' ? 0 : 1;
      if (aRank !== bRank) return aRank - bRank;
    }
    const byTime = (timestamp(b.finished_at) || timestamp(b.created_at)) - (timestamp(a.finished_at) || timestamp(a.created_at));
    return byTime !== 0 ? byTime : a.id.localeCompare(b.id);
  });
}

export function subagentStartedAt(task: SubagentTask): number {
  return timestamp(task.started_at) || timestamp(task.created_at);
}

/** Run time only: queue wait is excluded once a task has started. */
export function subagentDurationMs(task: SubagentTask, now = Date.now()): number {
  const start = subagentStartedAt(task);
  if (!start) return 0;
  const end = timestamp(task.finished_at) || now;
  return Math.max(0, end - start);
}

export function subagentWaitMs(task: SubagentTask, now = Date.now()): number {
  const created = timestamp(task.created_at);
  return created ? Math.max(0, now - created) : 0;
}

export function subagentDurationLabel(task: SubagentTask, now = Date.now()): string {
  const ms = task.status === 'queued' ? subagentWaitMs(task, now) : subagentDurationMs(task, now);
  return formatDuration(ms);
}

export function subagentName(task: SubagentTask): string {
  return (task.role_snapshot?.name || '').trim() || t('subagentName');
}

export function subagentModel(task: SubagentTask): string {
  const role = task.role_snapshot;
  if (!role) return '';
  return [role.provider, role.model].filter(Boolean).join('/');
}

/** One-line task description for compact rows. */
export function subagentPreview(task: SubagentTask, max = 94): string {
  const text = (task.prompt || task.result_text || task.error_text || '').replace(/\s+/g, ' ').trim();
  if (!text) return t('noDescription');
  return text.length > max ? text.slice(0, max - 1) + '…' : text;
}
