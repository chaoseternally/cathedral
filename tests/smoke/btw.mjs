const host = process.argv[2];
if (!host) {
  console.error('usage: node btw.mjs <host>');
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
  console.error('BTW FAIL:', message, extra === undefined ? '' : JSON.stringify(extra));
  process.exit(1);
}
function expect(value, message, extra) {
  if (!value) fail(message, extra);
}

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

// The side chat is served by the `cathedral-btw` built-in plugin under its
// `/api/plugins/cathedral-btw/api/...` mount; the legacy top-level
// `/api/sessions/:id/btw*` routes were removed with the extraction.
const btwUrl = (sessionId, suffix = '') =>
  `/api/plugins/cathedral-btw/api/sessions/${sessionId}/btw${suffix}`;

// The fake provider streams ~12ms per word, so a long question keeps the
// btw run busy long enough to cancel it and to overlap a main turn.
const longText = (prefix) => Array.from({ length: 220 }, (_, i) => prefix + i).join(' ');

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
  fail('main turn did not settle in time', last && last.body);
}

// Collect btw_* frames per btw_id; waiters resolve on the next match.
const eventsByBtw = new Map();
const waiters = [];
function recordEvent(msg) {
  if (!msg || typeof msg.type !== 'string' || !msg.type.startsWith('btw_')) return;
  const list = eventsByBtw.get(msg.btw_id) || [];
  list.push(msg);
  eventsByBtw.set(msg.btw_id, list);
  for (let i = waiters.length - 1; i >= 0; i -= 1) {
    const waiter = waiters[i];
    if (waiter.match(msg)) {
      waiters.splice(i, 1);
      waiter.resolve(msg);
    }
  }
}
function waitEvent(match, timeoutMs = 15000) {
  const seen = [...eventsByBtw.values()].flat();
  const past = seen.find(match);
  if (past) return Promise.resolve(past);
  return new Promise((resolve, reject) => {
    const waiter = { match, resolve };
    waiters.push(waiter);
    setTimeout(() => {
      const index = waiters.indexOf(waiter);
      if (index >= 0) waiters.splice(index, 1);
      reject(new Error('timed out waiting for a btw event'));
    }, timeoutMs);
  });
}

const ws = new WebSocket(host.replace('http:', 'ws:') + '/ws');
ws.onmessage = (ev) => {
  try {
    recordEvent(JSON.parse(ev.data));
  } catch {}
};
await new Promise((resolve, reject) => {
  ws.onopen = resolve;
  ws.onerror = reject;
});

try {
  // Validation surface first: empty question and unknown session.
  const sessionId = await makeSession('BTW Main');
  const legacy = await post('/api/sessions/' + sessionId + '/btw', { question: 'привет?' });
  expect(legacy.status === 404, 'legacy /api/sessions/:id/btw route is gone', legacy);
  const empty = await post(btwUrl(sessionId), { question: '   ' });
  expect(empty.status === 400, 'empty btw question is rejected', empty);
  const missing = await post(btwUrl('ses_missing'), { question: 'привет?' });
  expect(missing.status === 404, 'btw on unknown session is 404', missing);
  const idleCancel = await post(btwUrl(sessionId, '/cancel'), {});
  expect(idleCancel.status === 200 && idleCancel.body.cancelled === false, 'idle btw cancel reports false', idleCancel);

  const headBefore = (await get('/api/sessions/' + sessionId)).body;
  const countBefore = ((await get('/api/sessions/' + sessionId + '/messages')).body.messages || []).length;

  // A short side question: 202 now, btw_* frames over WS, nothing persisted.
  const accepted = await post(btwUrl(sessionId), { question: 'короткий побочный вопрос' });
  expect(accepted.status === 202, 'btw accepted with 202', accepted);
  const btwId = accepted.body.btw_id;
  expect(typeof btwId === 'string' && btwId, 'btw_id present', accepted.body);
  expect(accepted.body.session_id === sessionId, 'accepted carries session id', accepted.body);

  const started = await waitEvent((m) => m.type === 'btw_started' && m.btw_id === btwId);
  expect(started.question === 'короткий побочный вопрос', 'btw_started carries the question', started);
  await waitEvent((m) => m.type === 'btw_delta' && m.btw_id === btwId && m.delta && !m.thinking);
  const done = await waitEvent((m) => m.type === 'btw_done' && m.btw_id === btwId);
  expect(done.status === 'done', 'btw_done reports done', done);
  expect(String(done.text || '').includes('короткий побочный вопрос'), 'btw answer echoes via the fake provider', done);

  const after = await get('/api/sessions/' + sessionId + '/messages');
  const messagesAfter = after.body.messages || [];
  expect(messagesAfter.length === countBefore, 'btw wrote no messages', messagesAfter);
  expect(
    !messagesAfter.some((m) => String(m.content || '').includes('короткий побочный вопрос')),
    'btw question/answer absent from history',
    messagesAfter,
  );
  const headAfter = (await get('/api/sessions/' + sessionId)).body;
  expect(headAfter.active_head_id === headBefore.active_head_id, 'btw did not move active_head_id', {
    before: headBefore.active_head_id,
    after: headAfter.active_head_id,
  });

  // Cancellation: a long btw run stopped mid-stream ends as cancelled.
  const slow = await post(btwUrl(sessionId), { question: longText('btwword') });
  expect(slow.status === 202, 'slow btw accepted', slow);
  const slowId = slow.body.btw_id;
  await waitEvent((m) => m.type === 'btw_delta' && m.btw_id === slowId && m.delta && !m.thinking);
  const cancelled = await post(btwUrl(sessionId, '/cancel'), {});
  expect(cancelled.status === 200 && cancelled.body.cancelled === true, 'btw cancel lands', cancelled);
  const slowDone = await waitEvent((m) => m.type === 'btw_done' && m.btw_id === slowId);
  expect(slowDone.status === 'cancelled', 'cancelled btw ends cancelled', slowDone);

  // Parallelism: a btw during a streaming main turn completes beside it,
  // and the main turn still settles with only its own messages persisted.
  const parallel = await post('/api/sessions/' + sessionId + '/messages', {
    content: longText('mainword'),
    async: true,
  });
  expect(parallel.status === 202, 'main async turn accepted', parallel);
  const mid = await post(btwUrl(sessionId), { question: 'parallel side question' });
  expect(mid.status === 202, 'btw during streaming accepted', mid);
  const midDone = await waitEvent((m) => m.type === 'btw_done' && m.btw_id === mid.body.btw_id);
  expect(midDone.status === 'done', 'parallel btw completes', midDone);

  const settled = await waitSettled(sessionId);
  const settledMessages = settled.body.messages || [];
  expect(settledMessages.length === 2, 'only the main turn persisted (user + assistant)', settledMessages);
  expect(
    settledMessages.some((m) => String(m.content || '').includes('mainword219')),
    'main turn completed fully beside the btw',
    settledMessages.map((m) => m.content),
  );
  expect(
    !settledMessages.some((m) => String(m.content || '').includes('parallel side question')),
    'parallel btw stayed out of the transcript',
    settledMessages.map((m) => m.content),
  );

  console.log('BTW ok: 202 + btw_* streaming, no persistence/head movement, cancel, parallel to a streaming main turn');
} catch (err) {
  fail(err instanceof Error ? err.message : String(err));
} finally {
  try {
    ws.close();
  } catch {}
}
