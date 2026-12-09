import { utf8Bytes } from './textAttachments.ts';
import type { ContextEstimateRequest, ContextRefPayload } from './types';

/** The parts of a text draft the forecast needs; the body itself stays local. */
export interface PendingTextDraftLike {
  bytes: number;
  content?: string;
  attachmentId?: string;
}

export interface ContextEstimateParts {
  provider?: string;
  model?: string;
  draft?: string;
  skills?: readonly string[];
  references?: readonly ContextRefPayload[];
  textDrafts?: readonly PendingTextDraftLike[];
}

/**
 * Splits the composer's text drafts for the estimate endpoint: drafts that
 * were already uploaded travel by their attachment id (the daemon measures
 * the stored row), drafts that were never uploaded travel by byte length.
 */
export function splitTextDrafts(
  textDrafts: readonly PendingTextDraftLike[],
): Required<Pick<ContextEstimateRequest, 'text_attachment_ids' | 'text_attachments'>> {
  const text_attachment_ids: string[] = [];
  const text_attachments: { bytes: number }[] = [];
  for (const draft of textDrafts) {
    if (draft.attachmentId) {
      text_attachment_ids.push(draft.attachmentId);
    } else {
      const bytes = draft.bytes > 0 ? draft.bytes : utf8Bytes(draft.content || '');
      text_attachments.push({ bytes });
    }
  }
  return { text_attachment_ids, text_attachments };
}

/**
 * Builds the request of `POST /api/sessions/:id/context/estimate` from the
 * composer's pending state. Empty additions are omitted so a plain draft
 * forecasts exactly like the GET variant; provider/model are only sent
 * together, as the daemon falls back to the session's own pair otherwise.
 */
export function buildContextEstimate(parts: ContextEstimateParts): ContextEstimateRequest {
  const estimate: ContextEstimateRequest = {};
  if (parts.model) {
    estimate.provider = parts.provider || '';
    estimate.model = parts.model;
  }
  if (parts.draft) estimate.draft = parts.draft;
  if (parts.skills?.length) estimate.skills = [...parts.skills];
  if (parts.references?.length) {
    estimate.references = parts.references.map((ref) => ({ kind: ref.kind, target: ref.target }));
  }
  const split = splitTextDrafts(parts.textDrafts || []);
  if (split.text_attachment_ids.length) estimate.text_attachment_ids = split.text_attachment_ids;
  if (split.text_attachments.length) estimate.text_attachments = split.text_attachments;
  return estimate;
}

/** Whether two reference payload lists name the same targets in the same order. */
export function sameReferencePayloads(
  left: readonly ContextRefPayload[],
  right: readonly ContextRefPayload[],
): boolean {
  return (
    left.length === right.length &&
    left.every((ref, index) => ref.kind === right[index].kind && ref.target === right[index].target)
  );
}
