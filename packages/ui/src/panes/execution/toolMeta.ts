import { counted, t } from '../../i18n/index.ts';
import type { CatIconName } from '../../ui';
import type { ToolCallLog } from '../../types';

export type ExecutionState = 'queued' | 'running' | 'completed' | 'failed' | 'cancelled' | 'unknown';

export interface ExecutionStatus {
  state: ExecutionState;
  label: string;
  tone: 'run' | 'ok' | 'err' | 'warn' | 'idle';
  icon?: CatIconName;
}

export type ToolVisual = 'read' | 'write' | 'edit' | 'bash' | 'search' | 'web' | 'task' | 'mcp' | 'other';

export interface ToolDisplay {
  icon: CatIconName;
  label: string;
  prefix: string;
  visual?: ToolVisual;
}

const TOOL_DISPLAY: Record<string, ToolDisplay> = {
  read: { icon: 'file-text', label: 'read', prefix: 'Path: ', visual: 'read' },
  write: { icon: 'pencil', label: 'write', prefix: 'Path: ', visual: 'write' },
  edit: { icon: 'pencil', label: 'edit', prefix: 'Path: ', visual: 'edit' },
  glob: { icon: 'search', label: 'glob', prefix: 'Pattern: ', visual: 'search' },
  grep: { icon: 'search', label: 'grep', prefix: 'Query: ', visual: 'search' },
  shell: { icon: 'terminal', label: 'shell', prefix: 'Command: ', visual: 'bash' },
  web_fetch: { icon: 'globe', label: 'web_fetch', prefix: 'URL: ', visual: 'web' },
  subagent_spawn: { icon: 'bot', label: 'subagent spawn', prefix: 'Role: ', visual: 'task' },
  subagent_wait: { icon: 'clock', label: 'subagent wait', prefix: 'Tasks: ', visual: 'task' },
  subagent_status: { icon: 'bot', label: 'subagent status', prefix: 'Tasks: ', visual: 'task' },
  subagent_cancel: { icon: 'stop', label: 'subagent cancel', prefix: 'Task: ', visual: 'task' },
};

/** Classifies heterogeneous Cathedral, ACP and MCP tool names into visual categories. */
export function toolVisual(name: string): ToolVisual {
  const exact = TOOL_DISPLAY[name];
  if (exact?.visual) return exact.visual;
  const low = (name || '').trim().toLowerCase();
  if (!low) return 'other';
  if (low.startsWith('mcp__') || low.includes('mcp')) return 'mcp';
  if (
    low === 'execute' ||
    low === 'bash' ||
    low === 'shell' ||
    low === 'run_command' ||
    low === 'command' ||
    low === 'terminal'
  ) {
    return 'bash';
  }
  if (
    low === 'read' ||
    low === 'read_file' ||
    low === 'view_file' ||
    low === 'view_file_outline' ||
    low === 'list' ||
    low === 'list_dir' ||
    low === 'ls'
  ) {
    return 'read';
  }
  if (low === 'edit' || low === 'edit_file' || low === 'replace_file_content' || low === 'multi_replace_file_content') {
    return 'edit';
  }
  if (low === 'write' || low === 'write_file' || low === 'write_to_file' || low === 'delete' || low === 'move') {
    return 'write';
  }
  if (
    low === 'search' ||
    low === 'grep' ||
    low === 'grep_search' ||
    low === 'glob' ||
    low === 'find_by_name' ||
    low === 'find'
  ) {
    return 'search';
  }
  if (low === 'fetch' || low === 'web_fetch' || low === 'search_web' || low === 'web_search' || low === 'read_url_content') {
    return 'web';
  }
  if (low === 'agent' || low === 'task' || low === 'subagent' || low.includes('subagent')) {
    return 'task';
  }
  return 'other';
}

const VISUAL_DEFAULTS: Record<ToolVisual, Omit<ToolDisplay, 'label'>> = {
  read: { icon: 'file-text', prefix: '', visual: 'read' },
  write: { icon: 'pencil', prefix: '', visual: 'write' },
  edit: { icon: 'pencil', prefix: '', visual: 'edit' },
  bash: { icon: 'terminal', prefix: '', visual: 'bash' },
  search: { icon: 'search', prefix: '', visual: 'search' },
  web: { icon: 'globe', prefix: '', visual: 'web' },
  task: { icon: 'bot', prefix: '', visual: 'task' },
  mcp: { icon: 'layers', prefix: '', visual: 'mcp' },
  other: { icon: 'layers', prefix: '', visual: 'other' },
};

/** Tool-specific icon and the semantic label for its detail argument. */
export function toolDisplay(name: string): ToolDisplay {
  const exact = TOOL_DISPLAY[name];
  if (exact) return exact;
  const visual = toolVisual(name);
  const def = VISUAL_DEFAULTS[visual];
  return { icon: def.icon, label: name, prefix: def.prefix, visual };
}

const VISUAL_GROUP_NAMES: Record<ToolVisual, string> = {
  get read() { return t('read'); },
  get write() { return t('write'); },
  get edit() { return t('editOperation'); },
  get bash() { return t('command'); },
  get search() { return t('searchLabel'); },
  get web() { return t('network'); },
  get task() { return t('subagent'); },
  mcp: 'MCP',
  get other() { return t('action'); },
};

/** Human-readable Projector-style summary for a collapsed tool group (e.g. "Чтение ×3 · Поиск ×2"). */
export function summarizeToolGroup(calls: readonly ToolCallLog[]): string {
  if (!calls.length) return operationsLabel(0);
  if (calls.length === 1) {
    const call = calls[0];
    const visual = toolVisual(call.tool);
    const label = VISUAL_GROUP_NAMES[visual];
    const hint = (call.detail || '').trim();
    if (hint && hint !== call.tool) {
      const compact = hint.length > 56 ? hint.slice(0, 55) + '…' : hint;
      return `${label}: ${compact}`;
    }
    return label;
  }
  const counts = new Map<ToolVisual, number>();
  for (const call of calls) {
    const v = toolVisual(call.tool);
    counts.set(v, (counts.get(v) || 0) + 1);
  }
  const parts: string[] = [];
  for (const [v, count] of counts) {
    parts.push(count > 1 ? `${VISUAL_GROUP_NAMES[v]} ×${count}` : VISUAL_GROUP_NAMES[v]);
  }
  return parts.slice(0, 3).join(' · ') + (parts.length > 3 ? ` · +${parts.length - 3}` : '');
}

export interface DiffLine {
  kind: 'add' | 'del' | 'meta' | 'ctx';
  text: string;
}

/** Extracts color-coded diff lines from unified output or edit-tool old/new arguments. */
export function extractDiffLines(call: ToolCallLog): DiffLine[] | null {
  const out = (call.output || '').trim();
  if (out) {
    const lines = out.split('\n');
    const hasDiffMarkers =
      lines.some((l) => l.startsWith('--- ') || l.startsWith('+++ ')) ||
      (lines.some((l) => l.startsWith('- ')) && lines.some((l) => l.startsWith('+ ')));
    if (hasDiffMarkers) {
      return lines.map((line) => {
        if (line.startsWith('--- ') || line.startsWith('+++ ') || line.startsWith('@@')) {
          return { kind: 'meta', text: line };
        }
        if (line.startsWith('+')) return { kind: 'add', text: line };
        if (line.startsWith('-')) return { kind: 'del', text: line };
        return { kind: 'ctx', text: line };
      });
    }
  }
  const visual = toolVisual(call.tool);
  if ((visual === 'edit' || visual === 'write') && call.arguments) {
    try {
      const parsed = JSON.parse(call.arguments) as Record<string, unknown>;
      const oldText = typeof parsed.old === 'string' ? parsed.old : typeof parsed.oldText === 'string' ? parsed.oldText : '';
      const newText = typeof parsed.new === 'string' ? parsed.new : typeof parsed.newText === 'string' ? parsed.newText : '';
      if (oldText || newText) {
        const result: DiffLine[] = [];
        if (oldText) {
          for (const line of oldText.split('\n')) result.push({ kind: 'del', text: '- ' + line });
        }
        if (newText) {
          for (const line of newText.split('\n')) result.push({ kind: 'add', text: '+ ' + line });
        }
        return result;
      }
    } catch {
      // ignore non-JSON args
    }
  }
  return null;
}

/** Extracts a shell command line from arguments or detail for bash tool cards. */
export function extractShellCommand(call: ToolCallLog): string {
  if (call.arguments) {
    try {
      const parsed = JSON.parse(call.arguments) as Record<string, unknown>;
      for (const key of ['command', 'CommandLine', 'command_line', 'cmd']) {
        if (typeof parsed[key] === 'string' && parsed[key].trim()) {
          return parsed[key].trim();
        }
      }
    } catch {
      // ignore
    }
  }
  return (call.detail || '').trim();
}

/** Extracts a workspace-relative file path from read/edit/write tool arguments or detail. */
export function extractFilePath(call: ToolCallLog): string {
  if (call.arguments) {
    try {
      const parsed = JSON.parse(call.arguments) as Record<string, unknown>;
      for (const key of [
        'path',
        'Path',
        'TargetFile',
        'AbsolutePath',
        'file_path',
        'filePath',
        'destination',
        'DestinationPath',
        'newPath',
        'new_path',
        'targetPath',
        'target_path',
      ]) {
        if (typeof parsed[key] === 'string' && parsed[key].trim()) {
          return parsed[key].trim();
        }
      }
    } catch {
      // ignore
    }
  }
  const d = (call.detail || '').trim();
  if (d && !d.includes(' ') && (d.includes('/') || d.includes('.'))) {
    return d.replace(/:\d+$/, '');
  }
  return '';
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
      return statusOf('queued', t('queuedState'), 'idle', 'clock');
    case 'running':
      return statusOf('running', t('running'), 'run');
    case 'ok':
    case 'success':
    case 'completed':
    case 'done':
      return statusOf('completed', t('done'), 'ok', 'check');
    case 'error':
    case 'failed':
      return statusOf('failed', t('error'), 'err', 'error');
    case 'denied':
      return statusOf('failed', t('forbidden'), 'warn', 'shield');
    case 'cancelled':
    case 'canceled':
      return statusOf('cancelled', t('cancelled'), 'warn', 'stop');
    default:
      return statusOf('unknown', raw || t('unknown'), 'idle', 'info');
  }
}

/** The aggregate state shown in a collapsed execution group. */
export function groupStatus(calls: ToolCallLog[]): ExecutionStatus {
  const states = calls.map((call) => executionStatus(call.status).state);
  if (states.includes('running')) return statusOf('running', t('running'), 'run');
  if (states.includes('failed')) return statusOf('failed', t('error'), 'err', 'error');
  if (states.includes('queued')) return statusOf('queued', t('queuedState'), 'idle', 'clock');
  if (states.length > 0 && states.every((state) => state === 'cancelled')) {
    return statusOf('cancelled', t('cancelled'), 'warn', 'stop');
  }
  return statusOf('completed', t('done'), 'ok', 'check');
}

export function operationsLabel(count: number): string {
  return counted(count, 'operation');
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

export type FileChangeOperation = 'edited' | 'written' | 'deleted' | 'moved';

export interface FileChangeSummary {
  path: string;
  added: number;
  removed: number;
  edits: number;
  operation: FileChangeOperation;
  /** Russian badge shown when no diff line counts are available. */
  operationLabel: string;
}

const OPERATION_LABELS: Record<FileChangeOperation, string> = {
  get edited() { return t('edited'); },
  get written() { return t('written'); },
  get deleted() { return t('deleted'); },
  get moved() { return t('moved'); },
};

/** Classifies a write/edit tool name into the badge shown in the changes bar. */
export function fileChangeOperation(call: ToolCallLog): FileChangeOperation | null {
  const low = (call.tool || '').trim().toLowerCase();
  if (
    low === 'delete' ||
    low === 'delete_file' ||
    low === 'remove' ||
    low === 'remove_file' ||
    low === 'rm'
  ) {
    return 'deleted';
  }
  if (low === 'move' || low === 'move_file' || low === 'rename' || low === 'rename_file') {
    return 'moved';
  }
  const visual = toolVisual(call.tool);
  if (visual === 'write') return 'written';
  if (visual === 'edit') return 'edited';
  return null;
}

function moveDestination(call: ToolCallLog): string {
  if (!call.arguments) return '';
  try {
    const parsed = JSON.parse(call.arguments) as Record<string, unknown>;
    for (const key of ['destination', 'DestinationPath', 'dest', 'to', 'newPath', 'new_path', 'targetPath', 'target_path']) {
      const value = parsed[key];
      if (typeof value === 'string' && value.trim()) return value.trim();
    }
  } catch {
    // ignore non-JSON args
  }
  return '';
}

const OPERATION_PRIORITY: Record<FileChangeOperation, number> = {
  edited: 0,
  written: 1,
  moved: 2,
  deleted: 3,
};

/**
 * Aggregates edit/write/delete/move calls per file for the turn changes bar.
 * Both `edit` and `write` visuals count; deletes and moves are keyed by
 * their destination (for moves) so the bar can badge them even when the
 * runtime produced no diff lines.
 */
export function summarizeFileChanges(calls: readonly ToolCallLog[]): FileChangeSummary[] {
  const byPath = new Map<string, FileChangeSummary>();
  for (const call of calls) {
    const operation = fileChangeOperation(call);
    if (!operation) continue;
    const path = (operation === 'moved' ? moveDestination(call) : '') || extractFilePath(call);
    if (!path) continue;
    let entry = byPath.get(path);
    if (!entry) {
      entry = { path, added: 0, removed: 0, edits: 0, operation, operationLabel: OPERATION_LABELS[operation] };
      byPath.set(path, entry);
    }
    entry.edits += 1;
    if (OPERATION_PRIORITY[operation] > OPERATION_PRIORITY[entry.operation]) {
      entry.operation = operation;
      entry.operationLabel = OPERATION_LABELS[operation];
    }
    const diffLines = extractDiffLines(call);
    if (diffLines) {
      for (const line of diffLines) {
        if (line.kind === 'add') entry.added += 1;
        else if (line.kind === 'del') entry.removed += 1;
      }
    }
  }
  return Array.from(byPath.values());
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
