import assert from 'node:assert/strict';
import { register } from 'node:module';
import test from 'node:test';

// The sources use bundler-style extensionless imports; register a resolve
// hook before importing them so plain `node --test` can load the sources.
register('./ts-extension-hooks.mjs', import.meta.url);
const { BTW_SLASH_COMMAND, parseBtwCommand, startBtwState, applyBtwEvent } = await import('../src/btw.ts');
const { activeSlash, availableEntries, rankSlashEntries, slashEntries } = await import('../src/composerSkills.ts');

test('parseBtwCommand extracts the question from a /btw draft', () => {
  assert.equal(parseBtwCommand('/btw что в проекте?'), 'что в проекте?');
  assert.equal(parseBtwCommand('  /btw   первая строка\nвторая  '), 'первая строка\nвторая');
  assert.equal(parseBtwCommand('/btw'), '');
  assert.equal(parseBtwCommand('/btw   '), '');
});

test('parseBtwCommand rejects drafts that are not /btw commands', () => {
  assert.equal(parseBtwCommand('/btwx что?'), null);
  assert.equal(parseBtwCommand('/btw: вопрос'), null);
  assert.equal(parseBtwCommand('обычное сообщение /btw вопрос'), null);
  assert.equal(parseBtwCommand('/tool read justfile'), null);
  assert.equal(parseBtwCommand(''), null);
});

test('applyBtwEvent streams deltas, tools and the terminal done into overlay state', () => {
  let state = startBtwState('ses_1', 'расскажи про justfile');
  state = applyBtwEvent(state, {
    type: 'btw_started',
    session_id: 'ses_1',
    btw_id: 'btw_1',
    question: 'расскажи про justfile',
  });
  assert.ok(state);
  assert.equal(state.btw_id, 'btw_1');
  assert.equal(state.status, 'running');

  state = applyBtwEvent(state, { type: 'btw_delta', session_id: 'ses_1', btw_id: 'btw_1', delta: 'Привет' });
  state = applyBtwEvent(state, { type: 'btw_delta', session_id: 'ses_1', btw_id: 'btw_1', delta: ', мир' });
  // Thinking deltas are activity only and must not pollute the answer text.
  state = applyBtwEvent(state, {
    type: 'btw_delta',
    session_id: 'ses_1',
    btw_id: 'btw_1',
    delta: 'думаю',
    thinking: true,
  });
  assert.equal(state.text, 'Привет, мир');

  state = applyBtwEvent(state, {
    type: 'btw_tool',
    session_id: 'ses_1',
    btw_id: 'btw_1',
    call_id: 'call_1',
    tool: 'read',
    detail: 'justfile',
    status: 'running',
  });
  state = applyBtwEvent(state, {
    type: 'btw_tool',
    session_id: 'ses_1',
    btw_id: 'btw_1',
    call_id: 'call_1',
    tool: 'read',
    detail: 'justfile',
    status: 'ok',
    output: 'check-flick',
  });
  assert.equal(state.tools.length, 1, 'running + finished frames upsert one tool row');
  assert.equal(state.tools[0]?.status, 'ok');
  assert.equal(state.tools[0]?.output, 'check-flick');

  const done = applyBtwEvent(state, {
    type: 'btw_done',
    session_id: 'ses_1',
    btw_id: 'btw_1',
    status: 'done',
    text: '',
  });
  assert.ok(done);
  assert.equal(done.status, 'done');
  assert.equal(done.text, 'Привет, мир', 'empty done text keeps the streamed text');
});

test('applyBtwEvent ignores foreign sessions and stale btw ids', () => {
  const state = { ...startBtwState('ses_1', 'q', 'btw_2'), text: 'live' };
  assert.equal(
    applyBtwEvent(state, { type: 'btw_delta', session_id: 'ses_2', btw_id: 'btw_2', delta: 'x' }),
    state,
  );
  assert.equal(
    applyBtwEvent(state, { type: 'btw_delta', session_id: 'ses_1', btw_id: 'btw_1', delta: 'x' }),
    state,
    'frames from a superseded run are dropped',
  );
  assert.equal(applyBtwEvent(state, { type: 'token_delta', session_id: 'ses_1', delta: 'x' }), state);
  assert.equal(applyBtwEvent(null, { type: 'btw_delta', session_id: 'ses_1', delta: 'x' }), null);
});

test('applyBtwEvent binds an optimistic state and records cancelled/error terminals', () => {
  // No btw_id yet (POST still in flight): the first frame binds it.
  let state = applyBtwEvent(startBtwState('ses_1', 'q'), {
    type: 'btw_started',
    session_id: 'ses_1',
    btw_id: 'btw_9',
    question: 'q',
  });
  assert.ok(state);
  assert.equal(state.btw_id, 'btw_9');

  const cancelled = applyBtwEvent(state, {
    type: 'btw_done',
    session_id: 'ses_1',
    btw_id: 'btw_9',
    status: 'cancelled',
    text: 'partial',
  });
  assert.ok(cancelled);
  assert.equal(cancelled.status, 'cancelled');
  assert.equal(cancelled.text, 'partial');

  const errored = applyBtwEvent(state, {
    type: 'btw_error',
    session_id: 'ses_1',
    btw_id: 'btw_9',
    error: 'cpboom',
  });
  assert.ok(errored);
  assert.equal(errored.status, 'error');
  assert.equal(errored.error, 'cpboom');
});

test('applyBtwEvent creates state from btw_started alone (other tab / late mount)', () => {
  const state = applyBtwEvent(null, {
    type: 'btw_started',
    session_id: 'ses_7',
    btw_id: 'btw_7',
    question: 'привет?',
  });
  assert.ok(state);
  assert.equal(state.session_id, 'ses_7');
  assert.equal(state.question, 'привет?');
  assert.equal(state.status, 'running');
});

test('BTW_SLASH_COMMAND surfaces in the `/` palette at draft start only', () => {
  const entries = slashEntries(
    [{ name: 'grill-me', description: 'Interview', source: 'global', location: '/tmp/grill-me/SKILL.md' }],
    [BTW_SLASH_COMMAND],
    [{ name: 'btw', description: 'ACP shadow' }],
  );
  const atStart = activeSlash('/bt', 3);
  const startMatches = rankSlashEntries(availableEntries(entries, atStart), atStart?.query || '');
  assert.equal(startMatches.length, 1);
  assert.equal(startMatches[0]?.name, 'btw');
  assert.equal(startMatches[0]?.source, 'builtin');

  const secondLine = activeSlash('hello\n/bt', 9);
  const laterMatches = rankSlashEntries(availableEntries(entries, secondLine), secondLine?.query || '');
  assert.equal(laterMatches.length, 0);
});
