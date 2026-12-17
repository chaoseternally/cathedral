import { t } from './i18n/index.ts';
/**
 * Side chat (`/btw`): parsing the composer's `/btw <question>` command and
 * the pure state machine behind the one-shot overlay. The daemon answers
 * over `btw_*` WebSocket events; `applyBtwEvent` folds them into the
 * overlay state without ever touching the main chat feed.
 */

export type BtwStatus = 'running' | 'done' | 'cancelled' | 'error';

export interface BtwToolCall {
  call_id: string;
  tool: string;
  detail: string;
  status: string;
  output?: string;
}

export interface BtwState {
  session_id: string;
  /** Empty until the daemon's 202 (or the first `btw_started`) binds it. */
  btw_id: string;
  question: string;
  text: string;
  tools: BtwToolCall[];
  status: BtwStatus;
  error: string;
}

/** The slice of a WebSocket frame the btw reducer reads. */
export interface BtwEventLike {
  type: string;
  session_id?: string;
  btw_id?: string;
  delta?: string;
  /** Thinking deltas are activity only; they never enter the answer text. */
  thinking?: boolean;
  text?: string;
  status?: string;
  error?: string;
  question?: string;
  call_id?: string;
  tool?: string;
  detail?: string;
  output?: string;
}

/** Built-in `/` palette entry so `/btw` is discoverable alongside skills and prompts. */
export const BTW_SLASH_COMMAND = {
  name: 'btw',
  get description() { return t('askASideQuestionUsingChat'); },
  source: 'builtin',
} as const;

/**
 * Parses a `/btw <question>` composer draft. Returns the trimmed question
 * (possibly empty for a bare `/btw`), or `null` when the draft is not a btw
 * command at all — `/btwx`, a mid-sentence mention, or plain text.
 */
export function parseBtwCommand(text: string): string | null {
  const trimmed = text.trim();
  if (trimmed === '/btw') return '';
  if (!trimmed.startsWith('/btw')) return null;
  const rest = trimmed.slice('/btw'.length);
  if (rest === '' || !/^\s/.test(rest)) return null;
  return rest.trim();
}

/** The optimistic overlay state for a just-submitted question. */
export function startBtwState(sessionId: string, question: string, btwId = ''): BtwState {
  return {
    session_id: sessionId,
    btw_id: btwId,
    question,
    text: '',
    tools: [],
    status: 'running',
    error: '',
  };
}

function matches(state: BtwState, ev: BtwEventLike): boolean {
  if (!ev.session_id || ev.session_id !== state.session_id) return false;
  // An optimistic state has no id yet: the first frames bind it. Once bound,
  // frames from a superseded run (different btw_id) are stale and dropped.
  return !state.btw_id || !ev.btw_id || ev.btw_id === state.btw_id;
}

function upsertTool(tools: BtwToolCall[], ev: BtwEventLike): BtwToolCall[] {
  if (!ev.tool) return tools;
  const call: BtwToolCall = {
    call_id: ev.call_id || '',
    tool: ev.tool,
    detail: ev.detail || '',
    status: ev.status || 'ok',
    output: ev.output || undefined,
  };
  const index = call.call_id ? tools.findIndex((tool) => tool.call_id === call.call_id) : -1;
  if (index >= 0) {
    const next = [...tools];
    next[index] = {
      ...tools[index],
      ...call,
      detail: call.detail || tools[index]?.detail || '',
      output: ev.output ?? tools[index]?.output,
    };
    return next;
  }
  return [...tools, call];
}

/**
 * Folds one `btw_*` frame into the overlay state. Returns the same
 * reference when the frame is ignored (foreign session, stale btw_id,
 * unknown type), so callers can skip the reactive write.
 */
export function applyBtwEvent(state: BtwState | null, ev: BtwEventLike): BtwState | null {
  switch (ev.type) {
    case 'btw_started': {
      if (!ev.session_id) return state;
      if (state && state.btw_id && ev.btw_id && ev.btw_id !== state.btw_id) return state;
      return {
        ...(state ?? startBtwState(ev.session_id, ev.question || '')),
        session_id: ev.session_id,
        btw_id: ev.btw_id || state?.btw_id || '',
        question: ev.question || state?.question || '',
        status: 'running',
      };
    }
    case 'btw_delta': {
      if (!state || !matches(state, ev) || ev.thinking || !ev.delta) return state;
      return { ...state, text: state.text + ev.delta };
    }
    case 'btw_tool': {
      if (!state || !matches(state, ev)) return state;
      return { ...state, tools: upsertTool(state.tools, ev) };
    }
    case 'btw_done': {
      if (!state || !matches(state, ev)) return state;
      return {
        ...state,
        status: ev.status === 'cancelled' ? 'cancelled' : 'done',
        text: ev.text ? ev.text : state.text,
      };
    }
    case 'btw_error': {
      if (!state || !matches(state, ev)) return state;
      return { ...state, status: 'error', error: ev.error || t('btwError') };
    }
    default:
      return state;
  }
}
