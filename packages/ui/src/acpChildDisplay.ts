import { formatContextTokens, formatTokenCount } from './modelCatalog';
import { formatDuration } from './panes/execution/toolMeta';
import type { AcpChildEvent, AcpChildSnapshot } from './types';

export type AcpChildTone = 'run' | 'ok' | 'err' | 'idle';

export function acpChildDisplayTitle(child: AcpChildSnapshot): string {
  const title = (child.title || '').trim();
  if (title) return title;
  const agent = (child.agent || '').trim();
  if (agent) return agent;
  return child.id ? child.id.slice(0, 8) : 'Субагент';
}

/** Status label/tone shared by child statuses and child tool/event statuses. */
export function acpChildStatusMeta(status: string): { label: string; tone: AcpChildTone; pulse: boolean } {
  switch (status) {
    case 'running':
      return { label: 'выполняется…', tone: 'run', pulse: true };
    case 'completed':
    case 'ok':
    case 'success':
    case 'done':
      return { label: 'готово', tone: 'ok', pulse: false };
    case 'failed':
    case 'error':
      return { label: 'ошибка', tone: 'err', pulse: false };
    case 'cancelled':
    case 'canceled':
      return { label: 'отменено', tone: 'idle', pulse: false };
    case 'interrupted':
      return { label: 'прервано', tone: 'idle', pulse: false };
    default:
      return { label: status || 'неизвестно', tone: 'idle', pulse: false };
  }
}

function timestamp(value?: string): number {
  if (!value) return 0;
  const parsed = Date.parse(value);
  return Number.isFinite(parsed) ? parsed : 0;
}

/** Token usage like `12k/200k`, shown only when the daemon reported usage. */
export function acpChildTokensLabel(child: AcpChildSnapshot): string {
  if (!(child.used_tokens > 0)) return '';
  const used = formatTokenCount(child.used_tokens);
  const limit = child.context_size > 0 ? formatContextTokens(child.context_size) : '';
  return limit ? `${used}/${limit}` : used;
}

/** Wall-clock run time, only once the child has ended. */
export function acpChildDurationLabel(child: AcpChildSnapshot): string {
  if (!child.ended_at) return '';
  const start = timestamp(child.started_at);
  const end = timestamp(child.ended_at);
  if (!start || !end || end < start) return '';
  return formatDuration(end - start);
}

function toolsLabel(count: number): string {
  const mod10 = count % 10;
  const mod100 = count % 100;
  if (mod10 === 1 && mod100 !== 11) return `${count} инструмент`;
  if (mod10 >= 2 && mod10 <= 4 && (mod100 < 12 || mod100 > 14)) return `${count} инструмента`;
  return `${count} инструментов`;
}

/** Short stats line for a collapsed widget: agent/duration/tools/tokens when available. */
export function acpChildStatsLine(child: AcpChildSnapshot): string {
  const parts: string[] = [];
  const agent = (child.agent || '').trim();
  if (agent) parts.push(agent);
  const duration = acpChildDurationLabel(child);
  if (duration) parts.push(duration);
  const tools = child.tools?.length ?? 0;
  if (tools > 0) parts.push(toolsLabel(tools));
  const tokens = acpChildTokensLabel(child);
  if (tokens) parts.push(`${tokens} ток.`);
  return parts.join(' · ');
}

/**
 * Events to display: the child's own capped log when present, otherwise
 * synthesized from its tools (legacy snapshots persisted before events).
 */
export function acpChildDisplayEvents(
  child: AcpChildSnapshot,
  limit?: number,
): AcpChildEvent[] {
  let events: AcpChildEvent[];
  if (child.events && child.events.length > 0) {
    events = child.events.map((event) => ({
      ...event,
      kind: event.kind || event.event_kind || '',
    }));
  } else {
    events = (child.tools ?? []).map((tool) => ({
      kind: tool.status === 'error' || tool.status === 'failed' ? 'error' : 'tool',
      title: tool.title || tool.call_id,
      status: tool.status,
      at: '',
    }));
  }
  return limit === undefined ? [...events] : events.slice(-limit);
}

/** Last non-empty text lines (default 4), for the collapsed/expanded excerpt. */
export function acpChildLatestTextLines(child: AcpChildSnapshot, maxLines = 4): string {
  const lines = (child.text || '')
    .split('\n')
    .map((line) => line.trim())
    .filter(Boolean);
  return lines.slice(-maxLines).join('\n');
}

/** Wall-clock label for an event timestamp (`HH:MM`), empty when absent/unparseable. */
export function acpChildEventTime(event: AcpChildEvent): string {
  if (!event.at) return '';
  const parsed = Date.parse(event.at);
  if (!Number.isFinite(parsed)) return '';
  return new Date(parsed).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
}
