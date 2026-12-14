import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { spawn } from 'node:child_process';

const bin = process.argv[2];
if (!bin) {
  console.error('usage: node acp.mjs <core-binary>');
  process.exit(1);
}

const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'cathedral-acp-'));
const binDir = path.join(dir, 'bin');
const logPath = path.join(dir, 'acp.log');
const PNG_DATA = 'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAFgwJ/lK3V0wAAAABJRU5ErkJggg==';
fs.mkdirSync(binDir, { recursive: true });
const mockSource = new URL('./mock-agy.mjs', import.meta.url);
for (const name of ['agy', 'codex-acp', 'opencode', 'opencode2']) {
  const target = path.join(binDir, name);
  fs.copyFileSync(mockSource, target);
  fs.chmodSync(target, 0o755);
}
fs.writeFileSync(logPath, '');

function fail(message, extra) {
  console.error('ACP FAIL:', message, extra === undefined ? '' : JSON.stringify(extra));
  process.exit(1);
}
function expect(value, message, extra) {
  if (!value) fail(message, extra);
}

const child = spawn(bin, [], {
  env: {
    ...process.env,
    PATH: binDir + ':' + (process.env.PATH || ''),
    MOCK_ACP_LOG: logPath,
    CATHEDRAL_DB: path.join(dir, 'test.db'),
    CATHEDRAL_PORT: '0',
    CATHEDRAL_FAKE_LLM: '0',
    CATHEDRAL_STATIC_DIR: 'packages/ui/dist',
    CATHEDRAL_WORKSPACE: '.',
    // The ACP scenario asserts the exact prompt plumbing, so the repo's own
    // AGENTS.md must not be autoloaded into the system prompt.
    CATHEDRAL_PROJECT_INSTRUCTIONS: '0',
  },
  stdio: ['ignore', 'pipe', 'pipe'],
});

try {
  let buf = '';
  const host = await new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error('daemon start timeout: ' + buf)), 10000);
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

  async function j(url, init) {
    const res = await fetch(host + url, init);
    const body = await res.json().catch(() => ({}));
    return { status: res.status, body };
  }
  const post = (url, payload) => j(url, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(payload) });
  const patch = (url, payload) => j(url, { method: 'PATCH', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(payload) });
  const get = (url) => j(url);

  function prompts() {
    return fs
      .readFileSync(logPath, 'utf8')
      .split('\n')
      .filter(Boolean)
      .map((line) => {
        try {
          return JSON.parse(line);
        } catch {
          return null;
        }
      })
      .filter(Boolean);
  }

  const catalog = await get('/api/models?refresh=1');
  const acpModel = (catalog.body.models || []).find((m) => m.provider === 'agy-acp' && m.id === 'test-model');
  expect(acpModel?.context_limit === 100000, 'ACP model reports its window', catalog.body.models);
  expect(Array.isArray(acpModel?.thinking_modes) && acpModel.thinking_modes.join(',') === 'low,high', 'ACP thinking modes parsed', acpModel);
  expect(acpModel?.default_thinking === 'high', 'ACP default thinking parsed', acpModel);
  expect(acpModel?.supports_images === true, 'ACP promptCapabilities.image maps to supports_images', acpModel);
  const codexModel = (catalog.body.models || []).find((m) => m.provider === 'codex-acp' && m.id === 'codex-acp-pro');
  expect(codexModel && codexModel.thinking_modes?.join(',') === 'low,high', 'codex-acp models discovered from configOptions', catalog.body.models);
  const opencodeModel = (catalog.body.models || []).find((m) => m.provider === 'opencode-acp' && m.id === 'opencode-pro');
  expect(opencodeModel && opencodeModel.thinking_modes?.join(',') === 'low,high', 'opencode-acp models discovered from configOptions', catalog.body.models);

  await post('/api/settings/default-model', { provider: 'agy-acp', model: 'test-model' });
  const sessRes = await post('/api/sessions', { title: 'ACP switching' });
  expect(sessRes.status === 201 && sessRes.body.provider === 'agy-acp', 'session gets ACP model', sessRes);
  const sessionId = sessRes.body.id;

  const t1 = await post('/api/sessions/' + sessionId + '/messages', { content: 'first acp message' });
  expect(t1.status === 201 && t1.body.assistant_message.content.includes('ACP response'), 'first ACP turn', t1);
  const p1 = prompts().find((p) => p.prompt.includes('first acp message'));
  expect(
    p1 &&
      p1.prompt.includes('You are an agent running inside Cathedral.') &&
      p1.prompt.endsWith('first acp message') &&
      !p1.prompt.includes('История диалога'),
    'first ACP prompt carries base instructions without duplicated history',
    p1,
  );
  expect(p1.thought === 'high', 'ACP provider default thinking', p1);

  // ACP images travel as image blocks in the current prompt only.
  const uploaded = await post('/api/sessions/' + sessionId + '/attachments', {
    name: 'pixel.png',
    mime: 'image/png',
    data_url: PNG_DATA,
    width: 1,
    height: 1,
  });
  expect(uploaded.status === 201, 'upload image for ACP turn', uploaded);
  const tImage = await post('/api/sessions/' + sessionId + '/messages', {
    content: 'image acp message',
    attachment_ids: [uploaded.body.id],
  });
  expect(tImage.status === 201, 'ACP turn with image', tImage);
  const pImage = prompts().find((p) => p.prompt.includes('image acp message'));
  const imageBlock = pImage?.blocks?.find((block) => block.type === 'image');
  expect(imageBlock && imageBlock.mimeType === 'image/png' && imageBlock.data.length > 0, 'ACP prompt carries an image block', pImage);

  // Thinking is applied through session/set_config_option before the next turn.
  const low = await patch('/api/sessions/' + sessionId, { thinking: 'low' });
  expect(low.status === 200, 'set ACP thinking low', low);
  const tThink = await post('/api/sessions/' + sessionId + '/messages', { content: 'acp low thinking' });
  expect(tThink.status === 201, 'ACP turn with new thinking', tThink);
  const pThink = prompts().find((p) => p.prompt.includes('acp low thinking'));
  expect(pThink?.thought === 'low', 'ACP thinking applied to the next turn', pThink);
  await patch('/api/sessions/' + sessionId, { thinking: 'high' });

  // Another provider handles the middle of the conversation.
  const toFake = await patch('/api/sessions/' + sessionId, { provider: 'fake', model: 'fake-default' });
  expect(toFake.status === 200, 'switch to managed provider', toFake);
  const t2 = await post('/api/sessions/' + sessionId + '/messages', { content: 'second acp message' });
  expect(t2.status === 201 && t2.body.assistant_message.content.includes('[fake:fake-default]'), 'managed middle turn', t2);

  // Returning to ACP must send only the delta, not the whole history.
  await patch('/api/sessions/' + sessionId, { provider: 'agy-acp', model: 'test-model' });
  const t3 = await post('/api/sessions/' + sessionId + '/messages', { content: 'third acp message' });
  expect(t3.status === 201, 'third ACP turn', t3);
  const p3 = prompts().find((p) => p.prompt.includes('third acp message'));
  expect(p3, 'third ACP prompt logged', prompts());
  expect(p3.sessionId === p1.sessionId, 'returning to ACP reuses the session', { first: p1.sessionId, third: p3.sessionId });
  expect(p3.prompt.includes('second acp message'), 'delta contains the missing user message', p3.prompt.slice(0, 300));
  expect(p3.prompt.includes('[fake:fake-default]'), 'delta contains the missing assistant reply', p3.prompt.slice(0, 300));
  expect(!p3.prompt.includes('first acp message'), 'delta excludes already synced history', p3.prompt.slice(0, 300));

  // A compaction on another provider invalidates the watermark: a fresh ACP
  // session receives the summary and the live tail.
  await patch('/api/sessions/' + sessionId, { provider: 'fake', model: 'fake-default' });
  const between = await post('/api/sessions/' + sessionId + '/messages', { content: 'managed turn between acp' });
  expect(between.status === 201, 'managed turn before compaction', between);
  const cfg = await post('/api/context/config', {
    limit_tokens: 128000,
    autocompact_ratio: 0.8,
    autocompact_enabled: false,
    keep_recent_messages: 2,
    reserve_tokens: 1024,
  });
  expect(cfg.status === 200, 'context config for compaction', cfg);
  const comp = await post('/api/sessions/' + sessionId + '/compact', {});
  expect(comp.status === 202 && comp.body.status === 'started', 'compaction starts in the background', comp);
  let compacted = null;
  for (let i = 0; i < 100; i++) {
    const inspected = await j('/api/sessions/' + sessionId + '/context');
    if (inspected.status === 200 && inspected.body.compacted_count > 0) {
      compacted = inspected.body;
      break;
    }
    await new Promise((resolve) => setTimeout(resolve, 50));
  }
  expect(compacted && compacted.compacted_count > 0, 'compaction lands in the context inspector', compacted);

  await patch('/api/sessions/' + sessionId, { provider: 'agy-acp', model: 'test-model' });
  const t4 = await post('/api/sessions/' + sessionId + '/messages', { content: 'fourth acp message' });
  expect(t4.status === 201, 'fourth ACP turn', t4);
  const p4 = prompts().find((p) => p.prompt.includes('fourth acp message'));
  expect(p4, 'fourth prompt logged', prompts());
  expect(p4.sessionId !== p1.sessionId, 'compacted watermark opens a new ACP session', { old: p1.sessionId, next: p4.sessionId });
  expect(/Активный контекст Cathedral/.test(p4.prompt), 'new ACP session receives active context', p4.prompt.slice(0, 300));
  expect(/Сводка/.test(p4.prompt), 'new ACP session receives the Cathedral summary', p4.prompt.slice(0, 600));
  expect((p4.blocks || []).every((block) => block.type !== 'image'), 'new ACP session transfers text history only', p4.blocks);

  // A fork gets its own ACP session while the original branch keeps its own.
  const messages = (await get('/api/sessions/' + sessionId + '/messages')).body.messages;
  const headId = messages[messages.length - 1].id;
  const forked = await post('/api/sessions/' + sessionId + '/fork', { message_id: headId });
  expect(forked.status === 201 && forked.body.session.provider === 'agy-acp', 'fork inherits ACP model', forked.body.session);
  const forkId = forked.body.session.id;
  const f1 = await post('/api/sessions/' + forkId + '/messages', { content: 'fork acp message' });
  expect(f1.status === 201, 'fork ACP turn', f1);
  const pf = prompts().find((p) => p.prompt.includes('fork acp message'));
  expect(pf && pf.sessionId !== p4.sessionId, 'fork uses a separate ACP session', { parent: p4.sessionId, fork: pf?.sessionId });
  expect(/Активный контекст Cathedral/.test(pf.prompt), 'fork ACP session receives inherited context', pf.prompt.slice(0, 300));

  const o1 = await post('/api/sessions/' + sessionId + '/messages', { content: 'original acp message' });
  expect(o1.status === 201, 'original branch still sends', o1);
  const po = prompts().find((p) => p.prompt.includes('original acp message'));
  expect(po && po.sessionId === p4.sessionId, 'original branch keeps its ACP session', { expected: p4.sessionId, got: po?.sessionId });

  // Switching to opencode-acp and codex-acp applies configOptions-based model
  // selection on the next turn. The daemon does not warm a process just
  // because the model changed: reading the forecast must answer without
  // spawning an agent, and the first turn is what learns the window.
  await patch('/api/sessions/' + sessionId, { provider: 'opencode-acp', model: 'opencode-pro' });
  const promptsBefore = prompts().length;
  const coldCtx = await get('/api/sessions/' + sessionId + '/context');
  expect(coldCtx.status === 200, 'context forecast answers after a provider switch', coldCtx);
  expect(prompts().length === promptsBefore, 'model switch does not start a turn or warm a process', prompts());
  const ocTurn = await post('/api/sessions/' + sessionId + '/messages', { content: 'opencode acp message with-tools' });
  expect(ocTurn.status === 201 && ocTurn.body.assistant_message.content.includes('opencode ACP response'), 'opencode-acp turn', ocTurn);
  const ocMsg = ocTurn.body.assistant_message;
  expect(Array.isArray(ocMsg.tool_calls) && ocMsg.tool_calls.length === 1 && ocMsg.tool_calls[0].tool === 'read' && ocMsg.tool_calls[0].status === 'ok', 'ACP tool_calls persisted', ocMsg);
  expect(Array.isArray(ocMsg.parts) && ocMsg.parts.map((p) => p.part_type).join(',') === 'thinking,tools,text', 'ACP ordered parts persisted', ocMsg.parts);
  const ocCtx = await get('/api/sessions/' + sessionId + '/context');
  expect(ocCtx.status === 200 && ocCtx.body.model_limit_tokens === 1000000, 'ACP usage_update size updates model context window', ocCtx.body);
  expect(ocCtx.body.measured_tokens > 0, 'ACP usage_update records measured tokens', ocCtx.body);
  const pOc = prompts().find((p) => p.prompt.includes('opencode acp message'));
  expect(pOc && pOc.agent === 'opencode' && pOc.model === 'opencode-pro', 'opencode-acp switched model via configOptions', pOc);

  // A provider-native background subagent answers with a running receipt, the
  // parent step ends, and the continuation arrives later on the same connection.
  const bgTurn = await post('/api/sessions/' + sessionId + '/messages', { content: 'background subagent run' });
  expect(bgTurn.status === 201, 'background subagent turn', bgTurn);
  const bgMsg = bgTurn.body.assistant_message;
  expect(
    bgMsg.content.includes('holding for background') && bgMsg.content.includes('parent continuation'),
    'parent continues after the subagent report',
    bgMsg,
  );
  expect(
    !bgMsg.content.includes('child says hi') && !bgMsg.content.includes('<subagent'),
    'child output stays out of the parent answer',
    bgMsg,
  );
  const bgTask = (bgMsg.tool_calls || []).find((call) => call.detail === 'bg scout' || call.tool === 'agent');
  expect(
    bgTask && bgTask.status === 'ok' && bgTask.output.includes('child says hi'),
    'background subagent task visible with the child summary',
    bgMsg.tool_calls,
  );

  await patch('/api/sessions/' + sessionId, { provider: 'codex-acp', model: 'codex-acp-pro' });
  const cxTurn = await post('/api/sessions/' + sessionId + '/messages', { content: 'codex acp message' });
  expect(cxTurn.status === 201 && cxTurn.body.assistant_message.content.includes('codex-acp ACP response'), 'codex-acp turn', cxTurn);
  const pCx = prompts().find((p) => p.prompt.includes('codex acp message'));
  expect(pCx && pCx.agent === 'codex-acp' && pCx.model === 'codex-acp-pro', 'codex-acp switched model via configOptions', pCx);

  // A session bound to a project directory spawns its ACP provider in that
  // directory (both process cwd and session/new cwd), not the daemon launch pwd.
  const projectDir = path.join(dir, 'project-a');
  fs.mkdirSync(projectDir, { recursive: true });
  const projSess = await post('/api/sessions', { title: 'Project ACP', workspace: projectDir });
  expect(projSess.status === 201, 'create project ACP session', projSess);
  const projTurn = await post('/api/sessions/' + projSess.body.id + '/messages', { content: 'project dir acp message' });
  expect(projTurn.status === 201 && projTurn.body.assistant_message.content.includes('ACP response'), 'project ACP turn', projTurn);
  const pProj = prompts().find((p) => p.prompt.includes('project dir acp message'));
  expect(pProj && pProj.cwd === fs.realpathSync(projectDir), 'ACP process spawned in project dir', pProj);
  expect(pProj && pProj.sessionCwd === projectDir, 'ACP session/new received project dir cwd', pProj);

  console.log('ACP switching ok: agy-acp, codex-acp, opencode-acp, configOptions models, delta on return, compaction, and forks');
} finally {
  child.kill('SIGTERM');
  await new Promise((resolve) => {
    const timer = setTimeout(resolve, 2500);
    child.on('exit', () => { clearTimeout(timer); resolve(); });
    try { child.kill('SIGKILL'); } catch {}
  });
  fs.rmSync(dir, { recursive: true, force: true });
}
