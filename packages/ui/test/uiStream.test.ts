import assert from 'node:assert/strict';
import { register } from 'node:module';
import test from 'node:test';

register('./ts-extension-hooks.mjs', import.meta.url);
const { createUiGroup, diffUi, resolveUi, UiStream } = await import('../src/widgets/uiStream.ts');
const { parseWidgetSegments, groupWidgets } = await import('../src/widgets/parseWidgets.ts');
const { UI_LIMITS } = await import('../src/widgets/protocol.ts');
const { findPendingComposerForm } = await import('../src/composerUiForm.ts');

const stat = { t: 'stat', label: 'a"b\\],}🎉', value: 12 };
const card = { t: 'card', c: [stat] };
const head = '{"t":"row","c":[';
const first = head + JSON.stringify(card);
const second = first + ',' + JSON.stringify(stat);
const block = (code: string, closed = false) => ({ code, title: '', closed });
const fence = (body: string) => ['```ui', body, '```'].join('\n');

test('stream accepts arbitrary chunk boundaries, exposes only complete validated children', () => {
  const stream = new UiStream();
  for (let i = 0; i < first.length; i++) assert.equal(stream.preview(first.slice(0, i)), undefined);
  const one = stream.preview(first);
  assert.deepEqual(one, { t: 'row', c: [card] });
  for (let i = first.length; i < second.length; i++) assert.equal(stream.preview(second.slice(0, i)), one);
  assert.deepEqual(stream.preview(second), { t: 'row', c: [card, stat] });
  assert.deepEqual(stream.preview(second + ']}'), { t: 'row', c: [card, stat] });
  assert.equal(stream.preview(head), undefined);
  assert.deepEqual(stream.preview(head + JSON.stringify(stat)), { t: 'row', c: [stat] });
});

test('progressive chips and donut prefixes preserve strings and wait for a positive total', () => {
  const s = new UiStream();
  const chips = '{"t":"chips","items":["a,]","b"';
  assert.deepEqual(s.preview(chips), { t: 'chips', items: ['a,]', 'b'] });
  const donut = '{"t":"donut","items":[{"label":"a","value":0}';
  assert.equal(s.preview(donut), undefined);
  assert.equal(s.preview(donut + ',{"label":"b","value":2}')?.t, 'donut');
});

test('only new siblings cross the bridge, replacements and broken final trees discard previews', () => {
  const decode = createUiGroup();
  const lead = block(JSON.stringify(stat), true);
  const a = decode([lead, block(first)], true);
  const b = decode([lead, block(second)], true);
  assert.equal(a[0], b[0]);
  assert.deepEqual(diffUi(a, b), [{index: 1, append: [stat]}]);
  const same = decode([lead, block(second + ']}', true)], false);
  assert.deepEqual(diffUi(b, same), []);
  const rewrite = decode([lead, block(head + JSON.stringify(stat))], true);
  assert.deepEqual(diffUi(same, rewrite), [{index: 1, view: rewrite[1]}]);
  const failed = decode([lead, block(first + '],"script":"bad"}', true)], false);
  assert.ok(failed[1].error);
  assert.equal(failed[1].node, undefined);
  assert.deepEqual(diffUi(rewrite, failed), [{index: 1, view: failed[1]}]);
  assert.ok(decode([block(first)], false)[0].error);
});

test('group only adjacent ui blocks across whitespace, preserve titles and HTML isolation', () => {
  const text = [fence('1'), '  ', fence('2').replace('ui', 'ui Second'), 'text', fence('3'),
    '```widget', 'html', '```', '```ui', '4'].join('\n');
  const groups = groupWidgets(parseWidgetSegments(text));
  assert.deepEqual(groups.map(g => g.kind), ['group', 'markdown', 'group', 'widget', 'group']);
  assert.equal(groups[0].blocks.length, 2);
  assert.equal(groups[0].blocks[1].title, 'Second');
  assert.equal(groups[4].blocks[0].closed, false);
});

test('local repair leaves literal punctuation untouched and revalidates every property', () => {
  assert.deepEqual(resolveUi(first), { node: { t: 'row', c: [card] }, repaired: true });
  assert.deepEqual(resolveUi(first + ',],}').node, { t: 'row', c: [card] });
  assert.equal(resolveUi(JSON.stringify(stat)).repaired, false);
  assert.throws(() => resolveUi(first + '],"html":1,}'));
  assert.throws(() => resolveUi('{"t":"chips","items":["abc'));
  assert.throws(() => resolveUi(head + '{"t":"button","label":"Send","value":"yes"}'));
  assert.throws(() => resolveUi(first + ' '.repeat(UI_LIMITS.maxSourceChars)));
  assert.equal(new UiStream().preview(first + ' '.repeat(UI_LIMITS.maxSourceChars)), undefined);
});

test('composer shares repair policy and never activates truncated forms', () => {
  const form = '{"t":"form","c":[{"t":"field","label":"Name","type":"text","name":"name"}]';
  const pending = (json: string) => findPendingComposerForm([{ id: 'a', author: 'assistant', content: fence(json) }]);
  assert.equal(pending(form), null);
  assert.equal(pending(form + ',}')?.messageId, 'a');
});

test('incremental layouts preserve validated references and enforce the cumulative node limit', () => {
  const stream = new UiStream();
  const child = JSON.stringify({ t: 'columns', c: Array.from({length: 63}, () => stat) });
  const tree = (count: number) => head + Array(count).fill(child).join(',');
  const a = stream.preview(tree(1));
  const b = stream.preview(tree(3));
  assert.equal(a.c.length, 1);
  assert.equal(b.c.length, 3);
  assert.equal(a.c[0], b.c[0]);
  assert.equal(stream.preview(tree(4)), b);
  assert.throws(() => resolveUi(tree(4) + ']}'), /maximum node count/);
});

test('a bad chart leaves valid siblings visible, but strict validation and forms still fail closed', () => {
  const bad = { t: 'bars', items: [] };
  const code = JSON.stringify({ t: 'tabs', c: [{t:'card', title:'Обзор', c:[stat, bad]}] });
  assert.throws(() => resolveUi(code));
  const [view] = createUiGroup()([block(code, true)], false);
  assert.match(view.error, /\$\.c\[0\]\.c\[1\]/);
  assert.deepEqual(view.node.c[0].c, [stat]);
  const field = { t:'field', name:'test', type:'text', label:'Имя' };
  const form = JSON.stringify({t:'form', c:[field, bad]});
  assert.equal(createUiGroup()([block(form, true)], false)[0].node, undefined);
});

test('session 77: optional form flag is redundant, field requirements remain strict', () => {
  const c = ['frontend', 'backend', 'database'].map(name => ({
    t: 'field', type: 'select', name, label: name, options: ['A', 'B'], required: true,
  }));
  const form = { t: 'form', title: 'Шаг 2 — Технологии', c: [
    ...c, { t: 'field', type: 'checks', name: 'extras', label: 'Дополнительно', options: ['Redis'] },
  ] };
  const raw = JSON.stringify({ ...form, required: false });
  assert.deepEqual(resolveUi(raw), { node: form, repaired: true });
  assert.equal(findPendingComposerForm([{ id: 'step2', author: 'assistant', content: fence(raw) }])?.code, raw);
  assert.deepEqual(resolveUi(raw.slice(0, -1) + ',}').node, form);
  assert.throws(() => resolveUi(raw.slice(0, -1)));
  for (const flags of [{required: true}, {required: 'false'}, {required: false, script: 'x'}]) {
    assert.throws(() => resolveUi(JSON.stringify({ ...form, ...flags })));
  }
  assert.throws(() => resolveUi(JSON.stringify({ ...form, required: false, c: [c[0], c[0]] })));
});
