import assert from 'node:assert/strict';
import test from 'node:test';
import type { ReferenceSnapshot } from '../src/types.ts';
import {
  referenceAction,
  referenceDisplayName,
  referenceIcon,
  referenceKindLabel,
  referenceStatusLabel,
} from '../src/panes/messageReferences.ts';

function ref(overrides: Partial<ReferenceSnapshot> = {}): ReferenceSnapshot {
  return {
    reference_kind: 'file',
    target: 'src/App.vue',
    status: 'ok',
    bytes: 42,
    content: '<file path="src/App.vue">body</file>',
    ...overrides,
  };
}

test('referenceIcon maps kinds and failed statuses', () => {
  assert.equal(referenceIcon(ref()), 'file-code');
  assert.equal(referenceIcon(ref({ reference_kind: 'dir' })), 'folder');
  assert.equal(referenceIcon(ref({ reference_kind: 'session' })), 'message-square');
  assert.equal(referenceIcon(ref({ status: 'missing' })), 'warn');
  assert.equal(referenceIcon(ref({ status: 'truncated' })), 'warn');
});

test('referenceKindLabel names file, dir and session', () => {
  assert.equal(referenceKindLabel(ref()), 'файл');
  assert.equal(referenceKindLabel(ref({ reference_kind: 'dir' })), 'папка');
  assert.equal(referenceKindLabel(ref({ reference_kind: 'session' })), 'сессия');
});

test('referenceStatusLabel only badges non-ok resolutions', () => {
  assert.equal(referenceStatusLabel(ref()), '');
  assert.equal(referenceStatusLabel(ref({ status: 'missing' })), 'missing');
  assert.equal(referenceStatusLabel(ref({ status: 'truncated' })), 'truncated');
});

test('referenceDisplayName prefers the session title and falls back to the target', () => {
  const session = ref({ reference_kind: 'session', target: 'ses_1' });
  assert.equal(referenceDisplayName(session, 'Refactor auth'), 'Refactor auth');
  assert.equal(referenceDisplayName(session), 'ses_1');
  assert.equal(referenceDisplayName(session, '  '), 'ses_1');
  assert.equal(referenceDisplayName(ref(), 'ignored'), 'src/App.vue');
});

test('referenceAction opens files and live sessions, previews the rest', () => {
  assert.equal(referenceAction(ref(), false), 'file');
  assert.equal(referenceAction(ref({ status: 'truncated' }), false), 'file');
  assert.equal(referenceAction(ref({ reference_kind: 'session' }), true), 'session');
  assert.equal(referenceAction(ref({ reference_kind: 'session' }), false), 'preview');
  assert.equal(referenceAction(ref({ reference_kind: 'dir' }), false), 'preview');
  assert.equal(referenceAction(ref({ status: 'missing' }), false), 'preview');
  assert.equal(referenceAction(ref({ reference_kind: 'session', status: 'missing' }), true), 'preview');
});
