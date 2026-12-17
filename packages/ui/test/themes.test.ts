import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { THEMES, isDarkTheme, resolveThemeId } from '../src/composables/useUiShell.ts';

const tokensCss = fs.readFileSync(
  path.resolve(import.meta.dirname, '../src/ui/tokens.css'),
  'utf8',
);

function parseThemeBlocks(css: string): Map<string, Map<string, string>> {
  const blocks = new Map<string, Map<string, string>>();
  const re = /\[data-ds-theme="([a-z0-9-]+)"\],\s*\n\[data-theme="\1"\]\s*\{([\s\S]*?)\n\}/g;
  for (const match of css.matchAll(re)) {
    const id = match[1];
    const vars = new Map<string, string>();
    for (const line of match[2].matchAll(/^\s*(--ds-[a-z0-9-]+|color-scheme)\s*:\s*([^;]+);/gm)) {
      vars.set(line[1], line[2].trim());
    }
    blocks.set(id, vars);
  }
  return blocks;
}

function luminance(hex: string): number {
  const channels = [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16) / 255);
  const linear = channels.map((c) => (c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4));
  return 0.2126 * linear[0] + 0.7152 * linear[1] + 0.0722 * linear[2];
}

function contrast(a: string, b: string): number {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x);
  return (hi + 0.05) / (lo + 0.05);
}

const themeBlocks = parseThemeBlocks(tokensCss);

test('THEMES contains the 2 Blooming defaults plus 11 popular themes with unique IDs', () => {
  assert.equal(THEMES.length, 13);
  const ids = new Set(THEMES.map((t) => t.id));
  assert.equal(ids.size, THEMES.length);
  for (const theme of THEMES) {
    assert.equal(theme.swatches.length, 5, theme.id);
    assert.ok(themeBlocks.has(theme.id), `Missing tokens.css block for ${theme.id}`);
    assert.equal(themeBlocks.get(theme.id)?.get('color-scheme'), theme.scheme, theme.id);
  }
});

test('all built-in themes define identical --ds-* token sets', () => {
  const baseline = [...(themeBlocks.get('blooming-dark')?.keys() ?? [])].sort();
  assert.ok(baseline.length > 30);
  for (const [id, vars] of themeBlocks) {
    assert.deepEqual([...vars.keys()].sort(), baseline, `Token mismatch in ${id}`);
  }
});

test('all built-in themes satisfy WCAG AA (>= 4.5) text and semantic contrast floors', () => {
  const surfaces = ['--ds-bg', '--ds-bg-panel', '--ds-bg-elev'] as const;
  const inks = ['--ds-text', '--ds-text-muted', '--ds-text-dim'] as const;
  const fgPairs = [
    ['--ds-accent', '--ds-accent-fg'],
    ['--ds-ok', '--ds-ok-fg'],
    ['--ds-warn', '--ds-warn-fg'],
    ['--ds-err', '--ds-err-fg'],
    ['--ds-info', '--ds-info-fg'],
  ] as const;
  const semanticOnBg = ['--ds-accent', '--ds-ok', '--ds-warn', '--ds-err', '--ds-info', '--ds-branch', '--ds-hunk'] as const;

  for (const theme of THEMES) {
    const vars = themeBlocks.get(theme.id)!;
    for (const surface of surfaces) {
      const bg = vars.get(surface)!;
      for (const ink of inks) {
        const ratio = contrast(vars.get(ink)!, bg);
        assert.ok(ratio >= 4.5, `${theme.id}: ${ink} on ${surface} contrast ${ratio.toFixed(2)} < 4.5`);
      }
    }
    for (const [bgKey, fgKey] of fgPairs) {
      const ratio = contrast(vars.get(fgKey)!, vars.get(bgKey)!);
      assert.ok(ratio >= 4.5, `${theme.id}: ${fgKey} on ${bgKey} contrast ${ratio.toFixed(2)} < 4.5`);
    }
    for (const role of semanticOnBg) {
      for (const surface of ['--ds-bg', '--ds-bg-elev'] as const) {
        const ratio = contrast(vars.get(role)!, vars.get(surface)!);
        assert.ok(ratio >= 4.5, `${theme.id}: ${role} on ${surface} contrast ${ratio.toFixed(2)} < 4.5`);
      }
    }
  }
});

test('resolveThemeId and isDarkTheme handle built-ins, aliases, and unknown values', () => {
  assert.equal(resolveThemeId('catppuccin-mocha'), 'catppuccin-mocha');
  assert.equal(resolveThemeId('catppuccin-latte'), 'catppuccin-latte');
  assert.equal(resolveThemeId('fuji-morning'), 'blooming-light');
  assert.equal(resolveThemeId('unknown-theme'), 'blooming-dark');
  assert.equal(resolveThemeId(null), 'blooming-dark');

  assert.equal(isDarkTheme('blooming-dark'), true);
  assert.equal(isDarkTheme('blooming-light'), false);
  assert.equal(isDarkTheme('catppuccin-mocha'), true);
  assert.equal(isDarkTheme('catppuccin-latte'), false);
  assert.equal(isDarkTheme('vesper'), true);
  assert.equal(isDarkTheme('oxocarbon'), true);
});
