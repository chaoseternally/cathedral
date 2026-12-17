import { t } from './i18n/index.ts';
import { formatDuration } from './panes/execution/toolMeta.ts';
import type { PluginAskKind, PluginAskRequest, PluginJob, WsEvent } from './types.ts';

const ACTIVE_STATUSES = new Set(['running', 'queued']);

export function isPluginJobActive(status: string): boolean {
  return ACTIVE_STATUSES.has(status);
}

/** Progress as a 0-100 percentage; a 0-1 fraction is scaled up. */
export function pluginJobProgress(job: PluginJob): number {
  const raw = Number(job.progress) || 0;
  const percent = raw > 0 && raw <= 1 ? raw * 100 : raw;
  return Math.min(100, Math.max(0, percent));
}

export function pluginJobProgressLabel(job: PluginJob): string {
  return `${Math.round(pluginJobProgress(job))}%`;
}

function timestamp(value?: string): number {
  if (!value) return 0;
  const parsed = Date.parse(value);
  return Number.isFinite(parsed) ? parsed : 0;
}

export function pluginJobDurationMs(job: PluginJob, now = Date.now()): number {
  const start = timestamp(job.started_at) || timestamp(job.created_at);
  if (!start) return 0;
  const end = timestamp(job.finished_at) || now;
  return Math.max(0, end - start);
}

export function pluginJobDurationLabel(job: PluginJob, now = Date.now()): string {
  return formatDuration(pluginJobDurationMs(job, now));
}

/** Active runs first (running before queued), then newest finished ones. */
export function sortPluginJobs(jobs: readonly PluginJob[]): PluginJob[] {
  return [...jobs].sort((a, b) => {
    const aActive = isPluginJobActive(a.status);
    const bActive = isPluginJobActive(b.status);
    if (aActive !== bActive) return aActive ? -1 : 1;
    if (aActive) {
      const aRank = a.status === 'running' ? 0 : 1;
      const bRank = b.status === 'running' ? 0 : 1;
      if (aRank !== bRank) return aRank - bRank;
    }
    const byTime =
      (timestamp(b.finished_at) || timestamp(b.updated_at) || timestamp(b.created_at)) -
      (timestamp(a.finished_at) || timestamp(a.updated_at) || timestamp(a.created_at));
    return byTime !== 0 ? byTime : a.id.localeCompare(b.id);
  });
}

/** Upserts one live job snapshot, keeping the list newest-activity first. */
export function upsertPluginJob(jobs: readonly PluginJob[], job: PluginJob): PluginJob[] {
  if (!job?.id) return [...jobs];
  const normalized = { ...job, job_id: job.job_id || job.id };
  const index = jobs.findIndex((entry) => entry.id === normalized.id);
  if (index === -1) return sortPluginJobs([normalized, ...jobs]);
  const next = [...jobs];
  next[index] = normalized;
  return sortPluginJobs(next);
}

export function pluginAskKind(raw?: string): PluginAskKind {
  return raw === 'text' || raw === 'select' ? raw : 'confirm';
}

/** Builds the modal request from a `plugin_ask_requested` WS frame. */
export function pluginAskFromEvent(ev: WsEvent): PluginAskRequest | null {
  const askId = ev.ask_id || ev.id || '';
  if (!askId) return null;
  const kind = pluginAskKind(ev.kind);
  const options = (ev.options || []).filter((option) => typeof option === 'string' && option.trim() !== '');
  let defaultValue = ev.default_value || '';
  if (kind === 'select') {
    if (!options.length) return null;
    if (!options.includes(defaultValue)) defaultValue = options[0]!;
  }
  return {
    ask_id: askId,
    plugin_id: ev.plugin_id || '',
    project_id: ev.project_id,
    title: ev.title || t('pluginRequest'),
    // On this frame `message` is the ask body text, not a MessageNode.
    message: typeof ev.message === 'string' ? ev.message : '',
    kind,
    options,
    default_value: defaultValue,
    timeout_ms: ev.timeout_ms,
  };
}

/** The queued ask the modal answers next is always the head of the queue. */
export function enqueuePluginAsk(
  queue: readonly PluginAskRequest[],
  ask: PluginAskRequest,
): PluginAskRequest[] {
  if (queue.some((entry) => entry.ask_id === ask.ask_id)) return [...queue];
  return [...queue, ask];
}

export function dequeuePluginAsk(
  queue: readonly PluginAskRequest[],
  askId: string,
): PluginAskRequest[] {
  return queue.filter((entry) => entry.ask_id !== askId);
}

/** The value a confirm dialog submits when the user clicks the affirmative. */
export function pluginAskConfirmValue(ask: PluginAskRequest): string {
  return ask.default_value || 'true';
}
