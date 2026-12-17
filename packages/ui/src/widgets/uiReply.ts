import { locale, t } from '../i18n/index.ts';
/**
 * Structured replies to declarative `ui` forms, persisted as versioned JSON
 * in the normal user-message `content` (no extra storage): the content string
 * itself is the versioned payload, so reloads, forks and retries reconstruct
 * the submitted snapshot from the same text the model received.
 *
 * Payload shape (version 1):
 *   { "v": 1, "kind": "ui-reply", "messageId": "<assistant message id>",
 *     "values": { ...form field values... } }
 *
 * `messageId` links the reply to the assistant message whose final fenced
 * `ui` form was submitted, so the user bubble can show a compact read-only
 * snapshot of these values (see ChatMessage.vue); editing the bubble still
 * re-opens the full form via UiBlock.vue.
 */
import { uiNumbers } from './uiNumbers';
import type { FieldNode, UiNode } from './protocol';
import { resolveUi } from './uiStream';

export const UI_REPLY_VERSION = 1;
export const UI_REPLY_KIND = 'ui-reply';

export interface UiReply {
  version: typeof UI_REPLY_VERSION;
  kind: typeof UI_REPLY_KIND;
  /** Id of the assistant message containing the submitted form. */
  messageId: string;
  values: Record<string, unknown>;
}

function isPlainObject(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

/**
 * Encodes form `values` submitted from assistant message `messageId` as the
 * versioned JSON string stored as user-message content. Values are cloned
 * through JSON so the persisted text always decodes back to what was sent.
 *
 * @throws Error when `messageId` is blank, `values` is not a plain object,
 *   or a value is not JSON-serializable (circular, BigInt, …).
 */
export function encodeUiReply(messageId: string, values: Record<string, unknown>): string {
  if (typeof messageId !== 'string' || !messageId.trim()) {
    throw new Error('encodeUiReply: messageId must be a non-empty string');
  }
  if (!isPlainObject(values)) {
    throw new Error('encodeUiReply: values must be a plain object');
  }
  try {
    return JSON.stringify({ v: UI_REPLY_VERSION, kind: UI_REPLY_KIND, messageId, values });
  } catch {
    throw new Error('encodeUiReply: values must be JSON-serializable');
  }
}

/**
 * Decodes a user-message `content` string produced by {@link encodeUiReply}.
 * Returns null for anything else (plain text, other JSON, unknown versions,
 * malformed payloads), so ordinary messages are never misread as form
 * snapshots. The whole content must be the payload (modulo surrounding
 * whitespace) — a JSON snippet inside a sentence stays plain text.
 */
export function decodeUiReply(content: string): UiReply | null {
  if (typeof content !== 'string') return null;
  const trimmed = content.trim();
  if (!trimmed.startsWith('{')) return null;
  let parsed: unknown;
  try {
    parsed = JSON.parse(trimmed);
  } catch {
    return null;
  }
  if (!isPlainObject(parsed)) return null;
  if (parsed.kind !== UI_REPLY_KIND) return null;
  if (parsed.v !== UI_REPLY_VERSION) return null;
  if (typeof parsed.messageId !== 'string' || !parsed.messageId.trim()) return null;
  if (!isPlainObject(parsed.values)) return null;
  return {
    version: UI_REPLY_VERSION,
    kind: UI_REPLY_KIND,
    messageId: parsed.messageId,
    values: parsed.values,
  };
}

const formats = { en: uiNumbers('en'), ru: uiNumbers('ru') };

function formatReplyValue(value: unknown): string {
  if (typeof value === 'number') return formats[locale.value].format(value);
  if (value === null) return 'null';
  if (Array.isArray(value)) return value.map((item) => formatReplyValue(item)).join(', ');
  if (typeof value === 'object') {
    try {
      return JSON.stringify(value);
    } catch {
      return String(value);
    }
  }
  return String(value);
}

/**
 * Human-readable one-line-per-field rendering of submitted values, used as
 * the fallback bubble text when the originating form can no longer be found
 * (message pruned/regenerated) or no longer parses as a form.
 */
export function formatUiReplyValues(values: Record<string, unknown>): string {
  const entries = Object.entries(values ?? {});
  if (entries.length === 0) return t('noValues');
  return entries.map(([name, value]) => `${name}: ${formatReplyValue(value)}`).join('\n');
}

export interface UiReplySnapshotEntry {
  name: string;
  label: string;
  text: string;
}

export interface UiReplySnapshot {
  title?: string;
  entries: UiReplySnapshotEntry[];
}

function collectFormFields(node: UiNode, out: FieldNode[] = []): FieldNode[] {
  if (node.t === 'field') out.push(node);
  else if ('c' in node) for (const child of node.c) collectFormFields(child, out);
  return out;
}

function formatSnapshotValue(field: FieldNode | undefined, value: unknown): string {
  if (field?.type === 'switch' && typeof value === 'boolean') return value ? t('yes') : t('no');
  const text = formatReplyValue(value);
  return text === '' ? '—' : text;
}

// Show submitted values in field order, including extra keys, without applying defaults.
export function buildUiReplySnapshot(
  values: Record<string, unknown>,
  code: string,
): UiReplySnapshot | null {
  if (!isPlainObject(values) || typeof code !== 'string' || !code.trim()) return null;
  let node: UiNode;
  try {
    node = resolveUi(code).node;
  } catch {
    return null;
  }
  if (node.t !== 'form') return null;
  const fields = collectFormFields(node);
  const byName = new Map(fields.map((field) => [field.name, field]));
  const entries: UiReplySnapshotEntry[] = [];
  for (const field of fields) {
    if (Object.hasOwn(values, field.name)) {
      entries.push({ name: field.name, label: field.label, text: formatSnapshotValue(field, values[field.name]) });
    }
  }
  for (const [name, value] of Object.entries(values)) {
    if (!byName.has(name)) entries.push({ name, label: name, text: formatSnapshotValue(undefined, value) });
  }
  const snapshot: UiReplySnapshot = { entries };
  if (node.title) snapshot.title = node.title;
  return snapshot;
}
