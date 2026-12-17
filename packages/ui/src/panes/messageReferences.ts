import { t } from '../i18n/index.ts';
import type { ReferenceSnapshot } from '../types';
import type { CatIconName } from '../ui';

export type ReferenceAction = 'file' | 'session' | 'preview';

/** Icon for a snapshotted reference chip; failed resolutions get the warning icon. */
export function referenceIcon(ref: Pick<ReferenceSnapshot, 'reference_kind' | 'status'>): CatIconName {
  if (ref.status === 'missing' || ref.status === 'truncated') return 'warn';
  if (ref.reference_kind === 'dir') return 'folder';
  if (ref.reference_kind === 'session') return 'message-square';
  return 'file-code';
}

/** Russian kind badge (`файл` / `папка` / `сессия`) for a reference chip. */
export function referenceKindLabel(ref: Pick<ReferenceSnapshot, 'reference_kind'>): string {
  if (ref.reference_kind === 'dir') return t('folder');
  if (ref.reference_kind === 'session') return t('session');
  return t('file');
}

/** Status badge text; empty for a plain `ok` resolution. */
export function referenceStatusLabel(ref: Pick<ReferenceSnapshot, 'status'>): string {
  if (ref.status === 'missing') return 'missing';
  if (ref.status === 'truncated') return 'truncated';
  return '';
}

/**
 * Display name for a reference: the session title when known, otherwise the
 * raw target (workspace path for files/dirs, session id for sessions).
 */
export function referenceDisplayName(
  ref: Pick<ReferenceSnapshot, 'reference_kind' | 'target'>,
  sessionTitle?: string,
): string {
  if (ref.reference_kind === 'session') return sessionTitle?.trim() ? sessionTitle : ref.target;
  return ref.target;
}

/**
 * What clicking a chip does: files open in a code tab and sessions open
 * their chat when they still exist; directories and missing targets fall
 * back to the snapshot preview so the exact sent block stays inspectable.
 */
export function referenceAction(
  ref: Pick<ReferenceSnapshot, 'reference_kind' | 'status'>,
  hasSession: boolean,
): ReferenceAction {
  if (ref.status === 'missing') return 'preview';
  if (ref.reference_kind === 'file') return 'file';
  if (ref.reference_kind === 'session') return hasSession ? 'session' : 'preview';
  return 'preview';
}
