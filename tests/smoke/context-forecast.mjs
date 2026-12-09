// Unified context forecasting end-to-end (Phase 4): the estimate endpoint
// prices the whole pending turn before send — full SKILL.md bodies, resolved
// file/dir/session `@` references, and text attachments both by uploaded id
// and by not-yet-uploaded draft bytes — flags over-limit against the budget,
// and the send path itself refuses (413) or auto-compacts exactly when the
// persisted turn context (skills + references of earlier turns) plus the
// pending additions cross the limit. History accounting is checked twice:
// in the Flick snapshot (`history_tokens`) and in the Go fake-provider
// measurement (`measured_input_tokens`, via estimateMessageTokens).
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { spawn } from 'node:child_process';

const bin = process.argv[2] ? path.resolve(process.argv[2]) : '';
if (!bin) {
  console.error('usage: node context-forecast.mjs <flick-main>');
  process.exit(1);
}

const root = fs.mkdtempSync(path.join(os.tmpdir(), 'cathedral-forecast-'));
const home = path.join(root, 'home');
const workspace = path.join(root, 'workspace');
fs.mkdirSync(path.join(home, '.cathedral', 'skills', 'big-skill'), { recursive: true });
fs.mkdirSync(path.join(workspace, 'src'), { recursive: true });
fs.mkdirSync(path.join(workspace, 'scan'), { recursive: true });

// ~3k tokens of skill body: large enough to matter, sized for the budgets below.
const SKILL_BODY = [
  '---',
  'name: big-skill',
  'description: Big forecasted skill',
  '---',
  '# Big skill',
  's'.repeat(12000),
].join('\n');
fs.writeFileSync(path.join(home, '.cathedral', 'skills', 'big-skill', 'SKILL.md'), SKILL_BODY);
fs.writeFileSync(path.join(workspace, 'src', 'big.txt'), 'f'.repeat(8000));
fs.writeFileSync(path.join(workspace, 'scan', 'a.txt'), 'SCAN-A\n');
fs.writeFileSync(path.join(workspace, 'scan', 'b.txt'), 'SCAN-B\n');

const estimateTokens = (text) => (Buffer.byteLength(text, 'utf8') === 0 ? 0 : Math.floor(Buffer.byteLength(text, 'utf8') / 4) + 1) + 8;

function fail(message, extra) {
  console.error('CONTEXT FORECAST FAIL:', message, extra === undefined ? '' : JSON.stringify(extra));
  process.exit(1);
}
function expect(value, message, extra) {
  if (!value) fail(message, extra);
}

const daemons = [];
function startDaemon(extraEnv, tag) {
  const child = spawn(bin, [], {
    env: {
      ...process.env,
      HOME: home,
      CATHEDRAL_PORT: '0',
      CATHEDRAL_DB: path.join(root, `${tag}.db`),
      CATHEDRAL_FAKE_LLM: '1',
      CATHEDRAL_STATIC_DIR: path.resolve('packages/ui/dist'),
      CATHEDRAL_WORKSPACE: workspace,
      CATHEDRAL_PROJECT_INSTRUCTIONS: '0',
      ...extraEnv,
    },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  daemons.push(child);
  return new Promise((resolve, reject) => {
    let buf = '';
    const timer = setTimeout(() => reject(new Error('daemon start timeout: ' + buf)), 12000);
    const capture = (chunk) => {
      buf += chunk.toString();
      const match = buf.match(/^CATHEDRAL_LISTEN=(http:\/\/[^\s]+)/m);
      if (match) {
        clearTimeout(timer);
        resolve(match[1]);
      }
    };
    child.stdout.on('data', capture);
    child.stderr.on('data', capture);
  });
}

function clientFor(host) {
  const j = async (url, init) => {
    const res = await fetch(host + url, init);
    const body = await res.json().catch(() => ({}));
    return { status: res.status, body };
  };
  const post = (url, payload) =>
    j(url, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(payload) });
  const patch = (url, payload) =>
    j(url, { method: 'PATCH', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(payload) });
  const get = (url) => j(url);
  return { j, post, patch, get };
}

function cleanup() {
  for (const child of daemons) child.kill('SIGTERM');
  fs.rmSync(root, { recursive: true, force: true });
}

try {
  /* ---------- daemon A: pending additions priced one by one ---------- */

  const hostA = await startDaemon({}, 'forecast-a');
  const A = clientFor(hostA);
  const estimateA = (sessionId, body) => A.post('/api/sessions/' + sessionId + '/context/estimate', body);

  const created = await A.post('/api/sessions', { title: 'Forecast', workspace });
  expect(created.status === 201, 'create session', created);
  const sessionId = created.body.id;
  const patched = await A.patch('/api/sessions/' + sessionId, { provider: 'fake', model: 'fake-default' });
  expect(patched.status === 200, 'select fake model', patched);

  // An origin session so a `@session` reference has something to resolve.
  const origin = await A.post('/api/sessions', { title: 'Origin', workspace });
  const originId = origin.body.id;
  await A.patch('/api/sessions/' + originId, { provider: 'fake', model: 'fake-default' });
  const originTurn = await A.post('/api/sessions/' + originId + '/messages', { content: 'ORIGIN-FIRST-REQUEST' });
  expect(originTurn.status === 201, 'origin turn', originTurn);

  // Uploaded text attachment: 4000 stored bytes are exactly 1001 tokens.
  const uploaded = await A.post('/api/sessions/' + sessionId + '/attachments', {
    kind: 'text',
    name: 'pasted-1.txt',
    content: 't'.repeat(4000),
  });
  expect(uploaded.status === 201, 'upload text attachment', uploaded);
  const uploadedId = uploaded.body.id;
  const otherSession = await A.post('/api/sessions', { title: 'Other', workspace });
  const foreignUpload = await A.post('/api/sessions/' + otherSession.body.id + '/attachments', {
    kind: 'text',
    name: 'foreign.txt',
    content: 'foreign',
  });
  expect(foreignUpload.status === 201, 'upload foreign text attachment', foreignUpload);

  // Baseline: the GET and the empty POST forecast agree token for token.
  const baselineGet = await A.get('/api/sessions/' + sessionId + '/context?draft=' + encodeURIComponent('hi'));
  const baseline = await estimateA(sessionId, { draft: 'hi' });
  expect(baseline.status === 200, 'baseline estimate', baseline);
  expect(baselineGet.body.forecast_tokens === baseline.body.forecast_tokens, 'GET and POST forecasts agree', {
    get: baselineGet.body,
    post: baseline.body,
  });
  expect(baseline.body.skills_tokens === 0, 'baseline has no pending skills', baseline.body);
  expect(baseline.body.references_tokens === 0, 'baseline has no pending references', baseline.body);
  expect(baseline.body.text_attachments_tokens === 0, 'baseline has no pending text attachments', baseline.body);
  expect(baseline.body.over_limit === false, 'baseline draft is under the limit', baseline.body);
  const baseForecast = baseline.body.forecast_tokens;

  // Each pending kind adds exactly its own token field to the forecast.
  const skillOnly = await estimateA(sessionId, { draft: 'hi', skills: ['big-skill'] });
  expect(skillOnly.status === 200 && skillOnly.body.skills_tokens > 2500, 'pending skill priced', skillOnly.body);
  expect(
    skillOnly.body.forecast_tokens - baseForecast === skillOnly.body.skills_tokens,
    'skill tokens add to the forecast exactly',
    { skillOnly: skillOnly.body, baseForecast },
  );
  expect(
    skillOnly.body.estimated_tokens - baseline.body.estimated_tokens === skillOnly.body.skills_tokens,
    'skill tokens also enter the estimate (system section)',
    skillOnly.body,
  );

  const refInputs = [
    { kind: 'file', target: 'src/big.txt' },
    { kind: 'dir', target: 'scan' },
    { kind: 'session', target: originId },
  ];
  const resolved = await A.post('/api/sessions/' + sessionId + '/references', { references: refInputs });
  expect(resolved.status === 200, 'resolve references for cross-check', resolved);
  const expectedRefTokens = (resolved.body.references || []).reduce(
    (sum, ref) => sum + estimateTokens(ref.content),
    0,
  );
  const refsOnly = await estimateA(sessionId, { draft: 'hi', references: refInputs });
  expect(refsOnly.status === 200, 'pending references priced', refsOnly.body);
  expect(
    refsOnly.body.references_tokens === expectedRefTokens,
    'reference tokens match the resolved blocks the provider would receive',
    { got: refsOnly.body.references_tokens, expectedRefTokens },
  );
  expect(
    refsOnly.body.forecast_tokens - baseForecast === refsOnly.body.references_tokens,
    'reference tokens add to the forecast exactly',
    refsOnly.body,
  );

  const uploadedOnly = await estimateA(sessionId, { draft: 'hi', text_attachment_ids: [uploadedId, uploadedId] });
  expect(uploadedOnly.body.text_attachments_tokens === 1001, 'uploaded text priced by stored bytes (deduped)', uploadedOnly.body);
  expect(
    uploadedOnly.body.forecast_tokens - baseForecast === 1001,
    'uploaded text tokens add to the forecast exactly',
    uploadedOnly.body,
  );

  const draftOnly = await estimateA(sessionId, { draft: 'hi', text_attachments: [{ bytes: 4000 }] });
  expect(draftOnly.body.text_attachments_tokens === 1001, 'unuploaded draft bytes priced like stored bytes', draftOnly.body);
  const textBody = await estimateA(sessionId, { draft: 'hi', text_attachments: [{ content: 't'.repeat(4000) }] });
  expect(textBody.body.text_attachments_tokens === 1001, 'draft body priced by its UTF-8 length', textBody.body);

  const combined = await estimateA(sessionId, {
    draft: 'hi',
    skills: ['big-skill'],
    references: refInputs,
    text_attachment_ids: [uploadedId],
    text_attachments: [{ bytes: 4000 }],
  });
  expect(combined.status === 200, 'combined estimate', combined);
  expect(combined.body.text_attachments_tokens === 2002, 'uploaded + draft text both counted', combined.body);
  expect(
    combined.body.forecast_tokens - baseForecast ===
      combined.body.skills_tokens + combined.body.references_tokens + combined.body.text_attachments_tokens,
    'every pending kind adds to the forecast',
    combined.body,
  );

  // The `refs` alias names the same pending references.
  const aliased = await estimateA(sessionId, { draft: 'hi', refs: [{ kind: 'file', target: 'src/big.txt' }] });
  expect(aliased.body.references_tokens > 0, 'refs alias resolves references', aliased.body);

  /* ---------- over-limit is forecast before send ---------- */

  const cfg = await A.post('/api/context/config', {
    limit_tokens: 2500,
    autocompact_ratio: 0.8,
    autocompact_enabled: false,
    keep_recent_messages: 2,
    reserve_tokens: 100,
  });
  expect(cfg.status === 200, 'set small settings budget', cfg);
  // A model without a catalog window takes the settings budget (2500).
  const smallBase = await estimateA(sessionId, { provider: 'fake', model: 'fake-unknown-window', draft: 'hi' });
  expect(smallBase.body.limit_tokens === 2500 && smallBase.body.over_limit === false, 'plain draft under the small budget', smallBase.body);
  const smallCombined = await estimateA(sessionId, {
    provider: 'fake',
    model: 'fake-unknown-window',
    draft: 'hi',
    skills: ['big-skill'],
    references: refInputs,
    text_attachment_ids: [uploadedId],
    text_attachments: [{ bytes: 4000 }],
  });
  expect(smallCombined.body.over_limit === true, 'pending additions push the forecast over the budget', smallCombined.body);
  expect(smallCombined.body.forecast_tokens > smallCombined.body.limit_tokens, 'forecast exceeds the small budget', smallCombined.body);
  await A.post('/api/context/config', {
    limit_tokens: 128000,
    autocompact_ratio: 0.8,
    autocompact_enabled: true,
    keep_recent_messages: 6,
    reserve_tokens: 1024,
  });

  /* ---------- estimate rejects unknown pending state ---------- */

  const badSkill = await estimateA(sessionId, { skills: ['no-such-skill'] });
  expect(badSkill.status === 404, 'a deleted skill fails the estimate with 404', badSkill);
  const badAttachment = await estimateA(sessionId, { text_attachment_ids: ['att_missing'] });
  expect(badAttachment.status === 404, 'an unknown text attachment fails the estimate with 404', badAttachment);
  const crossAttachment = await estimateA(sessionId, { text_attachment_ids: [foreignUpload.body.id] });
  expect(crossAttachment.status === 404, "another session's attachment is not estimable here", crossAttachment);
  const badRef = await estimateA(sessionId, { references: [{ kind: 'model', target: 'x' }] });
  expect(badRef.status === 400, 'an unknown reference kind fails the estimate with 400', badRef);
  const badSession = await estimateA('ses_missing', { draft: 'hi' });
  expect(badSession.status === 404, 'a missing session fails the estimate with 404', badSession);

  /* ---------- history: persisted skills/references stay priced ---------- */

  const preSend = await estimateA(sessionId, {
    draft: 'history turn',
    skills: ['big-skill'],
    references: [{ kind: 'file', target: 'src/big.txt' }],
    text_attachment_ids: [uploadedId],
  });
  expect(preSend.status === 200, 'pre-send estimate', preSend);
  const pendingSum = preSend.body.skills_tokens + preSend.body.references_tokens + preSend.body.text_attachments_tokens;
  expect(pendingSum > 4000, 'pre-send pending sum is the big skill + file + paste', preSend.body);

  const sent = await A.post('/api/sessions/' + sessionId + '/messages', {
    content: 'history turn',
    skills: ['big-skill'],
    references: [{ kind: 'file', target: 'src/big.txt' }],
    attachment_ids: [uploadedId],
  });
  expect(sent.status === 201, 'turn with skill + reference + text attachment', sent);

  const after = await A.get('/api/sessions/' + sessionId + '/context');
  expect(after.status === 200, 'context after send', after);
  // The pending fields cleared with the send...
  expect(after.body.skills_tokens === 0, 'no pending skills after send', after.body);
  expect(after.body.references_tokens === 0, 'no pending references after send', after.body);
  expect(after.body.text_attachments_tokens === 0, 'no pending text after send', after.body);
  // ...but the persisted context is now history and stays priced there.
  expect(
    after.body.history_tokens >= pendingSum,
    'Flick history tokens include the persisted skills + references + text of the sent turn',
    { history_tokens: after.body.history_tokens, pendingSum },
  );
  expect(
    after.body.measured_input_tokens >= pendingSum,
    'Go estimateMessageTokens prices the persisted context in the fake measurement',
    { measured_input_tokens: after.body.measured_input_tokens, pendingSum },
  );

  /* ---------- daemon B: auto-compact and the pending-storm 413 ---------- */

  const hostB = await startDaemon(
    {
      CATHEDRAL_CONTEXT_LIMIT: '4000',
      CATHEDRAL_AUTOCOMPACT_ENABLED: '1',
      CATHEDRAL_COMPACT_KEEP_MESSAGES: '2',
      CATHEDRAL_COMPACTION_RESERVE: '100',
    },
    'forecast-b',
  );
  const B = clientFor(hostB);
  const createdB = await B.post('/api/sessions', { title: 'Compact forecast', workspace });
  expect(createdB.status === 201, 'create compaction session', createdB);
  const sessionB = createdB.body.id;
  await B.patch('/api/sessions/' + sessionB, { provider: 'fake', model: 'fake-default' });

  // Turn 1 fits under the env budget only because nothing is priced yet.
  const turn1 = await B.post('/api/sessions/' + sessionB + '/messages', {
    content: 'first skill turn',
    skills: ['big-skill'],
  });
  expect(turn1.status === 201, 'first skill turn fits the budget', turn1);

  // Turn 2 prices turn 1's persisted skill in history plus its own pending
  // skill: over the hard limit, so the send compacts first and then goes
  // through. Without turn-1 context in history this forecast would fit.
  const turn2 = await B.post('/api/sessions/' + sessionB + '/messages', {
    content: 'second skill turn',
    skills: ['big-skill'],
  });
  expect(turn2.status === 201, 'second skill turn compacts then sends', turn2);
  const ctxB = await B.get('/api/sessions/' + sessionB + '/context');
  expect(ctxB.body.compacted_count > 0, 'persisted skill history triggered auto-compaction', ctxB.body);
  expect(ctxB.body.limit_tokens === 4000 && ctxB.body.limit_source === 'env', 'env budget drives daemon B', ctxB.body);

  // A pending storm (huge text attachment + big @file) stays over the limit
  // even after compaction folds the tail: the send is refused with 413 and
  // persists nothing.
  const stormUpload = await B.post('/api/sessions/' + sessionB + '/attachments', {
    kind: 'text',
    name: 'storm.txt',
    content: 't'.repeat(16000),
  });
  expect(stormUpload.status === 201, 'upload storm text attachment', stormUpload);
  const beforeStorm = await B.get('/api/sessions/' + sessionB + '/messages');
  const storm = await B.post('/api/sessions/' + sessionB + '/messages', {
    content: 'pending storm',
    attachment_ids: [stormUpload.body.id],
    references: [{ kind: 'file', target: 'src/big.txt' }],
  });
  expect(storm.status === 413, 'pending storm is refused with 413', storm);
  expect(
    storm.body.forecast_tokens > 4000 && storm.body.limit_tokens === 4000,
    '413 carries the forecast that crosses the budget',
    storm.body,
  );
  const afterStorm = await B.get('/api/sessions/' + sessionB + '/messages');
  expect(
    afterStorm.body.messages.length === beforeStorm.body.messages.length,
    'a refused pending storm persisted no user message',
    { before: beforeStorm.body.messages.length, after: afterStorm.body.messages.length },
  );

  console.log(
    'Context forecast ok: GET/POST parity, pending skill/reference/text prices add exactly to the forecast, over-limit flagged before send, unknown skill/attachment/session and bad ref kind rejected, persisted context priced in Flick history and Go measurement, auto-compaction triggered by persisted skill history, pending storm refused with 413',
  );
  cleanup();
  process.exit(0);
} catch (error) {
  cleanup();
  fail(error.stack || error.message || String(error));
}
