import type { CatIconName } from '../../ui';
import type { ToolCallLog } from '../../types';

export type ExecutionState = 'queued' | 'running' | 'completed' | 'failed' | 'cancelled' | 'unknown';

export interface ExecutionStatus {
  state: ExecutionState;
  label: string;
  tone: 'run' | 'ok' | 'err' | 'warn' | 'idle';
  icon?: CatIconName;
}

export interface ToolDisplay {
  icon: CatIconName;
  label: string;
  prefix: string;
}

const TOOL_DISPLAY: Record<string, ToolDisplay> = {
  read: { icon: 'file-text', label: 'read', prefix: 'Path: ' },
  write: { icon: 'pencil', label: 'write', prefix: 'Path: ' },
  edit: { icon: 'pencil', label: 'edit', prefix: 'Path: ' },
  glob: { icon: 'search', label: 'glob', prefix: 'Pattern: ' },
  grep: { icon: 'search', label: 'grep', prefix: 'Query: ' },
  shell: { icon: 'terminal', label: 'shell', prefix: 'Command: ' },
  web_fetch: { icon: 'globe', label: 'web_fetch', prefix: 'URL: ' },
  subagent_spawn: { icon: 'bot', label: 'subagent spawn', prefix: 'Role: ' },
  subagent_wait: { icon: 'clock', label: 'subagent wait', prefix: 'Tasks: ' },
  subagent_status: { icon: 'bot', label: 'subagent status', prefix: 'Tasks: ' },
  subagent_cancel: { icon: 'stop', label: 'subagent cancel', prefix: 'Task: ' },
};

/** Tool-specific icon and the semantic label for its detail argument. */
export function toolDisplay(name: string): ToolDisplay {
  return TOOL_DISPLAY[name] ?? { icon: 'layers', label: name, prefix: '' };
}

function statusOf(
  state: ExecutionState,
  label: string,
  tone: ExecutionStatus['tone'],
  icon?: CatIconName,
): ExecutionStatus {
  return { state, label, tone, icon };
}

/** Maps the wire status of one call to the timeline state vocabulary. */
export function executionStatus(raw: string): ExecutionStatus {
  switch (raw) {
    case 'queued':
      return statusOf('queued', 'в очереди', 'idle', 'clock');
    case 'running':
      return statusOf('running', 'выполняется…', 'run');
    case 'ok':
    case 'success':
    case 'completed':
    case 'done':
      return statusOf('completed', 'готово', 'ok', 'check');
    case 'error':
    case 'failed':
      return statusOf('failed', 'ошибка', 'err', 'error');
    case 'denied':
      return statusOf('failed', 'запрещено', 'warn', 'shield');
    case 'cancelled':
    case 'canceled':
      return statusOf('cancelled', 'отменено', 'warn', 'stop');
    default:
      return statusOf('unknown', raw || 'неизвестно', 'idle', 'info');
  }
}

/** The aggregate state shown in a collapsed execution group. */
export function groupStatus(calls: ToolCallLog[]): ExecutionStatus {
  const states = calls.map((call) => executionStatus(call.status).state);
  if (states.includes('running')) return statusOf('running', 'выполняется…', 'run');
  if (states.includes('failed')) return statusOf('failed', 'ошибка', 'err', 'error');
  if (states.includes('queued')) return statusOf('queued', 'в очереди', 'idle', 'clock');
  if (states.length > 0 && states.every((state) => state === 'cancelled')) {
    return statusOf('cancelled', 'отменено', 'warn', 'stop');
  }
  return statusOf('completed', 'готово', 'ok', 'check');
}

export function operationsLabel(count: number): string {
  const mod10 = count % 10;
  const mod100 = count % 100;
  if (mod10 === 1 && mod100 !== 11) return `${count} операция`;
  if (mod10 >= 2 && mod10 <= 4 && (mod100 < 12 || mod100 > 14)) return `${count} операции`;
  return `${count} операций`;
}

/** Human duration for a single call; empty when the runtime reported none. */
export function formatDuration(ms?: number): string {
  if (!ms || ms <= 0) return '';
  if (ms < 1000) return `${Math.round(ms)}ms`;
  if (ms < 10000) return `${(ms / 1000).toFixed(1)}s`;
  if (ms < 60000) return `${Math.round(ms / 1000)}s`;
  const minutes = Math.floor(ms / 60000);
  const seconds = Math.round((ms % 60000) / 1000);
  return seconds > 0 ? `${minutes}m ${seconds}s` : `${minutes}m`;
}

export function totalDuration(calls: ToolCallLog[]): number {
  return calls.reduce((sum, call) => sum + (call.duration_ms && call.duration_ms > 0 ? call.duration_ms : 0), 0);
}

/** Pretty-print a tool call's JSON arguments; raw text stays readable. */
export function formatArguments(raw?: string): string {
  const text = (raw || '').trim();
  if (!text || text === '{}') return '';
  try {
    return JSON.stringify(JSON.parse(text), null, 2);
  } catch {
    return text;
  }
}
