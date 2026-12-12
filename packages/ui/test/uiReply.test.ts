import assert from 'node:assert/strict';
import { register } from 'node:module';
import test from 'node:test';

// UI sources use bundler-style extensionless imports.
register('./ts-extension-hooks.mjs', import.meta.url);
const {
  UI_REPLY_KIND,
  UI_REPLY_VERSION,
  buildUiReplySnapshot,
  decodeUiReply,
  encodeUiReply,
  formatUiReplyValues,
} = await import('../src/widgets/uiReply.ts');

const VALUES = {
  name: 'Ada',
  age: 42,
  agree: true,
  tags: ['a', 'b'],
};

test('encodeUiReply: versioned JSON payload round-trips through decodeUiReply', () => {
  const encoded = encodeUiReply('msg-1', VALUES);
  const raw = JSON.parse(encoded) as Record<string, unknown>;
  assert.equal(raw.v, UI_REPLY_VERSION);
  assert.equal(raw.v, 1);
  assert.equal(raw.kind, UI_REPLY_KIND);
  assert.equal(raw.messageId, 'msg-1');
  assert.deepEqual(raw.values, VALUES);

  assert.deepEqual(decodeUiReply(encoded), {
    version: 1,
    kind: 'ui-reply',
    messageId: 'msg-1',
    values: VALUES,
  });
});

test('encodeUiReply: trims nothing from values but detaches the stored copy', () => {
  const values: Record<string, unknown> = { tags: ['a'] };
  const encoded = encodeUiReply('m', values);
  (values.tags as string[]).push('b');
  assert.deepEqual(decodeUiReply(encoded)?.values, { tags: ['a'] });
});

test('encodeUiReply: rejects blank messageId and non-object values', () => {
  assert.throws(() => encodeUiReply('', {}), /messageId/);
  assert.throws(() => encodeUiReply('   ', {}), /messageId/);
  assert.throws(() => encodeUiReply('m', null as unknown as Record<string, unknown>), /values/);
  assert.throws(() => encodeUiReply('m', [] as unknown as Record<string, unknown>), /values/);
  assert.throws(() => encodeUiReply('m', 'x' as unknown as Record<string, unknown>), /values/);
});

test('encodeUiReply: rejects non-JSON-serializable values', () => {
  const circular: Record<string, unknown> = {};
  circular.self = circular;
  assert.throws(() => encodeUiReply('m', circular), /JSON-serializable/);
  assert.throws(() => encodeUiReply('m', { n: 1n }), /JSON-serializable/);
});

test('decodeUiReply: null for plain text and non payload JSON', () => {
  assert.equal(decodeUiReply(''), null);
  assert.equal(decodeUiReply('hello'), null);
  assert.equal(decodeUiReply('{"answer":42}'), null);
  assert.equal(decodeUiReply('[1,2]'), null);
  assert.equal(decodeUiReply('prefix {"v":1,"kind":"ui-reply"}'), null);
  assert.equal(decodeUiReply('{not json'), null);
});

test('decodeUiReply: null for malformed or newer-version payloads', () => {
  const payload = (patch: Record<string, unknown>) =>
    JSON.stringify({ v: 1, kind: 'ui-reply', messageId: 'm', values: {}, ...patch });
  assert.equal(decodeUiReply(payload({ v: 2 })), null);
  assert.equal(decodeUiReply(payload({ v: '1' })), null);
  assert.equal(decodeUiReply(payload({ kind: 'other' })), null);
  assert.equal(decodeUiReply(payload({ messageId: '' })), null);
  assert.equal(decodeUiReply(payload({ messageId: 7 })), null);
  assert.equal(decodeUiReply(payload({ values: [] })), null);
  assert.equal(decodeUiReply(payload({ values: 'x' })), null);
  assert.equal(decodeUiReply(JSON.stringify({ v: 1, kind: 'ui-reply', messageId: 'm' })), null);
});

test('decodeUiReply: tolerates surrounding whitespace only', () => {
  const encoded = encodeUiReply('m', { a: 1 });
  assert.deepEqual(decodeUiReply(`\n ${encoded} \n`)?.values, { a: 1 });
});

const FORM_CODE = JSON.stringify({
  t: 'form',
  title: 'Профиль',
  c: [
    {
      t: 'card',
      c: [
        { t: 'field', name: 'name', label: 'Имя', type: 'text', initial: 'по умолчанию' },
        { t: 'field', name: 'agree', label: 'Согласен', type: 'switch' },
        { t: 'field', name: 'missing', label: 'Не отправлено', type: 'text', initial: 'игнорируется' },
      ],
    },
    {
      t: 'columns',
      c: [
        { t: 'field', name: 'tags', label: 'Теги', type: 'checks', options: ['a', 'b'] },
        { t: 'field', name: 'mode', label: 'Режим', type: 'segmented', options: ['x', 'y'] },
      ],
    },
  ],
});

test('buildUiReplySnapshot: form title, field order/labels, localized switch, actual values only', () => {
  const snapshot = buildUiReplySnapshot(
    { mode: 'y', agree: false, tags: ['a', 'b'], name: 'Ada' },
    FORM_CODE,
  );
  assert.deepEqual(snapshot, {
    title: 'Профиль',
    entries: [
      { name: 'name', label: 'Имя', text: 'Ada' },
      { name: 'agree', label: 'Согласен', text: 'Нет' },
      { name: 'tags', label: 'Теги', text: 'a, b' },
      { name: 'mode', label: 'Режим', text: 'y' },
    ],
  });
  assert.equal(buildUiReplySnapshot({ agree: true }, FORM_CODE)?.entries[0].text, 'Да');
});

test('buildUiReplySnapshot: unexpected submitted keys are kept after known fields, unlocalized', () => {
  const snapshot = buildUiReplySnapshot(
    { extra: 7, name: 'Ada', forged: true, empty: [] },
    FORM_CODE,
  );
  assert.deepEqual(snapshot?.entries, [
    { name: 'name', label: 'Имя', text: 'Ada' },
    { name: 'extra', label: 'extra', text: '7' },
    { name: 'forged', label: 'forged', text: 'true' },
    { name: 'empty', label: 'empty', text: '—' },
  ]);
});

test('buildUiReplySnapshot: null for invalid or non-form code, snapshot for repaired form JSON', () => {
  assert.equal(buildUiReplySnapshot({ name: 'Ada' }, '{not json'), null);
  assert.equal(buildUiReplySnapshot({ name: 'Ada' }, ''), null);
  assert.equal(
    buildUiReplySnapshot({ name: 'Ada' }, JSON.stringify({ t: 'stat', label: 'L', value: 1 })),
    null,
  );
  const trailingComma = '{"t":"form","title":"T","c":[{"t":"field","name":"name","label":"Имя","type":"text"},],}';
  assert.deepEqual(buildUiReplySnapshot({ name: 'Ada' }, trailingComma), {
    title: 'T',
    entries: [{ name: 'name', label: 'Имя', text: 'Ada' }],
  });
});

test('buildUiReplySnapshot: empty submitted values keep the title with no entries', () => {
  assert.deepEqual(buildUiReplySnapshot({}, FORM_CODE), { title: 'Профиль', entries: [] });
});

test('formatUiReplyValues: one line per field, arrays joined, empty marked', () => {
  assert.equal(
    formatUiReplyValues({ name: 'Ada', age: 42, agree: true, tags: ['a', 'b'], meta: { x: 1 }, none: null }),
    'name: Ada\nage: 42\nagree: true\ntags: a, b\nmeta: {"x":1}\nnone: null',
  );
  assert.equal(formatUiReplyValues({}), '(без значений)');
});
