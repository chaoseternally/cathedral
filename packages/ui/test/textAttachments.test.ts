import test from 'node:test';
import assert from 'node:assert/strict';
import {
  MAX_INLINE_BYTES,
  MAX_TEXT_ATTACHMENT_BYTES,
  PASTE_BYTES_THRESHOLD,
  PASTE_CHARS_THRESHOLD,
  PASTE_LINES_THRESHOLD,
  binaryPasteProblem,
  countLines,
  inspectPaste,
  isLargePaste,
  pasteExtension,
  pasteMetrics,
  textAttachmentLabel,
  textAttachmentName,
  textTokens,
  utf8Bytes,
} from '../src/textAttachments.ts';

const big = (bytes: number) => 'x'.repeat(bytes);

test('small pastes stay inline text', () => {
  const small = 'console.log(1)\nconsole.log(2)';
  assert.equal(isLargePaste(small), false);
  assert.deepEqual(inspectPaste(small).reasons, []);
  assert.equal(inspectPaste(small).problem, '');
  assert.equal(isLargePaste(''), false);
  assert.equal(isLargePaste('a'.repeat(PASTE_CHARS_THRESHOLD - 1)), false);
});

test('each paste threshold converts on its own', () => {
  const byBytes = big(PASTE_BYTES_THRESHOLD);
  assert.equal(isLargePaste(byBytes), true);
  assert.match(inspectPaste(byBytes).reasons.join(' '), /16 KiB/);

  const byChars = 'я'.repeat(PASTE_CHARS_THRESHOLD);
  assert.equal(utf8Bytes(byChars) > PASTE_BYTES_THRESHOLD, true);
  assert.equal(isLargePaste(byChars), true);

  const byLines = Array.from({ length: PASTE_LINES_THRESHOLD }, () => 'a').join('\n');
  assert.equal(inspectPaste(byLines).lines, PASTE_LINES_THRESHOLD);
  assert.equal(isLargePaste(byLines), true);
  assert.match(inspectPaste(byLines).reasons.join(' '), /200 строк/);
});

test('metrics count UTF-8 bytes and lines, not code units', () => {
  assert.equal(utf8Bytes('abc'), 3);
  assert.equal(utf8Bytes('я'), 2);
  assert.equal(utf8Bytes('🙂'), 4);
  assert.equal(countLines(''), 0);
  assert.equal(countLines('one'), 1);
  assert.equal(countLines('one\ntwo'), 2);
  assert.equal(countLines('one\r\ntwo\r\n'), 3);
  assert.deepEqual(pasteMetrics('ab\ncd'), { bytes: 5, chars: 5, lines: 2 });
});

test('CRLF and multi-line pastes are kept verbatim', () => {
  const text = 'first\r\nsecond\r\nthird';
  const inspection = inspectPaste(text);
  assert.equal(inspection.large, false);
  assert.equal(text, 'first\r\nsecond\r\nthird');
  assert.equal(inspection.lines, 3);
});

test('binary payloads are refused instead of attached', () => {
  assert.match(binaryPasteProblem('a\u0000b'), /двоичные/);
  const controls = '\u0001'.repeat(100);
  assert.match(binaryPasteProblem(controls), /управляющие байты/);
  assert.equal(binaryPasteProblem('a\tb\nc\rd'), '');

  const nul = inspectPaste('x'.repeat(PASTE_BYTES_THRESHOLD) + '\u0000');
  assert.equal(nul.large, false);
  assert.match(nul.problem, /двоичные/);
});

test('a paste above the 2 MiB cap is refused, not truncated', () => {
  const huge = inspectPaste(big(MAX_TEXT_ATTACHMENT_BYTES + 1));
  assert.equal(huge.large, false);
  assert.match(huge.problem, /2 MiB/);
  assert.equal(huge.bytes, MAX_TEXT_ATTACHMENT_BYTES + 1);
});

test('names are sequential, extension-aware and unique', () => {
  assert.equal(pasteExtension('{"a":1}'), 'json');
  assert.equal(pasteExtension('[1,2,3]'), 'json');
  assert.equal(pasteExtension('2026-01-01T00:00:00Z boot ok\n2026-01-01T00:00:01Z ready'), 'log');
  assert.equal(pasteExtension('plain words\nmore words'), 'txt');
  assert.equal(pasteExtension('{not json'), 'txt');

  assert.equal(textAttachmentName('hello'), 'pasted-1.txt');
  assert.equal(textAttachmentName('{"a":1}'), 'pasted-1.json');
  assert.equal(textAttachmentName('hello', ['pasted-1.txt']), 'pasted-2.txt');
  assert.equal(textAttachmentName('hello', ['pasted-1.txt', 'pasted-2.txt', 'pasted-3.txt']), 'pasted-4.txt');
  assert.equal(textAttachmentName('hello', ['PASTED-1.TXT']), 'pasted-2.txt');
});

test('chip labels carry name, size and line count', () => {
  assert.equal(textAttachmentLabel('pasted-1.txt', 45 * 1024, 1), 'pasted-1.txt · 45 KiB · 1 строка');
  assert.equal(textAttachmentLabel('pasted-1.txt', 45 * 1024, 1240), 'pasted-1.txt · 45 KiB · 1 240 строк');
  assert.equal(textAttachmentLabel('pasted-2.txt', 12, 0), 'pasted-2.txt · 12 B');
  assert.equal(textAttachmentLabel('pasted-3.txt', 2 * 1024 * 1024, 3), 'pasted-3.txt · 2.0 MiB · 3 строки');
});

test('unwrap cap keeps the textarea responsive', () => {
  assert.equal(MAX_INLINE_BYTES, 64 * 1024);
  assert.equal(MAX_INLINE_BYTES < MAX_TEXT_ATTACHMENT_BYTES, true);
});

test('token estimate matches the daemon heuristic', () => {
  assert.equal(textTokens(0), 0);
  assert.equal(textTokens(4000), 1001);
  assert.equal(textTokens(20000), 5001);
});
