import type { ApprovalEntry } from './approvals';
import type { MessageNode } from './types';

export type ChatFeedItem =
  | { kind: 'message'; key: string; message: MessageNode }
  | { kind: 'approval'; key: string; approval: ApprovalEntry };

const LIVE_FEED_PHASES = new Set<ApprovalEntry['phase']>([
  'pending',
  'submitting',
  'approved',
  'executing',
]);

/**
 * Only active and in-flight approvals belong in the live chat feed; settled
 * approvals (completed, failed, denied, expired, cancelled) are already
 * captured in the assistant message's ExecutionGroup so they do not pile up
 * endlessly at the bottom of the conversation.
 */
export function isApprovalLiveInFeed(entry: ApprovalEntry): boolean {
  return LIVE_FEED_PHASES.has(entry.phase);
}

/**
 * Puts a message that arrived over the socket at its place in the branch,
 * directly after the message it answers. A reply the user steered away from can
 * land once its steering bubble already shows, and its thinking belongs above
 * that bubble, not below it.
 */
export function insertMessageByParent(
  messages: readonly MessageNode[],
  message: MessageNode,
): MessageNode[] {
  const next = [...messages];
  const parent = message.parent_id
    ? next.findIndex((item) => item.id === message.parent_id)
    : -1;
  if (parent >= 0 && parent < next.length - 1) next.splice(parent + 1, 0, message);
  else next.push(message);
  return next;
}

function timestampMs(iso: string | undefined): number {
  if (!iso) return Number.POSITIVE_INFINITY;
  const parsed = Date.parse(iso);
  return Number.isFinite(parsed) ? parsed : Number.POSITIVE_INFINITY;
}

/**
 * Merges persisted messages (keeping their exact branch order) with live
 * approval cards placed chronologically by `created_at`, so an approval never
 * floats below messages sent after it.
 */
export function buildChatTimeline(
  messages: readonly MessageNode[],
  approvals: readonly ApprovalEntry[],
): { items: ChatFeedItem[]; trailingApprovals: ApprovalEntry[] } {
  const live = [...approvals]
    .filter(isApprovalLiveInFeed)
    .sort((a, b) => timestampMs(a.created_at) - timestampMs(b.created_at) || a.id.localeCompare(b.id));

  if (!live.length) {
    return {
      items: messages.map((message) => ({ kind: 'message', key: message.id, message })),
      trailingApprovals: [],
    };
  }

  const items: ChatFeedItem[] = [];
  let approvalIdx = 0;
  for (const message of messages) {
    const msgTime = timestampMs(message.created_at);
    while (approvalIdx < live.length && timestampMs(live[approvalIdx].created_at) < msgTime) {
      const approval = live[approvalIdx];
      items.push({ kind: 'approval', key: `apr:${approval.id}`, approval });
      approvalIdx += 1;
    }
    items.push({ kind: 'message', key: message.id, message });
  }
  return {
    items,
    trailingApprovals: live.slice(approvalIdx),
  };
}
