import { locale, t } from './i18n/index.ts';
import type { ChatFeedItem } from './chatTimeline';
import type { MessageNode } from './types';

/** How many trailing turns mount on first open (a live turn counts as the last one). */
export const DEFAULT_VISIBLE_TURNS = 6;
/** Backwards chunk added when the reader scrolls to the top of the mounted window. */
export const EXPAND_CHUNK_TURNS = 6;
/** Scroll distance (px) from the top that counts as "reached the boundary". */
export const EXPAND_SCROLL_THRESHOLD_PX = 96;

export interface ChatTurnGroup {
  items: ChatFeedItem[];
  messages: MessageNode[];
  userMessage: MessageNode | null;
}

export interface ChatTurnSummary {
  turnIndex: number;
  messageId: string;
  preview: string;
  createdAt: string;
  timeLabel: string;
  status: 'error' | 'interrupted' | 'cancelled' | 'streaming' | null;
  statusLabel: string | null;
}

export interface TailWindow<T> {
  visible: T[];
  hiddenCount: number;
  startIndex: number;
}

function isUserItem(item: ChatFeedItem): boolean {
  return item.kind === 'message' && item.message.author === 'user';
}

/**
 * Splits the interleaved feed into turns: a new turn opens at each user
 * message and absorbs everything up to the next user message. Items before
 * the first user message (a leading assistant/error row, an early approval)
 * form a turn without a user message so nothing is ever dropped.
 */
export function splitTimelineIntoTurns(items: readonly ChatFeedItem[]): ChatTurnGroup[] {
  const turns: ChatTurnGroup[] = [];
  for (const item of items) {
    if (isUserItem(item) || !turns.length) {
      turns.push({
        items: [item],
        messages: item.kind === 'message' ? [item.message] : [],
        userMessage: item.kind === 'message' ? item.message : null,
      });
    } else {
      const turn = turns[turns.length - 1];
      turn.items.push(item);
      if (item.kind === 'message') turn.messages.push(item.message);
    }
  }
  return turns;
}

/** Message-only twin of {@link splitTimelineIntoTurns} for callers holding raw nodes. */
export function splitMessagesIntoTurns(messages: readonly MessageNode[]): MessageNode[][] {
  const turns: MessageNode[][] = [];
  for (const message of messages) {
    if (message.author === 'user' || !turns.length) turns.push([message]);
    else turns[turns.length - 1].push(message);
  }
  return turns;
}

export function clampVisibleCount(count: number, total: number): number {
  if (!Number.isFinite(count) || count < 1) return Math.min(DEFAULT_VISIBLE_TURNS, Math.max(total, 0)) || 0;
  return Math.max(0, Math.min(Math.trunc(count), total));
}

/** Keeps only the last `visibleCount` turns; the rest stays unmounted. */
export function sliceTailWindow<T>(turns: readonly T[], visibleCount: number): TailWindow<T> {
  const count = clampVisibleCount(visibleCount, turns.length);
  const startIndex = turns.length - count;
  return { visible: turns.slice(startIndex), hiddenCount: startIndex, startIndex };
}

export function expandVisibleCount(
  current: number,
  total: number,
  chunk: number = EXPAND_CHUNK_TURNS,
): number {
  const step = Math.max(1, Math.trunc(chunk) || EXPAND_CHUNK_TURNS);
  return clampVisibleCount(current + step, total);
}

/**
 * Smallest window (grown from the initial size in chunk steps) that mounts
 * `turnIndex`, so jumping to an old dot reveals it without mounting turns
 * earlier than needed. Index/count are clamped; the result never shrinks
 * below the initial window unless the whole branch is shorter.
 */
export function visibleCountToRevealTurn(
  turnIndex: number,
  total: number,
  initial: number = DEFAULT_VISIBLE_TURNS,
  chunk: number = EXPAND_CHUNK_TURNS,
): number {
  if (total <= 0) return 0;
  const idx = Math.max(0, Math.min(Math.trunc(turnIndex) || 0, total - 1));
  const needed = total - idx;
  const base = Math.max(1, Math.trunc(initial) || DEFAULT_VISIBLE_TURNS);
  const step = Math.max(1, Math.trunc(chunk) || EXPAND_CHUNK_TURNS);
  if (needed <= base) return clampVisibleCount(base, total);
  return clampVisibleCount(base + Math.ceil((needed - base) / step) * step, total);
}

export function findTurnIndexByMessageId(
  turns: readonly ChatTurnGroup[],
  messageId: string,
): number {
  return turns.findIndex(
    (turn) => turn.userMessage?.id === messageId || turn.messages.some((m) => m.id === messageId),
  );
}

export function turnPreview(text: string, maxLength = 80): string {
  const collapsed = text.replace(/\s+/g, ' ').trim();
  const limit = Math.max(1, Math.trunc(maxLength) || 80);
  return collapsed.length > limit ? `${collapsed.slice(0, limit - 1).trimEnd()}…` : collapsed;
}

export function formatTurnTimestamp(iso: string): string {
  const parsed = Date.parse(iso);
  if (!Number.isFinite(parsed)) return iso;
  try {
    return new Intl.DateTimeFormat(locale.value, {
      day: '2-digit',
      month: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
    }).format(new Date(parsed));
  } catch {
    return iso;
  }
}

function turnStatus(messages: readonly MessageNode[]): ChatTurnSummary['status'] {
  let sawInterrupted = false;
  for (const message of messages) {
    if (message.author === 'error' || message.status === 'error') return 'error';
    if (message.status === 'interrupted') sawInterrupted = true;
    else if (message.status === 'cancelled') sawInterrupted = true;
  }
  return sawInterrupted ? 'interrupted' : null;
}

const STATUS_LABELS: Record<NonNullable<ChatTurnSummary['status']>, string> = {
  get error() { return t('error'); },
  get interrupted() { return t('interrupted'); },
  get cancelled() { return t('interrupted'); },
  get streaming() { return t('inProgress'); },
};

/**
 * One summary per turn that has a user message — the data behind the edge
 * dot timeline. Turns without a user message get no dot (there is no prompt
 * to preview or jump to), which keeps dot indices aligned with user turns.
 */
export function summarizeTurns(turns: readonly ChatTurnGroup[]): ChatTurnSummary[] {
  const summaries: ChatTurnSummary[] = [];
  turns.forEach((turn, turnIndex) => {
    if (!turn.userMessage) return;
    const status = turnStatus(turn.messages);
    summaries.push({
      turnIndex,
      messageId: turn.userMessage.id,
      preview: turnPreview(turn.userMessage.content),
      createdAt: turn.userMessage.created_at,
      timeLabel: formatTurnTimestamp(turn.userMessage.created_at),
      status,
      statusLabel: status ? STATUS_LABELS[status] : null,
    });
  });
  return summaries;
}
