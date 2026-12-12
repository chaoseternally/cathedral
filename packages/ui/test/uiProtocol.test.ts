import assert from 'node:assert/strict';
import { register } from 'node:module';
import test from 'node:test';

// UI sources use bundler-style extensionless imports.
register('./ts-extension-hooks.mjs', import.meta.url);
const { parseUi, uiGuide, UI_LIMITS } = await import('../src/widgets/protocol.ts');

const j = (v: unknown) => JSON.stringify(v);
const throwsWith = (source: string, pattern: RegExp) =>
  assert.throws(() => parseUi(source), pattern);

test('parseUi: standalone leaves at the root', () => {
  assert.deepEqual(parseUi(j({ t: 'button', label: 'Yes', value: 'yes' })), {
    t: 'button',
    label: 'Yes',
    value: 'yes',
  });
  assert.deepEqual(parseUi(j({ t: 'stat', label: 'Revenue', value: 1200, tone: 'success' })), {
    t: 'stat',
    label: 'Revenue',
    value: 1200,
    tone: 'success',
  });
  assert.deepEqual(parseUi(j({ t: 'stat', label: 'Quota', value: '80%' })), {
    t: 'stat',
    label: 'Quota',
    value: '80%',
  });
  assert.deepEqual(parseUi(j({ t: 'chips', items: ['a', 'b'] })), { t: 'chips', items: ['a', 'b'] });
  assert.deepEqual(parseUi(j({ t: 'steps', items: ['start', 'done'] })), {
    t: 'steps',
    items: ['start', 'done'],
  });
});

test('parseUi: containers nest and keep titles', () => {
  const parsed = parseUi(
    j({
      t: 'row',
      title: 'Header',
      c: [
        { t: 'card', title: 'Sales', c: [{ t: 'stat', label: 'Total', value: 42 }] },
        {
          t: 'columns',
          c: [
            { t: 'chips', items: ['x'] },
            { t: 'button', label: 'Go', value: 'go' },
          ],
        },
      ],
    }),
  );
  assert.deepEqual(parsed, {
    t: 'row',
    title: 'Header',
    c: [
      { t: 'card', title: 'Sales', c: [{ t: 'stat', label: 'Total', value: 42 }] },
      {
        t: 'columns',
        c: [
          { t: 'chips', items: ['x'] },
          { t: 'button', label: 'Go', value: 'go' },
        ],
      },
    ],
  });
});

test('parseUi: tabs require titled cards', () => {
  const parsed = parseUi(
    j({
      t: 'tabs',
      c: [
        { t: 'card', title: 'One', c: [{ t: 'stat', label: 'A', value: 1 }] },
        { t: 'card', title: 'Two', c: [{ t: 'chips', items: ['y'] }] },
      ],
    }),
  );
  assert.equal(parsed.t, 'tabs');
  throwsWith(
    j({ t: 'tabs', c: [{ t: 'card', c: [{ t: 'stat', label: 'A', value: 1 }] }] }),
    /\$\.c\[0\]\.title: card in tabs requires a title/,
  );
  throwsWith(j({ t: 'tabs', c: [{ t: 'stat', label: 'A', value: 1 }] }), /\$\.c\[0\]\.t:/);
  throwsWith(j({ t: 'tabs', c: [] }), /\$\.c: c must not be empty/);
});

test('parseUi: charts', () => {
  const items = [
    { label: 'Jan', value: 3 },
    { label: 'Feb', value: -1 },
  ];
  assert.deepEqual(parseUi(j({ t: 'line', items })), { t: 'line', items });
  assert.deepEqual(parseUi(j({ t: 'bars', items: [{ label: 'A', value: 0 }] })), {
    t: 'bars',
    items: [{ label: 'A', value: 0 }],
  });
  throwsWith(j({ t: 'bars', items }), /\$\.items\[1\]\.value: value must be >= 0/);
  throwsWith(
    j({ t: 'donut', items: [{ label: 'A', value: 0 }] }),
    /\$\.items: donut values must sum to a positive total/,
  );
  throwsWith(j({ t: 'donut', items: [{ label: 'A', value: 1, extra: 2 }] }), /\$\.items\[0\]\.extra:/);
  throwsWith(j({ t: 'bars', items: [] }), /\$\.items: items must not be empty/);
  throwsWith(j({ t: 'line', items: [{ label: 'A' }] }), /\$\.items\[0\]\.value:/);
});

test('parseUi: form with every field type', () => {
  const parsed = parseUi(
    j({
      t: 'form',
      title: 'Profile',
      c: [
        { t: 'field', name: 'name', label: 'Name', type: 'text', required: true, initial: '' },
        { t: 'field', name: 'age', label: 'Age', type: 'number', min: 0, max: 120, step: 1, initial: 30 },
        { t: 'field', name: 'score', label: 'Score', type: 'slider', min: 0, max: 10, initial: 5 },
        { t: 'field', name: 'color', label: 'Color', type: 'select', options: ['red', 'blue'], initial: 'red' },
        { t: 'field', name: 'size', label: 'Size', type: 'radio', options: ['S', 'M'] },
        { t: 'field', name: 'active', label: 'Active', type: 'switch', initial: true },
        { t: 'field', name: 'tags', label: 'Tags', type: 'checks', options: ['a', 'b'], initial: ['a'] },
        { t: 'field', name: 'view', label: 'View', type: 'segmented', options: ['list', 'grid'], initial: 'list' },
      ],
    }),
  );
  assert.equal(parsed.t, 'form');
  if (parsed.t === 'form') {
    assert.equal(parsed.c.length, 8);
    assert.deepEqual(parsed.c[6], {
      t: 'field',
      name: 'tags',
      label: 'Tags',
      type: 'checks',
      options: ['a', 'b'],
      initial: ['a'],
    });
  }
});

test('parseUi: fields may be nested inside a form subtree', () => {
  const parsed = parseUi(
    j({
      t: 'form',
      c: [
        { t: 'card', title: 'Main', c: [{ t: 'row', c: [{ t: 'field', name: 'x', label: 'X', type: 'text' }] }] },
      ],
    }),
  );
  assert.equal(parsed.t, 'form');
});

test('uiGuide example parses', () => {
  assert.equal(
    parseUi(
      '{"t":"form","title":"Profile","c":[{"t":"field","name":"age","label":"Age","type":"number","min":0,"max":120,"initial":30}]}',
    ).t,
    'form',
  );
});

test('parseUi: rejects malformed sources with paths', () => {
  throwsWith('', /\$: source must not be empty/);
  throwsWith('   ', /\$: source must not be empty/);
  throwsWith('{not json', /\$: invalid JSON/);
  throwsWith('[]', /\$: node must be an object/);
  throwsWith('42', /\$: node must be an object/);
  throwsWith(j({ t: 'nope' }), /\$\.t: unknown node type "nope"/);
  throwsWith(j({ label: 'x' }), /\$\.t:/);
  throwsWith(j({ t: 'stat', label: 'A', value: 1, href: 'x' }), /\$\.href: unknown property "href"/);
  throwsWith(
    j({ t: 'card', c: [{ t: 'stat', value: 1 }] }),
    /\$\.c\[0\]\.label: label must be a string/,
  );
  throwsWith(j({ t: 'stat', label: 'A', value: 1, tone: 'info' }), /\$\.tone:/);
  throwsWith(j({ t: 'stat', label: 'A', value: true }), /\$\.value: value must be a string or number/);
  throwsWith(j({ t: 'stat', label: '  ', value: 1 }), /\$\.label: label must not be empty/);
  throwsWith(j({ t: 'chips', items: 'a' }), /\$\.items: items must be an array of strings/);
  throwsWith(j({ t: 'chips', items: [] }), /\$\.items: items must not be empty/);
  throwsWith(j({ t: 'card', c: [] }), /\$\.c: c must not be empty/);
  throwsWith(j({ t: 'card' }), /\$\.c: c must be an array of nodes/);
  throwsWith(j({ t: 'button', label: 'Go' }), /\$\.value: value must be a string/);
  // JSON numbers that overflow to Infinity are rejected.
  throwsWith('{"t":"stat","label":"A","value":1e999}', /\$\.value: value must be a finite number/);
});

test('parseUi: placement rules for form, field, and button', () => {
  throwsWith(
    j({ t: 'card', c: [{ t: 'form', c: [{ t: 'field', name: 'x', label: 'X', type: 'text' }] }] }),
    /\$\.c\[0\]: form is only allowed at the root/,
  );
  throwsWith(j({ t: 'field', name: 'x', label: 'X', type: 'text' }), /\$: field is only allowed inside a form/);
  throwsWith(
    j({ t: 'card', c: [{ t: 'field', name: 'x', label: 'X', type: 'text' }] }),
    /\$\.c\[0\]: field is only allowed inside a form/,
  );
  throwsWith(
    j({ t: 'form', c: [{ t: 'stat', label: 'A', value: 1 }] }),
    /\$: form must contain at least one field/,
  );
  throwsWith(
    j({
      t: 'form',
      c: [
        { t: 'field', name: 'x', label: 'X', type: 'text' },
        { t: 'button', label: 'Send', value: 'send' },
      ],
    }),
    /\$\.c\[1\]: button is a standalone node/,
  );
});

test('parseUi: duplicate field names are rejected', () => {
  throwsWith(
    j({
      t: 'form',
      c: [
        { t: 'field', name: 'x', label: 'X', type: 'text' },
        { t: 'card', c: [{ t: 'field', name: 'x', label: 'Again', type: 'text' }] },
      ],
    }),
    /\$\.c\[1\]\.c\[0\]\.name: duplicate field name "x"/,
  );
});

test('parseUi: field shape rules', () => {
  const form = (field: unknown) => j({ t: 'form', c: [field] });
  throwsWith(form({ t: 'field', name: 'x', label: 'X', type: 'date' }), /\$\.c\[0\]\.type:/);
  throwsWith(form({ t: 'field', name: 'x y', label: 'X', type: 'text' }), /\$\.c\[0\]\.name:/);
  throwsWith(form({ t: 'field', name: 'x', label: 'X', type: 'select' }), /\$\.c\[0\]\.options:/);
  throwsWith(
    form({ t: 'field', name: 'x', label: 'X', type: 'text', options: ['a'] }),
    /\$\.c\[0\]\.options: options is not allowed/,
  );
  throwsWith(
    form({ t: 'field', name: 'x', label: 'X', type: 'select', options: ['a', 'a'] }),
    /duplicate item/,
  );
  throwsWith(
    form({ t: 'field', name: 'x', label: 'X', type: 'text', min: 1 }),
    /\$\.c\[0\]\.min: min is only allowed/,
  );
  throwsWith(
    form({ t: 'field', name: 'x', label: 'X', type: 'number', min: 10, max: 1 }),
    /\$\.c\[0\]: min must be <= max/,
  );
  throwsWith(
    form({ t: 'field', name: 'x', label: 'X', type: 'number', step: 0 }),
    /\$\.c\[0\]\.step: step must be > 0/,
  );
  throwsWith(
    form({ t: 'field', name: 'x', label: 'X', type: 'text', required: 'yes' }),
    /\$\.c\[0\]\.required: required must be a boolean/,
  );
});

test('parseUi: field initial must match its type', () => {
  const form = (field: unknown) => j({ t: 'form', c: [field] });
  throwsWith(
    form({ t: 'field', name: 'x', label: 'X', type: 'text', initial: 5 }),
    /\$\.c\[0\]\.initial: initial must be a string/,
  );
  throwsWith(
    form({ t: 'field', name: 'x', label: 'X', type: 'switch', initial: 'on' }),
    /\$\.c\[0\]\.initial: initial must be a boolean/,
  );
  throwsWith(
    form({ t: 'field', name: 'x', label: 'X', type: 'slider', min: 0, max: 10, initial: 11 }),
    /\$\.c\[0\]\.initial: initial is outside \[min,max\]/,
  );
  throwsWith(
    form({ t: 'field', name: 'x', label: 'X', type: 'select', options: ['a'], initial: 'b' }),
    /\$\.c\[0\]\.initial: initial must be one of options/,
  );
  throwsWith(
    form({ t: 'field', name: 'x', label: 'X', type: 'checks', options: ['a'], initial: 'a' }),
    /\$\.c\[0\]\.initial: initial must be an array/,
  );
  throwsWith(
    form({ t: 'field', name: 'x', label: 'X', type: 'checks', options: ['a'], initial: ['b'] }),
    /\$\.c\[0\]\.initial\[0\]: initial item must be one of options/,
  );
});

test('parseUi: size, depth, and node-count limits', () => {
  throwsWith(' '.repeat(UI_LIMITS.maxSourceChars + 1), new RegExp(`\\$:`));
  throwsWith(
    j({ t: 'chips', items: Array.from({ length: UI_LIMITS.maxItems + 1 }, (_, i) => `i${i}`) }),
    /\$\.items: items exceeds/,
  );

  // Nest cards well past the depth limit.
  let deep: unknown = { t: 'stat', label: 'A', value: 1 };
  for (let i = 0; i < UI_LIMITS.maxDepth + 2; i += 1) deep = { t: 'card', c: [deep] };
  throwsWith(j(deep), new RegExp(`exceeds maximum nesting depth ${UI_LIMITS.maxDepth}`));

  // Many sibling nodes past the node limit (kept under the children limit
  // by nesting groups, so the node count is what trips).
  const group = { t: 'row', c: Array.from({ length: 60 }, () => ({ t: 'stat', label: 'A', value: 1 })) };
  throwsWith(j({ t: 'card', c: [group, group, group, group, group] }), /exceeds maximum node count/);

  throwsWith(
    j({ t: 'stat', label: 'x'.repeat(UI_LIMITS.maxStringChars + 1), value: 1 }),
    new RegExp(`label exceeds ${UI_LIMITS.maxStringChars} characters`),
  );
});

test('uiGuide: compact, registry-derived, and complete', () => {
  const guide = uiGuide();
  assert.equal(guide, uiGuide(), 'guide is deterministic');
  assert.ok(guide.length < 3000, `guide is compact (got ${guide.length} chars)`);
  assert.match(guide, /```ui\n\{"t":"form"/);
  for (const kind of [
    'table', 'timeline', 'progress', 'sparkline', 'alert',
    'row',
    'columns',
    'card',
    'form',
    'tabs',
    'stat',
    'chips',
    'steps',
    'bars',
    'line',
    'donut',
    'field',
    'button',
  ]) {
    assert.ok(guide.includes(`"${kind}"`), `guide mentions "${kind}"`);
  }
  for (const type of ['text', 'number', 'slider', 'select', 'radio', 'switch', 'checks', 'segmented']) {
    assert.ok(guide.includes(type), `guide mentions field type "${type}"`);
  }
  for (const tone of ['success', 'danger', 'warn']) assert.ok(guide.includes(tone), `guide mentions tone "${tone}"`);
  assert.match(guide, /form is root-only/);
  assert.match(guide, /field only inside form/);
  assert.match(guide, /button is standalone/);
  assert.match(guide, /built-in submit/);
});

test('chart title and unit are optional, validated strings on every chart', () => {
  for (const t of ['bars', 'line', 'donut']) {
    const chart = { t, title: 'Расходы', unit: '$', items: [{ label: 'Пн', value: 12 }] };
    assert.deepEqual(parseUi(j(chart)), chart);
    throwsWith(j({ ...chart, title: 1 }), /\$\.title:/);
    throwsWith(j({ ...chart, unit: ' ' }), /\$\.unit:/);
    throwsWith(j({ ...chart, html: 'x' }), /\$\.html:/);
  }
});

test('session 73: server tabs keep titles and all original data', () => {
  const dashboard = {
    t: 'tabs',
    c: [
      { t: 'card', title: 'Обзор', c: [{ t: 'row', c: [
        { t: 'stat', label: 'CPU', value: '74%' },
        { t: 'stat', label: 'RAM', value: '12,4 из 16 ГБ' },
        { t: 'stat', label: 'Диск', value: '320 из 512 ГБ' },
      ] }] },
      { t: 'card', title: 'Процессы', c: [{
        t: 'bars', title: 'Топ-5 процессов по потреблению RAM, МБ',
        items: [
          { label: 'postgres · 3 280 МБ', value: 3280 },
          { label: 'java · 2 450 МБ', value: 2450 },
          { label: 'node · 1 680 МБ', value: 1680 },
          { label: 'redis-server · 960 МБ', value: 960 },
          { label: 'prometheus · 740 МБ', value: 740 },
        ],
      }] },
      { t: 'card', title: 'Сеть', c: [{
        t: 'line', title: 'Суммарный входящий и исходящий трафик за 12 часов, ГБ за час',
        items: [8.4, 7.2, 6.5, 7.8, 10.6, 15.3, 19.8, 24.1, 21.7, 17.4, 20.2, 22.6]
          .map((value, i) => ({ label: `${12 - i} ч назад`, value })),
      }] },
    ],
  };
  assert.deepEqual(parseUi(j(dashboard)), dashboard);
});

test('readable axes, localized units, currency and bounded stat meters', async () => {
  const { uiNumbers } = await import('../src/widgets/uiNumbers.ts');
  const { format, ticks, gauge } = uiNumbers();
  assert.deepEqual(gauge('74%'), { value: 74, max: 100 });
  assert.deepEqual(gauge('12,4 из 16 ГБ'), { value: 12.4, max: 16 });
  assert.equal(gauge('42 с (−38%)'), undefined);
  assert.equal(gauge(101, '%'), undefined);
  assert.deepEqual(ticks(6.5, 24.1), [5, 10, 15, 20, 25]);
  assert.deepEqual(ticks(-.2, .2), [-.2, -.1, 0, .1, .2]);
  assert.ok(ticks(0, 0).length >= 3);
  assert.equal(format(.3), '0,3');
  assert.equal(format(74, '%').replace(/\s/g, ''), '74%');
  assert.match(format(12.4, 'USD'), /12,40.*\$/);
  const meter = { t: 'stat', label: 'CPU', value: 74, unit: '%', max: 100 };
  assert.deepEqual(parseUi(j(meter)), meter);
  throwsWith(j({...meter, max: 60}), /meter/);
});

test('extended catalogue accepts typed data and rejects malformed nested values', () => {
  const table = { t: 'table', columns: ['Процесс', 'МБ'], rows: [['node', 28], ['redis', 10]] };
  const nodes = [
    table,
    { t: 'timeline', items: [{ time: '12:00', label: 'Запуск' }] },
    { t: 'alert', text: 'Пройдено', tone: 'success' },
    { t: 'progress', label: 'Сборка', value: 0, max: 8 },
    { t: 'sparkline', label: 'Цена', values: [1, 4, -1], unit: 'USD' },
    { t: 'stat', label: 'Цена', value: 4, trend: [1, 4] },
  ];
  const card = { t: 'card', c: nodes };
  assert.deepEqual(parseUi(j(card)), card);
  throwsWith(j({...table, rows: [['node']]}), /rows\[0\]/);
  throwsWith(j({...table, rows: [['node', {}]]}), /rows\[0\]\[1\]/);
  throwsWith(j({...table, columns: ['a', 'a']}), /duplicate/);
  throwsWith(j({...nodes[1], items: [{ time:'12', label:'x', html:'bad' }]}), /unknown property/);
  throwsWith(j({...nodes[2], tone:'unknown'}), /tone/);
  throwsWith(j({...nodes[3], value:9}), /positive max/);
  throwsWith(j({...nodes[4], values:[]}), /values/);
  throwsWith(j({...nodes[5], trend:['bad']}), /trend\[0\]/);
});

test('donut: only omit a redundant percentage for a full percentage distribution', async () => {
  const { uiNumbers } = await import('../src/widgets/uiNumbers.ts');
  const { donutShare } = uiNumbers();
  assert.equal(donutShare(40, 100, '%'), null);
  assert.equal(donutShare(40, 99.99999999999999, '%'), null);
  assert.equal(donutShare(40, 80, '%')?.replace(/\s/g, ''), '50%');
  assert.equal(donutShare(40, 100, 'USD')?.replace(/\s/g, ''), '40%');
});
