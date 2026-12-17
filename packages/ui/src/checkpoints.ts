import { t } from './i18n/index.ts';
import type {
  CheckpointPreview,
  CheckpointPreviewFile,
  MessageNode,
  RewindMode,
  SessionCheckpoint,
} from './types';

/**
 * Pure helpers for file checkpoints and the Rewind dialog.
 *
 * A `pre_turn` checkpoint is bound to the user message it preceded, so the
 * Rewind button and the "also rewind files" checkboxes look the checkpoint
 * up by message id. Safety checkpoints carry an empty `message_id`: they
 * exist only so a file rewind can be undone through its id.
 */

/** The newest `pre_turn` checkpoint taken before `messageId`, if any. */
export function checkpointForMessage(
  checkpoints: readonly SessionCheckpoint[],
  messageId: string,
): SessionCheckpoint | null {
  if (!messageId) return null;
  const bound = checkpoints.filter((checkpoint) => checkpoint.message_id === messageId);
  if (!bound.length) return null;
  const preTurn = bound.filter((checkpoint) => checkpoint.kind === 'pre_turn');
  return preTurn[preTurn.length - 1] ?? bound[bound.length - 1];
}

/** Whether the Rewind affordance shows for a checkpointed message. */
export function canRewind(checkpoint: SessionCheckpoint | null, streaming: boolean): boolean {
  return Boolean(checkpoint?.git_available) && !streaming;
}

/** The user message whose checkpoint gates a regenerate of `message`. */
export function checkpointForRegenerate(
  checkpoints: readonly SessionCheckpoint[],
  message: MessageNode,
): SessionCheckpoint | null {
  if (message.author === 'user') return checkpointForMessage(checkpoints, message.id);
  return checkpointForMessage(checkpoints, message.parent_id ?? '');
}

export const REWIND_MODES: readonly { mode: RewindMode; label: string; hint: string }[] = [
  { mode: 'both', get label() { return t('chatAndFiles'); }, get hint() { return t('restoreChatAndFilesToThis'); } },
  { mode: 'chat', get label() { return t('chatOnly'); }, get hint() { return t('rewindTheConversationAndKeepFiles'); } },
  { mode: 'files', get label() { return t('filesOnly'); }, get hint() { return t('restoreFilesAndKeepTheConversation'); } },
];

export function rewindModeLabel(mode: RewindMode): string {
  return REWIND_MODES.find((entry) => entry.mode === mode)?.label ?? mode;
}

/** Rewind-side meaning of a preview status: what the restore will do. */
export function previewStatusLabel(status: string): string {
  if (status === 'added') return t('willBeRestored');
  if (status === 'deleted') return t('willBeDeleted');
  return t('willChange');
}

/** `+additions −deletions` for one preview file (binary files stay `0`). */
export function formatPreviewChange(file: Pick<CheckpointPreviewFile, 'additions' | 'deletions'>): string {
  return `+${file.additions} −${file.deletions}`;
}

/** Totals of a preview, falling back to summing its files when absent. */
export function previewTotals(preview: Pick<CheckpointPreview, 'files' | 'additions' | 'deletions'>): {
  additions: number;
  deletions: number;
  files: number;
} {
  const additions = preview.additions || preview.files.reduce((sum, file) => sum + (file.additions || 0), 0);
  const deletions = preview.deletions || preview.files.reduce((sum, file) => sum + (file.deletions || 0), 0);
  return { additions, deletions, files: preview.files.length };
}

/**
 * Whether the "put the prompt back into the composer" option applies: only
 * a chat-moving rewind (both/chat) aimed at a user turn offers it.
 */
export function canRestorePrompt(message: MessageNode | null | undefined, mode: RewindMode): boolean {
  return Boolean(message && message.author === 'user' && mode !== 'files');
}
