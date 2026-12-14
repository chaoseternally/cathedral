import type { CronJob, CronRun, MessagePart } from './types';
import { resolveMessageParts } from './turnParts';

export const CRON_SCHEDULE_PRESETS: Array<{ label: string; schedule: string }> = [
  { label: 'Каждый час', schedule: '0 * * * *' },
  { label: 'Каждый день 09:00', schedule: '0 9 * * *' },
  { label: 'По будням 09:00', schedule: '0 9 * * 1-5' },
  { label: 'Пн 10:00', schedule: '0 10 * * 1' },
];

export type CronStatusTone = 'running' | 'ok' | 'err' | 'muted';

export function cronStatusTone(cron: Pick<CronJob, 'enabled' | 'last_run_status' | 'running_run_id'>): CronStatusTone {
  if (cron.running_run_id || cron.last_run_status === 'running') return 'running';
  if (!cron.enabled) return 'muted';
  if (cron.last_run_status === 'done') return 'ok';
  if (cron.last_run_status === 'failed') return 'err';
  return 'muted';
}

export function cronRunStatusTone(status: CronRun['status']): CronStatusTone {
  if (status === 'running') return 'running';
  if (status === 'done') return 'ok';
  if (status === 'failed') return 'err';
  return 'muted';
}

export function cronRunStatusLabel(status: CronRun['status']): string {
  if (status === 'running') return 'Выполняется';
  if (status === 'done') return 'Готово';
  if (status === 'failed') return 'Ошибка';
  return 'Остановлен';
}

export function cronTriggerLabel(trigger: CronRun['trigger']): string {
  return trigger === 'manual' ? 'вручную' : 'по расписанию';
}

/** Basename of a workspace path, tolerant of trailing slashes and either separator. */
export function workspaceBasename(path: string): string {
  const clean = (path || '').trim().replace(/[\\/]+$/, '');
  if (!clean) return '';
  const parts = clean.split(/[\\/]+/).filter(Boolean);
  return parts[parts.length - 1] || clean;
}

/** Project folder name for a cron workspace: basename, or '' when unset. */
export function cronWorkspaceName(cron: Pick<CronJob, 'workspace'>): string {
  return workspaceBasename(cron.workspace || '');
}

function pluralRuTimeAgo(n: number, one: string, few: string, many: string): string {
  const mod100 = Math.abs(n) % 100;
  const mod10 = mod100 % 10;
  if (mod100 >= 11 && mod100 <= 19) return `${n} ${many}`;
  if (mod10 === 1) return `${n} ${one}`;
  if (mod10 >= 2 && mod10 <= 4) return `${n} ${few}`;
  return `${n} ${many}`;
}

/** Compact Russian relative time ("5 мин назад"); '' for invalid dates. */
export function relativeTime(iso: string, nowMs = Date.now()): string {
  if (!iso) return '';
  const at = Date.parse(iso);
  if (!Number.isFinite(at)) return '';
  let diffSec = Math.floor((nowMs - at) / 1000);
  if (diffSec < 0) diffSec = 0;
  if (diffSec < 60) return 'только что';
  const minutes = Math.floor(diffSec / 60);
  if (minutes < 60) return pluralRuTimeAgo(minutes, 'минуту', 'минуты', 'минут') + ' назад';
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return pluralRuTimeAgo(hours, 'час', 'часа', 'часов') + ' назад';
  const days = Math.floor(hours / 24);
  if (days < 30) return pluralRuTimeAgo(days, 'день', 'дня', 'дней') + ' назад';
  return new Date(at).toLocaleDateString('ru-RU');
}

export function formatCronDateTime(iso: string): string {
  if (!iso) return '';
  const at = Date.parse(iso);
  if (!Number.isFinite(at)) return iso;
  return new Date(at).toLocaleString('ru-RU', {
    day: '2-digit',
    month: '2-digit',
    year: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
  });
}

export function formatDurationMs(ms: number): string {
  if (!Number.isFinite(ms) || ms <= 0) return '0 с';
  const totalSec = Math.round(ms / 1000);
  if (totalSec < 60) return `${totalSec} с`;
  const minutes = Math.floor(totalSec / 60);
  const seconds = totalSec % 60;
  if (minutes < 60) return seconds ? `${minutes} мин ${seconds} с` : `${minutes} мин`;
  const hours = Math.floor(minutes / 60);
  const restMin = minutes % 60;
  return restMin ? `${hours} ч ${restMin} мин` : `${hours} ч`;
}

/** Short one-line preview of a run's output (or its error). */
export function cronRunPreview(run: Pick<CronRun, 'error_text' | 'content' | 'thinking_text'>): string {
  const source = (run.error_text || run.content || run.thinking_text || '').replace(/\s+/g, ' ').trim();
  if (!source) return '';
  return source.length > 90 ? source.slice(0, 87) + '…' : source;
}

/**
 * Parts for the run inspector: the persisted `parts` win, otherwise rebuild
 * from the flat fallback fields the same way chat messages do.
 */
export function resolveCronRunParts(run: CronRun): MessagePart[] {
  const parts = Array.isArray(run.parts) ? run.parts : [];
  const tools = Array.isArray(run.tool_calls) ? run.tool_calls : [];
  if (parts.length > 0) {
    // A run may carry structured parts alongside a flat tool_calls list from
    // older daemons; only synthesize when parts are actually empty.
    const hasBody = parts.some(
      (part) =>
        (part.part_type === 'tools' && (part.tool_calls?.length ?? 0) > 0) ||
        ((part.part_type === 'thinking' || part.part_type === 'text') && part.text?.trim()),
    );
    if (hasBody) return tools.length && !parts.some((p) => p.part_type === 'tools') ? [...parts, { part_type: 'tools', text: '', tool_calls: tools }] : parts;
    // Empty/blank parts fall through to the flat fields below.
  }
  return resolveMessageParts({
    id: run.id,
    session_id: '',
    parent_id: '',
    author: 'assistant',
    model: run.model || '',
    thinking: run.thinking_text || '',
    content: run.content || '',
    tool_calls: tools,
    parts: [],
    created_at: run.started_at || '',
  });
}

/**
 * Applies a live `cron_run_updated` snapshot: upserts the run into
 * `runsByCronId` (newest first) and syncs the parent cron's run status.
 * Pure — inputs are not mutated when a change is produced.
 */
export function applyCronRunUpdated(
  crons: CronJob[],
  runsByCronId: Record<string, CronRun[]>,
  run: CronRun,
): { crons: CronJob[]; runsByCronId: Record<string, CronRun[]> } {
  if (!run?.id || !run.cron_id) return { crons, runsByCronId };
  const current = runsByCronId[run.cron_id] || [];
  const without = current.filter((entry) => entry.id !== run.id);
  const nextRuns = [run, ...without].sort((a, b) => {
    const diff = Date.parse(b.started_at || '') - Date.parse(a.started_at || '');
    if (diff !== 0) return diff;
    return 0;
  });
  const nextRunsByCronId = { ...runsByCronId, [run.cron_id]: nextRuns };

  let nextCrons = crons;
  const index = crons.findIndex((cron) => cron.id === run.cron_id);
  if (index >= 0) {
    const cron = crons[index];
    const runningRunId =
      run.status === 'running' ? run.id : cron.running_run_id === run.id ? '' : cron.running_run_id || '';
    nextCrons = [...crons];
    nextCrons[index] = {
      ...cron,
      last_run_status: run.status,
      last_run_at: run.started_at || cron.last_run_at || '',
      running_run_id: runningRunId,
    };
  }
  return { crons: nextCrons, runsByCronId: nextRunsByCronId };
}

/** Inserts/replaces a run keeping newest-first order (started_at desc). */
export function upsertCronRun(runs: readonly CronRun[], run: CronRun): CronRun[] {
  return applyCronRunUpdated([], { [run.cron_id]: [...runs] }, run).runsByCronId[run.cron_id] || [run];
}
