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
 * `ui` form was submitted, so the user bubble can re-render that form
 * read-only with these values (see ChatMessage.vue / UiBlock.vue).
 */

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

function formatReplyValue(value: unknown): string {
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
  if (entries.length === 0) return '(без значений)';
  return entries.map(([name, value]) => `${name}: ${formatReplyValue(value)}`).join('\n');
}
