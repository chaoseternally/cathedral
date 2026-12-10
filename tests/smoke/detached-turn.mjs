const host = process.argv[2];
if (!host) {
  console.error('usage: node detached-turn.mjs <host>');
  process.exit(1);
}

async function j(url, init) {
  const res = await fetch(host + url, init);
  const body = await res.json().catch(() => ({}));
  return { status: res.status, body };
}
const post = (url, payload) =>
  j(url, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(payload) });
const get = (url) => j(url);

function fail(message, extra) {
  console.error('DETACHED TURN FAIL:', message, extra === undefined ? '' : JSON.stringify(extra));
  process.exit(1);
}
function expect(value, message, extra) {
  if (!value) fail(message, extra);
}

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

// The fake provider streams ~12ms per word, so a long prompt keeps the turn
// running for seconds: long enough to observe it mid-flight and to abort
// the HTTP request while it is still going.
const longPrompt = Array.from({ length: 220 }, (_, i) => 'word' + i).join(' ');

async function makeSession(title) {
  const sess = await post('/api/sessions', { title });
  expect(sess.status === 201, 'create session', sess);
  const patched = await j('/api/sessions/' + sess.body.id, {
    method: 'PATCH',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ provider: 'fake', model: 'fake-default' }),
  });
  expect(patched.status === 200, 'choose fake model', patched);
  return sess.body.id;
}

async function waitSettled(sessionId, timeoutMs = 20000) {
  const deadline = Date.now() + timeoutMs;
  let last = null;
  while (Date.now() < deadline) {
    last = await get('/api/sessions/' + sessionId + '/messages');
    if (!last.body.active_turn) return last;
    await sleep(100);
  }
  fail('turn did not settle in time', last && last.body);
}

try {
  // async: true answers 202 immediately, the turn finishes in the
  // background, and messages hydrate the running draft meanwhile.
  const asyncSession = await makeSession('Detached Async');
  const startedAt = Date.now();
  const accepted = await post('/api/sessions/' + asyncSession + '/messages', {
    content: longPrompt,
    async: true,
  });
  const acceptedInMs = Date.now() - startedAt;
  expect(accepted.status === 202, 'async send accepted', accepted);
  expect(acceptedInMs < 2000, 'async send returned without waiting for the turn', { acceptedInMs });
  expect(accepted.body.status === 'streaming', 'accepted body streams', accepted.body);
  expect(accepted.body.user_message && accepted.body.user_message.content === longPrompt, 'accepted carries user message', accepted.body);
  expect(typeof accepted.body.assistant_id === 'string' && accepted.body.assistant_id, 'accepted carries assistant id', accepted.body);
  const assistantId = accepted.body.assistant_id;

  const midFlight = await get('/api/sessions/' + asyncSession + '/messages');
  expect(midFlight.body.active_turn && midFlight.body.active_turn.id === assistantId, 'mid-flight messages expose the active turn', midFlight.body);
  expect(midFlight.body.active_turn.status === 'streaming', 'active turn is the streaming draft', midFlight.body.active_turn);
  expect(!(midFlight.body.messages || []).some((m) => m.id === assistantId), 'streaming draft stays out of messages', midFlight.body.messages);

  const settled = await waitSettled(asyncSession);
  expect(settled.body.active_turn == null, 'active turn clears after finish', settled.body);
  const reply = (settled.body.messages || []).find((m) => m.id === assistantId);
  expect(reply && reply.status === 'done', 'async reply persisted as done', settled.body.messages);
  expect(reply.content.includes('word219'), 'async reply completed', reply.content);

  // Synchronous callers keep the 201 contract.
  const syncSession = await makeSession('Detached Sync');
  const sync = await post('/api/sessions/' + syncSession + '/messages', { content: 'hello sync', async: false });
  expect(sync.status === 201, 'sync send still answers 201', sync);
  expect(sync.body.assistant_message && sync.body.assistant_message.status === 'done', 'sync reply settled', sync.body);

  // Aborting the synchronous HTTP request must not kill the turn: the
  // detached runner finishes and the settled reply lands in the history.
  const abortSession = await makeSession('Detached Abort');
  const controller = new AbortController();
  const pending = fetch(host + '/api/sessions/' + abortSession + '/messages', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ content: longPrompt }),
    signal: controller.signal,
  }).then(
    () => 'responded',
    () => 'aborted',
  );
  // Wait until the server has actually started the turn, then drop the
  // connection mid-flight.
  let sawActive = false;
  const probeDeadline = Date.now() + 10000;
  while (Date.now() < probeDeadline) {
    const probe = await get('/api/sessions/' + abortSession + '/messages');
    if (probe.body.active_turn) {
      sawActive = true;
      break;
    }
    await sleep(50);
  }
  expect(sawActive, 'sync turn started before abort');
  controller.abort();
  const outcome = await pending;
  expect(outcome === 'aborted', 'client abort observed', outcome);
  await sleep(300);
  const afterAbort = await get('/api/sessions/' + abortSession + '/messages');
  expect(afterAbort.body.active_turn, 'turn survives the aborted request', afterAbort.body);

  const settledAbort = await waitSettled(abortSession);
  const survived = (settledAbort.body.messages || []).find((m) => m.author === 'assistant');
  expect(survived && survived.status === 'done', 'aborted-request turn persisted as done, not stranded streaming', settledAbort.body.messages);
  expect(survived.content.includes('word219'), 'aborted-request turn completed fully', survived.content);

  console.log('Detached turn ok: async 202 + active_turn hydration, sync 201 preserved, aborted HTTP request does not kill the turn');
} catch (err) {
  fail(err instanceof Error ? err.message : String(err));
}
