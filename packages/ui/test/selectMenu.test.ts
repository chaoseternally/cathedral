import test from 'node:test';
import assert from 'node:assert/strict';
import { filterSelectOptions, nextActiveIndex } from '../src/selectMenu.ts';

const options = [
  { value: 'opencode-go::deepseek', label: 'DeepSeek V4.1 Flash', hint: 'opencode-go · 1000k' },
  { value: 'fake::fake-default', label: 'Fake LLM', hint: 'fake · 128k' },
  { value: 'agy-acp::test-model', label: 'Test ACP', hint: 'agy-acp · 100k' },
];

test('filterSelectOptions searches model name, provider and id', () => {
  assert.deepEqual(filterSelectOptions(options, 'deepseek').map((o) => o.label), ['DeepSeek V4.1 Flash']);
  assert.deepEqual(filterSelectOptions(options, 'agy').map((o) => o.label), ['Test ACP']);
  assert.deepEqual(filterSelectOptions(options, 'fake::').map((o) => o.label), ['Fake LLM']);
  assert.equal(filterSelectOptions(options, '   ').length, options.length);
  assert.equal(filterSelectOptions(options, 'nothing').length, 0);
});

test('filterSelectOptions searches group names', () => {
  const grouped = [{ value: 'model', label: 'Model', group: 'Local models' }];
  assert.deepEqual(filterSelectOptions(grouped, 'local'), grouped);
});

test('nextActiveIndex wraps in both directions and survives an empty list', () => {
  assert.equal(nextActiveIndex(0, 3, -1), 2);
  assert.equal(nextActiveIndex(2, 3, 1), 0);
  assert.equal(nextActiveIndex(0, 0, 1), 0);
});
