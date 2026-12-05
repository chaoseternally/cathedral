import assert from 'node:assert/strict';
import test from 'node:test';
import { mutedTerminalTheme } from '../src/terminalPalette.ts';
import { terminalPaletteKeys } from '../src/terminalConfig.ts';

const HEX = /^#[0-9a-f]{6}$/;

function luminance(hex: string): number {
  const channels = [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16) / 255);
  const linear = channels.map((c) => (c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4));
  return 0.2126 * linear[0] + 0.7152 * linear[1] + 0.0722 * linear[2];
}

function contrast(a: string, b: string): number {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x);
  return (hi + 0.05) / (lo + 0.05);
}

test('muted palette covers every Ghostty schema key with plain hex colors', () => {
  const values = Object.entries(mutedTerminalTheme);
  assert.equal(values.length, 22);
  for (const [key, value] of values) {
    assert.match(value!, HEX, key);
  }
  for (const key of terminalPaletteKeys) {
    assert.match(mutedTerminalTheme[key]!, HEX, key);
  }
});

test('foreground, ANSI colors and cursor clear their contrast floors on the background', () => {
  const background = mutedTerminalTheme.background!;
  assert.ok(contrast(mutedTerminalTheme.foreground!, background) >= 7);
  assert.ok(contrast(mutedTerminalTheme.cursor!, background) >= 4.5);
  // Index 0 is the deliberate quiet black; every other slot must stay readable.
  // Bright black keeps its own 3:1 floor, as in the source palette.
  const regulars = terminalPaletteKeys.slice(1, 8);
  const brights = terminalPaletteKeys.slice(9);
  for (const key of [...regulars, ...brights]) {
    assert.ok(contrast(mutedTerminalTheme[key]!, background) >= 4.5, key);
  }
  assert.ok(contrast(mutedTerminalTheme.brightBlack!, background) >= 3);
});

test('bright slots are the lighter twin of the same hue, and red stays apart from green', () => {
  for (let index = 1; index < 8; index += 1) {
    const regular = luminance(mutedTerminalTheme[terminalPaletteKeys[index]]!);
    const bright = luminance(mutedTerminalTheme[terminalPaletteKeys[index + 8]]!);
    assert.ok(bright > regular, terminalPaletteKeys[index]);
  }
  const red = mutedTerminalTheme.red!;
  const green = mutedTerminalTheme.green!;
  assert.ok(contrast(red, green) > 1.2);
  assert.notEqual(mutedTerminalTheme.cursor, mutedTerminalTheme.background);
});
