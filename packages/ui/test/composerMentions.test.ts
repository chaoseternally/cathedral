import test from 'node:test';
import assert from 'node:assert/strict';
import {
  activeMention,
  cleanResourcePath,
  extractMentions,
  insertMention,
  matchDroppedResource,
  normalizeDroppedPath,
  rankResources,
  resourceTargets,
} from '../src/composerMentions.ts';

const files = ['src/App.vue', 'src/lib/util.ts', 'src/lib/format.ts', 'README.md', 'docs/spec.md'];
const resources = resourceTargets(files);

test('resourceTargets derives files and every ancestor folder', () => {
  assert.deepEqual(
    resources.map((entry) => [entry.path, entry.kind]).sort(),
    [
      ['README.md', 'file'],
      ['docs', 'dir'],
      ['docs/spec.md', 'file'],
      ['src', 'dir'],
      ['src/App.vue', 'file'],
      ['src/lib', 'dir'],
      ['src/lib/format.ts', 'file'],
      ['src/lib/util.ts', 'file'],
    ],
  );
  assert.equal(cleanResourcePath('./src//lib/'), 'src/lib');
  assert.equal(cleanResourcePath('/src/lib/'), 'src/lib');
});

test('activeMention opens only on a real token boundary', () => {
  assert.deepEqual(activeMention('see @App', 8), { start: 4, end: 8, query: 'App' });
  assert.deepEqual(activeMention('@', 1), { start: 0, end: 1, query: '' });
  assert.equal(activeMention('@src', 0), null);
  assert.deepEqual(activeMention('(@src', 5), { start: 1, end: 5, query: 'src' });
  assert.equal(activeMention('mail@example.com', 8), null);
  assert.equal(activeMention('@src/App.vue rest', 14), null);
  assert.equal(activeMention('plain text', 10), null);
});

test('insertMention replaces the token and keeps one separator', () => {
  const range = activeMention('see @App more', 8)!;
  assert.deepEqual(insertMention('see @App more', range, 'src/App.vue'), {
    text: 'see @src/App.vue more',
    caret: 16,
  });
  const atEnd = activeMention('@App', 4)!;
  assert.deepEqual(insertMention('@App', atEnd, 'src/App.vue'), {
    text: '@src/App.vue ',
    caret: 13,
  });
  const beforeNewline = activeMention('@App\nnext', 4)!;
  assert.deepEqual(insertMention('@App\nnext', beforeNewline, 'src/App.vue'), {
    text: '@src/App.vue\nnext',
    caret: 12,
  });
});

test('extractMentions returns known paths once and ignores unknown text', () => {
  const known = new Map(resources.map((entry) => [entry.path, entry]));
  const text = 'compare @src/App.vue with @src/lib/util.ts and @src/App.vue, not @nope';
  assert.deepEqual(
    extractMentions(text, known).map((entry) => [entry.resource.path, entry.start]),
    [
      ['src/App.vue', 8],
      ['src/lib/util.ts', 26],
    ],
  );
});

test('extractMentions resolves spaced paths, punctuation and the longest match', () => {
  const known = new Map(
    resourceTargets(['src/my file.ts', 'src/my file.ts.bak', 'docs/spec.md']).map((entry) => [entry.path, entry]),
  );
  assert.deepEqual(
    extractMentions('open @src/my file.ts, and @docs/spec.md.', known).map((entry) => [
      entry.resource.path,
      entry.start,
      entry.end,
    ]),
    [
      ['src/my file.ts', 5, 20],
      ['docs/spec.md', 26, 39],
    ],
  );
  assert.deepEqual(
    extractMentions('@src/my file.ts.bak now', known).map((entry) => entry.resource.path),
    ['src/my file.ts.bak'],
  );
  assert.equal(extractMentions('@src/my file.tsx now', known).length, 0);
});

test('rankResources prefers prefix, substring and subsequence matches', () => {
  assert.deepEqual(
    rankResources(resources, 'app', 3).map((entry) => entry.path),
    ['src/App.vue'],
  );
  assert.deepEqual(
    rankResources(resources, 'libu', 3).map((entry) => entry.path),
    ['src/lib/util.ts'],
  );
  assert.deepEqual(
    rankResources(resources, 'fmt', 3).map((entry) => entry.path),
    ['src/lib/format.ts'],
  );
  assert.deepEqual(
    rankResources(resources, '', 4).map((entry) => entry.path),
    ['src', 'docs', 'src/lib', 'README.md'],
  );
  assert.equal(rankResources(resources, 'zzz').length, 0);
});

test('dropped paths are root-relative and matched against workspace targets', () => {
  const root = '/home/user/project';
  assert.equal(normalizeDroppedPath('/home/user/project/src/App.vue', root), 'src/App.vue');
  assert.equal(normalizeDroppedPath('"src/App.vue"', root), 'src/App.vue');
  assert.equal(normalizeDroppedPath('file:///home/user/project/README.md', root), 'README.md');
  assert.equal(normalizeDroppedPath('/etc/passwd', root), '');
  assert.equal(matchDroppedResource(resources, '/home/user/project/src/lib', root)?.kind, 'dir');
  assert.equal(matchDroppedResource(resources, 'README.md', root)?.path, 'README.md');
  assert.equal(matchDroppedResource(resources, 'App.vue', root)?.path, 'src/App.vue');
  assert.equal(matchDroppedResource(resources, 'missing.ts', root), null);
});
