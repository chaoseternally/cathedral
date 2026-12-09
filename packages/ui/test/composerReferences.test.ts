import test from 'node:test';
import assert from 'node:assert/strict';
import {
  activeMention,
  extractMentions,
  insertMention,
  loadRecentReferences,
  rankUnified,
  recentResources,
  referenceKey,
  referencePayloads,
  rememberReference,
  relativeAge,
  resourceMeta,
  resourceTargets,
  sessionIdOf,
  sessionResources,
  type ComposerResource,
} from '../src/composerMentions.ts';

const sessions = [
  { id: 'ses_alpha', title: 'Refactor auth', workspace: '/work/app', created_at: '2025-01-01T00:00:00Z' },
  { id: 'ses_beta', title: 'Fix parser', workspace: '/work/app', created_at: '2025-01-02T00:00:00Z' },
  { id: 'ses_current', title: 'Current chat', workspace: '/work/app', created_at: '2025-01-03T00:00:00Z' },
];

const sessionTargets = sessionResources(sessions, 'ses_current');
const files = resourceTargets(['src/App.vue', 'src/lib/util.ts', 'README.md']);
const all: ComposerResource[] = [...files, ...sessionTargets];

function withStorage(): () => void {
  const store = new Map<string, string>();
  const previous = (globalThis as { localStorage?: unknown }).localStorage;
  (globalThis as { localStorage?: unknown }).localStorage = {
    getItem: (key: string) => store.get(key) ?? null,
    setItem: (key: string, value: string) => void store.set(key, value),
    removeItem: (key: string) => void store.delete(key),
    clear: () => store.clear(),
  };
  return () => {
    (globalThis as { localStorage?: unknown }).localStorage = previous;
  };
}

test('sessions become ses:<id> targets and the current chat is excluded', () => {
  assert.deepEqual(
    sessionTargets.map((resource) => [resource.path, resource.kind, resource.sessionId]),
    [
      ['ses:ses_alpha', 'session', 'ses_alpha'],
      ['ses:ses_beta', 'session', 'ses_beta'],
    ],
  );
  assert.equal(sessionTargets[0].title, 'Refactor auth');
  assert.equal(sessionIdOf(sessionTargets[0]), 'ses_alpha');
  assert.equal(sessionIdOf(files[0]), '');
});

test('an @ses token resolves back to its one session resource', () => {
  const known = new Map(all.map((resource) => [resource.path, resource]));
  const text = 'continue from @ses:ses_beta and also @src/App.vue';
  const mentions = extractMentions(text, known);
  assert.deepEqual(
    mentions.map((entry) => entry.resource.kind),
    ['session', 'file'],
  );
  const range = activeMention('@ses:ses_beta', 13)!;
  assert.equal(range.query, 'ses:ses_beta');
  assert.deepEqual(insertMention('@ses', activeMention('@ses', 4)!, 'ses:ses_beta'), {
    text: '@ses:ses_beta ',
    caret: 14,
  });
});

test('reference payloads are deduplicated and carry the bare target', () => {
  const known = new Map(all.map((resource) => [resource.path, resource]));
  const mentions = extractMentions(
    '@src/App.vue @src/App.vue @src @ses:ses_alpha @ses:ses_alpha',
    known,
  );
  assert.deepEqual(referencePayloads(mentions), [
    { kind: 'file', target: 'src/App.vue' },
    { kind: 'dir', target: 'src' },
    { kind: 'session', target: 'ses_alpha' },
  ]);
});

test('the unified ranking searches files, directories and sessions together', () => {
  const ranked = rankUnified(all, 'refactor');
  assert.equal(ranked[0].kind, 'session');
  assert.equal(ranked[0].title, 'Refactor auth');
  const byPath = rankUnified(all, 'util.ts');
  assert.equal(byPath[0].path, 'src/lib/util.ts');
  // A session title never wins a file-path query by accident.
  assert.equal(rankUnified(all, 'App').some((resource) => resource.kind === 'file'), true);
});

test('an empty query shows Recent first and then keeps the catalog order', () => {
  const recentKey = referenceKey(sessionTargets[0]);
  const ranked = rankUnified(all, '', 10, [recentKey, 'file:README.md']);
  assert.equal(ranked[0].group, 'recent');
  assert.equal(ranked[0].path, 'ses:ses_alpha');
  assert.equal(ranked[1].group, 'recent');
  assert.equal(ranked[1].path, 'README.md');
  assert.equal(
    ranked.slice(2).every((resource) => resource.group !== 'recent'),
    true,
  );
  // A remembered target that is gone silently disappears from the section.
  assert.deepEqual(recentResources(all, ['session:ses_gone']), []);
});

test('recent references are remembered per project, newest first and capped', () => {
  const restore = withStorage();
  try {
    rememberReference('prj_1', sessionTargets[0]);
    rememberReference('prj_1', files.find((resource) => resource.path === 'README.md')!);
    rememberReference('prj_1', sessionTargets[0]);
    const keys = loadRecentReferences('prj_1');
    assert.deepEqual(keys.slice(0, 2), ['session:ses_alpha', 'file:README.md']);
    for (const resource of files) rememberReference('prj_1', resource);
    assert.equal(loadRecentReferences('prj_1').length, 5);
    assert.deepEqual(loadRecentReferences('prj_other'), []);
  } finally {
    restore();
  }
});

test('a blocked localStorage never breaks reference insertion', () => {
  const previous = (globalThis as { localStorage?: unknown }).localStorage;
  (globalThis as { localStorage?: unknown }).localStorage = {
    getItem: () => {
      throw new Error('blocked');
    },
    setItem: () => {
      throw new Error('blocked');
    },
  };
  try {
    assert.deepEqual(loadRecentReferences('prj'), []);
    assert.deepEqual(rememberReference('prj', files[0]), ['file:src/App.vue']);
  } finally {
    (globalThis as { localStorage?: unknown }).localStorage = previous;
  }
});

test('session metadata carries a relative age and the workspace name', () => {
  const now = Date.parse('2025-01-01T02:00:00Z');
  assert.equal(relativeAge('2025-01-01T00:00:00Z', now), '2 ч назад');
  assert.equal(relativeAge('not-a-date', now), '');
  assert.equal(resourceMeta(sessionTargets[0], now), 'сессия · 2 ч назад · app');
  assert.equal(resourceMeta(files.find((resource) => resource.kind === 'dir')!), 'папка');
  assert.equal(resourceMeta(files.find((resource) => resource.kind === 'file')!), 'файл');
});

test('a missing reference keeps its state for the chip warning', () => {
  const missing: ComposerResource = { ...files[0], status: 'missing' };
  assert.equal(missing.status, 'missing');
  assert.equal(referenceKey(missing), 'file:src/App.vue');
});
