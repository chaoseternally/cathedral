import test from 'node:test';
import assert from 'node:assert/strict';
import { buildModelOptions, formatContextTokens, formatTokenCount } from '../src/modelCatalog.ts';
import type { ModelInfo, ProviderStatus } from '../src/types.ts';

function model(id: string, provider: string, contextLimit: number): ModelInfo {
  return { id, name: id, provider, context_limit: contextLimit, output_limit: 0, thinking_modes: [] };
}

function provider(id: string, name: string): ProviderStatus {
  return { id, name, configured: true };
}

test('formatContextTokens renders thousands as k and millions as M', () => {
  assert.equal(formatContextTokens(1000), '1k');
  assert.equal(formatContextTokens(128000), '128k');
  assert.equal(formatContextTokens(262144), '262k');
  assert.equal(formatContextTokens(1000000), '1M');
  assert.equal(formatContextTokens(1048576), '1.05M');
  assert.equal(formatContextTokens(1049000), '1.05M');
  assert.equal(formatContextTokens(20000000), '20M');
  assert.equal(formatContextTokens(0), '');
});

test('formatTokenCount renders usage compactly', () => {
  assert.equal(formatTokenCount(0), '0');
  assert.equal(formatTokenCount(999), '999');
  assert.equal(formatTokenCount(5300), '5.3k');
  assert.equal(formatTokenCount(12800), '12.8k');
  assert.equal(formatTokenCount(128000), '128k');
  assert.equal(formatTokenCount(1048576), '1.05M');
});

test('buildModelOptions groups by provider in provider order', () => {
  const options = buildModelOptions(
    [
      model('deepseek', 'opencode-go', 1000000),
      model('gemini', 'agy-acp', 200000),
      model('no-window', 'opencode-go', 0),
      model('mystery', 'unknown-provider', 1000),
    ],
    [provider('agy-acp', 'Antigravity CLI'), provider('opencode-go', 'OpenCode Go')],
  );
  assert.deepEqual(
    options.map((option) => [option.group, option.label, option.hint]),
    [
      ['Antigravity CLI', 'gemini', '200k'],
      ['OpenCode Go', 'deepseek', '1M'],
      ['unknown-provider', 'mystery', '1k'],
    ],
  );
});

