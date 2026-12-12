import type { MessageNode } from './types';
import { resolveMessageParts } from './turnParts';
import { parseWidgetSegments } from './widgets/parseWidgets';
import { resolveUi } from './widgets/uiStream';

export interface PendingUiForm {
  messageId: string;
  code: string;
}

export function extractTrailingUiFormCode(text: string): string | null {
  const last = parseWidgetSegments(text.trimEnd()).at(-1);
  return last?.kind === 'ui' && last.closed ? last.code : null;
}

export function isUiFormCode(code: string): boolean {
  try {
    return resolveUi(code).node.t === 'form';
  } catch {
    return false;
  }
}

export function completedFormSource(message?: MessageNode): string | null {
  if (message?.author !== 'assistant' || (message.status && message.status !== 'done')) return null;
  const part = resolveMessageParts(message).at(-1);
  return part?.part_type === 'text' ? extractTrailingUiFormCode(part.text) : null;
}

export function findPendingComposerForm(
  messages: readonly MessageNode[],
  options: { streaming?: boolean } = {},
): PendingUiForm | null {
  const last = messages.at(-1);
  if (options.streaming || !last) return null;
  const code = completedFormSource(last);
  return code && isUiFormCode(code) ? { messageId: last.id, code } : null;
}
