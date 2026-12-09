/**
 * Large clipboard paste handling: thresholds, binary guards, stable names and
 * labels for text attachments. Pure functions only, so the composer stays thin
 * and every rule is unit-tested without a DOM.
 */

import type { AttachmentKind } from './types';

/** OR-triggered paste thresholds: whichever is hit first converts the paste. */
export const PASTE_BYTES_THRESHOLD = 16 * 1024;
export const PASTE_CHARS_THRESHOLD = 12_000;
export const PASTE_LINES_THRESHOLD = 200;

/** Hard cap for one text attachment; above it the daemon rejects the upload. */
export const MAX_TEXT_ATTACHMENT_BYTES = 2 * 1024 * 1024;

/** A converted paste may be unwrapped only while it stays small enough. */
export const MAX_INLINE_BYTES = 64 * 1024;

export const TEXT_ATTACHMENT_MIME = 'text/plain';
/** The `AttachmentKind` a converted paste always uploads as. */
export const TEXT_ATTACHMENT_KIND: AttachmentKind = 'text';

export interface PasteMetrics {
  bytes: number;
  chars: number;
  lines: number;
}

export interface PasteInspection extends PasteMetrics {
  /** Which thresholds were crossed; empty means "keep the paste inline". */
  reasons: string[];
  /** True when the paste becomes a text attachment. */
  large: boolean;
  /** Non-empty when the text must be rejected instead of attached. */
  problem: string;
}

const encoder = new TextEncoder();

/** UTF-8 byte length, the unit the daemon caps and the token meter uses. */
export function utf8Bytes(text: string): number {
  return encoder.encode(text).length;
}

/** Editor convention: a trailing newline opens one more (empty) line. */
export function countLines(text: string): number {
  if (text.length === 0) return 0;
  let lines = 1;
  for (let i = 0; i < text.length; i += 1) {
    if (text.charCodeAt(i) === 10) lines += 1;
  }
  return lines;
}

export function pasteMetrics(text: string): PasteMetrics {
  return { bytes: utf8Bytes(text), chars: text.length, lines: countLines(text) };
}

/** Binary data arrives as clipboard text only by accident: refuse it clearly. */
export function binaryPasteProblem(text: string): string {
  if (text.includes('\u0000')) return 'Вставка содержит двоичные данные (NUL) и не может стать вложением.';
  let controls = 0;
  for (let i = 0; i < text.length; i += 1) {
    const code = text.charCodeAt(i);
    if (code < 0x20 && code !== 9 && code !== 10 && code !== 13) controls += 1;
  }
  if (controls >= 8 && controls * 20 > text.length) {
    return 'Вставка содержит управляющие байты и похожа на двоичные данные.';
  }
  return '';
}

/** Full verdict for one clipboard text: attach, keep inline, or refuse. */
export function inspectPaste(text: string): PasteInspection {
  const metrics = pasteMetrics(text);
  const reasons: string[] = [];
  if (metrics.bytes >= PASTE_BYTES_THRESHOLD) reasons.push(`${Math.round(metrics.bytes / 1024)} KiB`);
  if (metrics.chars >= PASTE_CHARS_THRESHOLD) reasons.push(`${metrics.chars} символов`);
  if (metrics.lines >= PASTE_LINES_THRESHOLD) reasons.push(`${metrics.lines} строк`);
  const problem =
    binaryPasteProblem(text) ||
    (metrics.bytes > MAX_TEXT_ATTACHMENT_BYTES
      ? `Вставка больше ${Math.round(MAX_TEXT_ATTACHMENT_BYTES / (1024 * 1024))} MiB — приложите её файлом.`
      : '');
  return { ...metrics, reasons, large: reasons.length > 0 && !problem, problem };
}

export function isLargePaste(text: string): boolean {
  return inspectPaste(text).large;
}

function isJsonPaste(text: string): boolean {
  const trimmed = text.trim();
  if (!trimmed.startsWith('{') && !trimmed.startsWith('[')) return false;
  try {
    const parsed = JSON.parse(trimmed);
    return typeof parsed === 'object' && parsed !== null;
  } catch {
    return false;
  }
}

const LOG_LINE = /^(\[?\d{4}-\d{2}-\d{2}[T ]|\[?(ERROR|WARN|WARNING|INFO|DEBUG|TRACE|FATAL)\b)/;

function isLogPaste(text: string): boolean {
  const lines = text.split('\n').filter((line) => line.trim().length > 0);
  return lines.length >= 2 && lines.every((line) => LOG_LINE.test(line.trim()));
}

/** `.json` for a JSON document, `.log` for log output, `.txt` otherwise. */
export function pasteExtension(text: string): string {
  if (isJsonPaste(text)) return 'json';
  if (isLogPaste(text)) return 'log';
  return 'txt';
}

/**
 * `pasted-1.txt`-style names, never reusing a name already in the strip, so two
 * pastes in one message stay distinguishable.
 */
export function textAttachmentName(text: string, taken: readonly string[] = []): string {
  const extension = pasteExtension(text);
  const used = new Set(taken.map((name) => name.toLowerCase()));
  for (let index = 1; ; index += 1) {
    const name = `pasted-${index}.${extension}`;
    if (!used.has(name)) return name;
  }
}

/** Human label of a chip: `pasted-1.txt · 45 KiB · 1 240 строк`. */
export function textAttachmentLabel(name: string, bytes: number, lines: number): string {
  const parts = [name, formatBytesShort(bytes)];
  if (lines > 0) parts.push(`${formatCount(lines)} ${plural(lines, 'строка', 'строки', 'строк')}`);
  return parts.join(' · ');
}

function formatCount(value: number): string {
  return String(value).replace(/\B(?=(\d{3})+(?!\d))/g, ' ');
}

function plural(value: number, one: string, few: string, many: string): string {
  const mod100 = value % 100;
  const mod10 = value % 10;
  if (mod100 >= 11 && mod100 <= 14) return many;
  if (mod10 === 1) return one;
  if (mod10 >= 2 && mod10 <= 4) return few;
  return many;
}

function formatBytesShort(bytes: number): string {
  if (bytes >= 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(1)} MiB`;
  if (bytes >= 1024) return `${Math.round(bytes / 1024)} KiB`;
  return `${bytes} B`;
}

/** Token estimate used by the composer for the context meter. */
export function textTokens(bytes: number): number {
  return bytes <= 0 ? 0 : Math.floor(bytes / 4) + 1;
}
