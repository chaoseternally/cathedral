import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';

const host = process.argv[2];
const bin = process.argv[3];
if (!host) {
  console.error('usage: node chat-model.mjs <host> [bin]');
  process.exit(1);
}

async function j(url, init) {
  const res = await fetch(host + url, init);
  const body = await res.json().catch(() => ({}));
  return { status: res.status, body };
}
const post = (url, payload) => j(url, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(payload) });
const patch = (url, payload) => j(url, { method: 'PATCH', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(payload) });
const get = (url) => j(url);

function fail(message, extra) {
  console.error('CHAT MODEL FAIL:', message, extra === undefined ? '' : JSON.stringify(extra));
  process.exit(1);
}
function expect(value, message, extra) {
  if (!value) fail(message, extra);
}

try {
  // A modelless chat refuses the first send and stores nothing.
  const sessRes = await post('/api/sessions', { title: 'Model Switch' });
  expect(sessRes.status === 201, 'create session', sessRes);
  const sessionId = sessRes.body.id;
  await patch('/api/sessions/' + sessionId, { provider: 'fake', model: '', thinking: '' });
  const noModel = await post('/api/sessions/' + sessionId + '/messages', { content: 'hello without model' });
  expect(noModel.status === 400 && /выберите модель/i.test(noModel.body.error || ''), 'modelless send rejected', noModel);
  const empty = await get('/api/sessions/' + sessionId + '/messages');
  expect(empty.body.messages.length === 0, 'modelless send persisted nothing', empty.body);

  // A model with no reported context window is rejected as well.
  const noWindow = await patch('/api/sessions/' + sessionId, { provider: 'fake', model: 'fake-no-window' });
  expect(noWindow.status === 400 && /context window/i.test(noWindow.body.error || ''), 'windowless model rejected', noWindow);

  const chosen = await patch('/api/sessions/' + sessionId, {
    provider: 'fake',
    model: 'fake-default',
    thinking: 'high',
  });
  expect(chosen.status === 200 && chosen.body.model === 'fake-default', 'choose model + thinking', chosen);

  // Forecast uses the session model window and includes the draft.
  const ctx = await get('/api/sessions/' + sessionId + '/context?draft=' + encodeURIComponent('x'.repeat(200)));
  expect(ctx.status === 200 && ctx.body.draft_tokens > 0, 'draft in forecast', ctx.body);
  expect(ctx.body.forecast_tokens > ctx.body.estimated_tokens, 'forecast includes draft', ctx.body);
  expect(ctx.body.limit_tokens === 128000 && ctx.body.limit_source === 'model', 'session model window', ctx.body);
  expect(ctx.body.over_limit === false, 'small draft under limit', ctx.body);

  // Change the model + thinking while the first turn is still streaming. The
  // running turn must keep fake-default/high; the next turn uses fake-alt/medium.
  const firstTurn = fetch(host + '/api/sessions/' + sessionId + '/messages', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ content: 'first turn while switching' }),
  });
  await new Promise((resolve) => setTimeout(resolve, 40));
  const switched = await patch('/api/sessions/' + sessionId, {
    provider: 'fake',
    model: 'fake-alt',
    thinking: 'medium',
  });
  expect(switched.status === 200 && switched.body.model === 'fake-alt', 'switch model mid-turn', switched);
  const first = await (await firstTurn).json();
  expect(first.assistant_message.model === 'fake-default', 'running turn keeps its model', first.assistant_message);
  expect((first.assistant_message.thinking || '').includes('thinking=high'), 'running turn keeps its thinking', first.assistant_message.thinking);

  const second = await post('/api/sessions/' + sessionId + '/messages', { content: 'second turn after switch' });
  expect(second.status === 201, 'second turn', second);
  expect(second.body.assistant_message.model === 'fake-alt', 'next turn uses new model', second.body.assistant_message);
  expect((second.body.assistant_message.thinking || '').includes('thinking=medium'), 'next turn uses new thinking', second.body.assistant_message.thinking);

  // Returning to a model restores its remembered thinking choice.
  const back = await patch('/api/sessions/' + sessionId, { provider: 'fake', model: 'fake-default' });
  const savedHigh = (back.body.thinking_by_model || []).find((c) => c.model === 'fake-default');
  const savedMedium = (back.body.thinking_by_model || []).find((c) => c.model === 'fake-alt');
  expect(savedHigh?.mode === 'high' && savedMedium?.mode === 'medium', 'thinking remembered per model', back.body.thinking_by_model);
  const third = await post('/api/sessions/' + sessionId + '/messages', { content: 'third turn back on default' });
  expect((third.body.assistant_message.thinking || '').includes('thinking=high'), 'remembered thinking restored', third.body.assistant_message.thinking);

  // ACP reports its own flag and allows sending over the limit (warning only).
  await post('/api/context/config', {
    limit_tokens: 1000,
    autocompact_ratio: 0.8,
    autocompact_enabled: false,
    keep_recent_messages: 2,
    reserve_tokens: 100,
  });
  const acpCtx = await get('/api/sessions/' + sessionId + '/context?provider=agy-acp&model=test-model&draft=' + encodeURIComponent('y'.repeat(5000)));
  expect(acpCtx.status === 200 && acpCtx.body.is_acp === true, 'ACP context flag', acpCtx.body);
  expect(acpCtx.body.over_limit === true, 'ACP over-limit warning payload', acpCtx.body);

  if (bin) await verifyManagedOverflow(bin);

  console.log('Chat model ok: modelless send rejected, windowless model refused, model/thinking switch mid-turn applies next turn, per-model thinking restored, draft forecast, ACP warning payload');
} catch (err) {
  fail(err instanceof Error ? err.message : String(err));
}

async function verifyManagedOverflow(binPath) {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'cathedral-chat-overflow-'));
  const { spawn } = await import('node:child_process');
  const child = spawn(binPath, [], {
    env: {
      ...process.env,
      CATHEDRAL_DB: path.join(tmp, 'test.db'),
      CATHEDRAL_PORT: '0',
      CATHEDRAL_FAKE_LLM: '1',
      CATHEDRAL_CONTEXT_LIMIT: '2000',
      CATHEDRAL_AUTOCOMPACT_ENABLED: '0',
      CATHEDRAL_COMPACT_KEEP_MESSAGES: '1',
      CATHEDRAL_COMPACTION_RESERVE: '100',
      // The overflow scenario measures the context budget, so the repo's own
      // AGENTS.md must not be autoloaded into the prompt.
      CATHEDRAL_PROJECT_INSTRUCTIONS: '0',
      CATHEDRAL_STATIC_DIR: 'packages/ui/dist',
      CATHEDRAL_WORKSPACE: '.',
    },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  try {
    let buf = '';
    const localHost = await new Promise((resolve, reject) => {
      const timer = setTimeout(() => reject(new Error('overflow daemon start timeout: ' + buf)), 8000);
      child.stdout.on('data', (chunk) => {
        buf += chunk.toString();
        const m = buf.match(/^CATHEDRAL_LISTEN=(http:\/\/[^\s]+)/m);
        if (m) {
          clearTimeout(timer);
          resolve(m[1]);
        }
      });
      child.stderr.on('data', (chunk) => { buf += chunk.toString(); });
    });
    const lpost = async (p, body) => {
      const res = await fetch(localHost + p, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body),
      });
      return { status: res.status, body: await res.json().catch(() => ({})) };
    };
    const lget = async (p) => {
      const res = await fetch(localHost + p);
      return { status: res.status, body: await res.json().catch(() => ({})) };
    };

    await lpost('/api/settings/default-model', { provider: 'fake', model: 'fake-default' });
    const sess = await lpost('/api/sessions', { title: 'Overflow' });
    const sessionId = sess.body.id;
    let overflowSend = null;
    for (let i = 1; i <= 30; i++) {
      const res = await lpost('/api/sessions/' + sessionId + '/messages', {
        content: `overflow message ${i} ` + 'контекст '.repeat(20),
      });
      if (res.status === 201) {
        overflowSend = res;
        const ctx = await lget('/api/sessions/' + sessionId + '/context');
        if (ctx.body.compacted_count > 0) break;
      } else {
        throw new Error('managed overflow send failed before compact: ' + JSON.stringify(res));
      }
    }
    const afterCompact = await lget('/api/sessions/' + sessionId + '/context');
    if (!overflowSend || afterCompact.body.compacted_count === 0) {
      throw new Error('managed overflow did not compact before sending: ' + JSON.stringify(afterCompact.body));
    }
    if (afterCompact.body.limit_source !== 'env' || afterCompact.body.limit_tokens !== 2000) {
      throw new Error('overflow limit source: ' + JSON.stringify(afterCompact.body));
    }

    // A hook may veto manual compaction. When the context is already over the
    // hard limit, that veto must refuse the request instead of sending the
    // oversized prompt to the provider.
    const blockCompact = await lpost('/api/plugins/cathedral-hooks/api/hooks', {
      name: 'block-manual-compact',
      event: 'session_before_compact',
      command: ['sh', '-c', 'echo compact-vetoed >&2; exit 2'],
      timeout_ms: 3000,
      fail_policy: 'closed',
      enabled: true,
      priority: 10,
    });
    if (blockCompact.status !== 201) {
      throw new Error('create compact-blocking hook: ' + JSON.stringify(blockCompact));
    }

    const before = await lget('/api/sessions/' + sessionId + '/messages');
    const huge = await lpost('/api/sessions/' + sessionId + '/messages', {
      content: 'x'.repeat(30000),
    });
    if (huge.status !== 413 || !/blocked by a hook/i.test(huge.body.error || '')) {
      throw new Error('oversized request was not refused with 413: ' + JSON.stringify(huge));
    }
    const after = await lget('/api/sessions/' + sessionId + '/messages');
    if (after.body.messages.length !== before.body.messages.length) {
      throw new Error('refused overflow persisted a user message');
    }
  } finally {
    child.kill('SIGTERM');
    await new Promise((resolve) => {
      const timer = setTimeout(resolve, 2500);
      child.on('exit', () => { clearTimeout(timer); resolve(); });
      try { child.kill('SIGKILL'); } catch {}
    });
    fs.rmSync(tmp, { recursive: true, force: true });
  }
}
