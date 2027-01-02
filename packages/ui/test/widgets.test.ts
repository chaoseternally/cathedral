import assert from 'node:assert/strict';
import { register } from 'node:module';
import test from 'node:test';

// UI sources use bundler-style extensionless imports.
register('./ts-extension-hooks.mjs', import.meta.url);
const { parseWidgetSegments } = await import('../src/widgets/parseWidgets.ts');
const { buildWidgetSrcdoc, readThemeTokens } = await import('../src/widgets/widgetSrcdoc.ts');
const { fnv1aHash, formatWidgetReply } = await import('../src/widgets/useWidgetDoctor.ts');

test('parseWidgetSegments: plain markdown fast path', () => {
  assert.deepEqual(parseWidgetSegments('hello **world**\n'), [
    { kind: 'markdown', text: 'hello **world**\n' },
  ]);
  assert.deepEqual(parseWidgetSegments(''), [{ kind: 'markdown', text: '' }]);
  // A non-widget fence alone is still plain markdown, verbatim.
  const fenced = '```ts\nconst x = 1;\n```\n';
  assert.deepEqual(parseWidgetSegments(fenced), [{ kind: 'markdown', text: fenced }]);
});

test('parseWidgetSegments: single untitled widget', () => {
  assert.deepEqual(parseWidgetSegments('before\n```widget\n<button>1</button>\n```\nafter'), [
    { kind: 'markdown', text: 'before' },
    { kind: 'widget', index: 0, title: '', code: '<button>1</button>', closed: true },
    { kind: 'markdown', text: 'after' },
  ]);
});

test('parseWidgetSegments: titled widget', () => {
  assert.deepEqual(parseWidgetSegments('```widget Calculator\n<div>calc</div>\n```'), [
    { kind: 'widget', index: 0, title: 'Calculator', code: '<div>calc</div>', closed: true },
  ]);
});

test('parseWidgetSegments: unclosed widget is a streaming placeholder', () => {
  assert.deepEqual(parseWidgetSegments('intro\n```widget Chart\npartial code'), [
    { kind: 'markdown', text: 'intro' },
    { kind: 'widget', index: 0, title: 'Chart', code: 'partial code', closed: false },
  ]);
});

test('parseWidgetSegments: 4-backtick widget keeps inner 3-backtick lines', () => {
  const text = ['````widget Outer', '```', 'inner fence', '```', '````', 'tail'].join('\n');
  assert.deepEqual(parseWidgetSegments(text), [
    { kind: 'widget', index: 0, title: 'Outer', code: '```\ninner fence\n```', closed: true },
    { kind: 'markdown', text: 'tail' },
  ]);
});

test('parseWidgetSegments: closing fence must be at least as long as the opening', () => {
  // A 3-backtick line does not close a 4-backtick widget.
  const text = ['````widget Outer', '```', 'still code'].join('\n');
  assert.deepEqual(parseWidgetSegments(text), [
    { kind: 'widget', index: 0, title: 'Outer', code: '```\nstill code', closed: false },
  ]);
  // A longer closing fence does close a shorter opening.
  assert.deepEqual(parseWidgetSegments('```widget\nx\n````'), [
    { kind: 'widget', index: 0, title: '', code: 'x', closed: true },
  ]);
});

test('parseWidgetSegments: widget fence inside a markdown code block is ignored', () => {
  const text = ['````markdown', '```widget Nope', '<p>example</p>', '```', '````', 'done'].join('\n');
  assert.deepEqual(parseWidgetSegments(text), [{ kind: 'markdown', text }]);
});

test('parseWidgetSegments: multiple widgets keep order and indices', () => {
  const text = [
    'a',
    '```widget One',
    '1',
    '```',
    'b',
    '```widget',
    '2',
    '```',
    'c',
  ].join('\n');
  assert.deepEqual(parseWidgetSegments(text), [
    { kind: 'markdown', text: 'a' },
    { kind: 'widget', index: 0, title: 'One', code: '1', closed: true },
    { kind: 'markdown', text: 'b' },
    { kind: 'widget', index: 1, title: '', code: '2', closed: true },
    { kind: 'markdown', text: 'c' },
  ]);
});

test('buildWidgetSrcdoc: strict CSP, theme tokens, and bridge come before the code', () => {
  const code = '<button id="go">Go</button>';
  const srcdoc = buildWidgetSrcdoc(code, 'widget-1', {
    '--bg': '#101010',
    '--surface': '#181b1e',
    '--accent': '#95bcb6',
    '--font-mono': 'ui-monospace, monospace',
  });
  assert.match(
    srcdoc,
    /<meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; font-src data:;">/,
  );
  assert.match(srcdoc, /--bg: #101010;/);
  assert.match(srcdoc, /--surface: #181b1e;/);
  assert.match(srcdoc, /--accent: #95bcb6;/);
  assert.match(srcdoc, /--font-mono: ui-monospace, monospace;/);
  // Base styles for native controls.
  for (const selector of ['html', 'body', 'button', 'input', 'select', 'textarea', 'table', 'th', 'td', 'code', 'pre', 'hr']) {
    assert.ok(srcdoc.includes(selector), `base CSS mentions ${selector}`);
  }
  // Bridge before widget code.
  assert.ok(srcdoc.indexOf('cathedral:reply') < srcdoc.indexOf(code));
  assert.match(srcdoc, /window\.cathedral = Object\.freeze/);
  assert.match(srcdoc, /cathedral\.reply/);
  assert.match(srcdoc, /navigator\.userActivation/);
  assert.match(srcdoc, /userActivation\.isActive/);
  assert.match(srcdoc, /'cathedral:theme'/);
  assert.match(srcdoc, /ResizeObserver/);
  assert.match(srcdoc, /'cathedral:resize'/);
  assert.match(srcdoc, /'cathedral:ready'/);
});

test('buildWidgetSrcdoc: error and CSP violation listeners are wired', () => {
  const srcdoc = buildWidgetSrcdoc('<p>x</p>', 'w1', {});
  assert.match(srcdoc, /addEventListener\('error'/);
  assert.match(srcdoc, /addEventListener\('unhandledrejection'/);
  assert.match(srcdoc, /addEventListener\('securitypolicyviolation'/);
  assert.match(srcdoc, /'cathedral:error'/);
  assert.match(srcdoc, /widgetId/);
  assert.match(srcdoc, /"w1"/);
});

test('readThemeTokens: no document (node) yields no tokens instead of throwing', () => {
  assert.deepEqual(readThemeTokens(), {});
});

test('buildWidgetSrcdoc: propagates active color-scheme to iframe root and live sync', () => {
  const light = buildWidgetSrcdoc('<p>x</p>', 'w-light', {
    '--bg': '#ffffff',
    '--text': '#111827',
    'color-scheme': 'light',
  });
  assert.match(light, /<meta name="color-scheme" content="light">/);
  assert.match(light, /color-scheme:\s*light;/);
  assert.doesNotMatch(light, /:root \{[\s\S]*color-scheme:\s*light dark;/);
  assert.match(light, /key === 'color-scheme'/);

  const fallback = buildWidgetSrcdoc('<p>x</p>', 'w-fallback', {
    'color-scheme': 'invalid; background: red',
  });
  assert.match(fallback, /<meta name="color-scheme" content="light dark">/);
  assert.match(fallback, /:root \{[\s\S]*color-scheme:\s*light dark;/);
});

test('fnv1aHash is deterministic and code-sensitive', () => {
  assert.equal(fnv1aHash('<p>a</p>'), fnv1aHash('<p>a</p>'));
  assert.notEqual(fnv1aHash('<p>a</p>'), fnv1aHash('<p>b</p>'));
  assert.match(fnv1aHash('x'), /^[0-9a-f]{8}$/);
});

test('formatWidgetReply covers label/data combinations', () => {
  assert.equal(formatWidgetReply({ answer: 42 }, 'Итог'), 'Итог: {"answer":42}');
  assert.equal(formatWidgetReply('done', 'Статус'), 'Статус: done');
  assert.equal(formatWidgetReply(undefined, 'Только подпись'), 'Только подпись');
  assert.equal(formatWidgetReply(7), '7');
  assert.equal(formatWidgetReply('plain'), 'plain');
  assert.equal(formatWidgetReply(undefined, undefined), '');
});

test('ui fences respect Markdown boundaries and stream independently of HTML widgets', () => {
  const code = '{"t":"row","c":[]}';
  const example = ['````md', '```ui', code, '```', '````'].join('\n');
  assert.deepEqual(parseWidgetSegments([example, '```ui Stats', code, '```', '```widget', 'x', '```', '```ui', '{'].join('\n')), [
    { kind: 'markdown', text: example },
    { kind: 'ui', index: 0, title: 'Stats', code, closed: true },
    { kind: 'widget', index: 1, title: '', code: 'x', closed: true },
    { kind: 'ui', index: 2, title: '', code: '{', closed: false },
  ]);
});
