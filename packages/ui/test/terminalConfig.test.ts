import assert from 'node:assert/strict';
import test from 'node:test';
import {
  parseTerminalConfig,
  terminalConfigLimit,
  terminalPaletteKeys,
} from '../src/terminalConfig.ts';

const errors = (source: string) =>
  parseTerminalConfig(source).issues.filter((issue) => issue.severity === 'error');
const warnings = (source: string) =>
  parseTerminalConfig(source).issues.filter((issue) => issue.severity === 'warning');

test('limit is 64 KiB and oversized input short-circuits with a line 1 error', () => {
  assert.equal(terminalConfigLimit, 64 * 1024);
  const over = parseTerminalConfig('a'.repeat(terminalConfigLimit + 1));
  assert.equal(over.issues.length, 1);
  assert.deepEqual(over.issues[0], {
    line: 1,
    severity: 'error',
    message: 'конфиг больше 65536 байт',
  });
  assert.deepEqual(over.options, {});

  const exact = parseTerminalConfig(`#${'a'.repeat(terminalConfigLimit - 1)}`);
  assert.deepEqual(exact.issues, []);
});

test('parses a valid Ghostty config with BOM, CRLF, comments and every supported key', () => {
  const source =
    '\uFEFF# собственный комментарий\r\n' +
    '\r\n' +
    'font-family = "Iosevka Nerd Font"\r\n' +
    'font-family = JetBrains Mono\r\n' +
    'font-size = 13.5\r\n' +
    'cursor-style = bar\r\n' +
    'cursor-style-blink = true\r\n' +
    'background = #0A0B0B\r\n' +
    'foreground = 00ff00\r\n' +
    'cursor-color = #112233\r\n' +
    'cursor-text = #445566\r\n' +
    'selection-background = #778899\r\n' +
    'selection-foreground = #aabbcc\r\n' +
    'palette = 0=#101010\r\n' +
    'palette = 1 = #ff0000\r\n' +
    'palette = 8=00FF00';

  const { options, issues } = parseTerminalConfig(source);
  assert.deepEqual(issues, []);
  assert.equal(options.fontFamily, '"Iosevka Nerd Font", "JetBrains Mono", monospace');
  assert.equal(options.fontSize, 13.5);
  assert.equal(options.cursorStyle, 'bar');
  assert.equal(options.cursorBlink, true);
  assert.deepEqual(options.theme, {
    background: '#0a0b0b',
    foreground: '#00ff00',
    cursor: '#112233',
    cursorAccent: '#445566',
    selectionBackground: '#778899',
    selectionForeground: '#aabbcc',
    black: '#101010',
    red: '#ff0000',
    brightBlack: '#00ff00',
  });
});

test('reports invalid lines with their 1-based line numbers', () => {
  const source = [
    'font-size = 10',
    'nonsense',
    '# комментарий',
    'font-size = 99',
    'cursor-style = triangle',
    'cursor-style-blink = yes',
    'background = #12345',
    'palette = x=#112233',
  ].join('\n');

  assert.deepEqual(
    errors(source).map((issue) => issue.line),
    [2, 4, 5, 6, 7, 8],
  );
  assert.deepEqual(warnings(source), []);
});

test('unsupported and unknown keys only warn and are never applied', () => {
  const source = [
    'custom-shader = /tmp/shader.glsl',
    'command = /bin/zsh',
    'env = FOO=bar',
    'config-file = /tmp/extra.conf',
    'cursor-style = block_hollow',
    'palette = 200=#112233',
    'cell-foreground = #ffffff',
    'cell-background = #000000',
    'unknown-key = "unterminated',
    'font-size = 14',
  ].join('\n');

  const { options, issues } = parseTerminalConfig(source);
  assert.deepEqual(options, { fontSize: 14 });
  assert.equal(issues.length, 9);
  assert.ok(issues.every((issue) => issue.severity === 'warning'));
  assert.deepEqual(
    issues.map((issue) => issue.line),
    [1, 2, 3, 4, 5, 6, 7, 8, 9],
  );
});

test('font-family quotes, escapes and explicit fallback are serialized as a safe CSS list', () => {
  const { options, issues } = parseTerminalConfig(
    ['font-family = "Weird \\"Font\\""', 'font-family = Plain'].join('\n'),
  );
  assert.deepEqual(issues, []);
  assert.equal(options.fontFamily, '"Weird \\"Font\\"", "Plain", monospace');
});

test('font-family rejects malformed quotes for a supported key', () => {
  assert.deepEqual(
    errors('font-family = "unterminated').map((issue) => issue.line),
    [1],
  );
});

test('colors require exactly six hex digits and accept an optional hash', () => {
  const { options } = parseTerminalConfig(
    ['background = 123abc', 'cursor-color = #ABCDEF', 'foreground = #12345'].join('\n'),
  );
  assert.equal(options.theme?.background, '#123abc');
  assert.equal(options.theme?.cursor, '#abcdef');
  assert.equal(options.theme?.foreground, undefined);
  assert.deepEqual(
    errors('foreground = #12345').map((issue) => issue.message),
    ['цвет должен быть в формате #RRGGBB (foreground)'],
  );
});

test('palette applies 0–15, warns for 16–255 and errors on invalid shape and range', () => {
  const source = [
    'palette = 0=#000000',
    'palette = 15=#ffffff',
    'palette = 16=#111111',
    'palette = 255=#222222',
    'palette = 256=#333333',
    'palette = 3=#fff',
    'palette = red=#444444',
  ].join('\n');

  const { options, issues } = parseTerminalConfig(source);
  assert.equal(terminalPaletteKeys[0], 'black');
  assert.equal(terminalPaletteKeys[15], 'brightWhite');
  assert.deepEqual(options.theme, { black: '#000000', brightWhite: '#ffffff' });
  assert.deepEqual(
    issues.map((issue) => [issue.line, issue.severity]),
    [
      [3, 'warning'],
      [4, 'warning'],
      [5, 'error'],
      [6, 'error'],
      [7, 'error'],
    ],
  );
});

test('blank values reset the option, and palette blank resets only palette entries', () => {
  const { options, issues } = parseTerminalConfig(
    [
      'font-size = 12',
      'font-family = Foo',
      'background = #111111',
      'palette = 0=#010101',
      'palette = 1=#020202',
      'font-size =',
      'font-family = ""',
      'background =',
      'palette =',
    ].join('\n'),
  );

  assert.deepEqual(issues, []);
  assert.equal(options.fontSize, undefined);
  assert.equal(options.fontFamily, undefined);
  assert.equal(options.theme, undefined);
});

test('last valid value wins for scalars and cursor style', () => {
  const { options, issues } = parseTerminalConfig(
    [
      'font-size = 10',
      'font-size = 20',
      'cursor-style = block',
      'cursor-style = underline',
      'font-size = nope',
    ].join('\n'),
  );
  assert.equal(options.fontSize, 20);
  assert.equal(options.cursorStyle, 'underline');
  assert.deepEqual(
    errors('font-size = nope\nfont-size = nope').map((issue) => issue.line),
    [1, 2],
  );
  assert.equal(issues.length, 1);
});

test('user config with cursor-color = cell-foreground is draftable (warnings only)', () => {
  const source = [
    'cursor-color = cell-foreground',
    'cursor-opacity = 0.6',
    'background-opacity = 0.9',
    'custom-shader = /tmp/shader.glsl',
  ].join('\n');

  const { options, issues } = parseTerminalConfig(source);
  assert.equal(issues.filter((issue) => issue.severity === 'error').length, 0);
  assert.deepEqual(
    issues.map((issue) => issue.line),
    [1, 2, 3, 4],
  );
  assert.ok(issues.every((issue) => issue.severity === 'warning'));
  assert.deepEqual(options, {});
});

test('cell-foreground/cell-background values are warnings for cursor and selection only', () => {
  const source = [
    'cursor-color = cell-foreground',
    'cursor-text = cell-background',
    'selection-background = cell-foreground',
    'selection-foreground = cell-background',
    'foreground = cell-background',
  ].join('\n');

  const { options, issues } = parseTerminalConfig(source);
  assert.deepEqual(
    issues.map((issue) => [issue.line, issue.severity]),
    [
      [1, 'warning'],
      [2, 'warning'],
      [3, 'warning'],
      [4, 'warning'],
      [5, 'error'],
    ],
  );
  assert.equal(options.theme, undefined);
});
