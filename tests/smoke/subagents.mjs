import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { spawn } from 'node:child_process';

const bin = process.argv[2];
if (!bin) {
  console.error('usage: node subagents.mjs <core-binary>');
  process.exit(1);
}

const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'cathedral-subagents-'));
const dbPath = path.join(dir, 'test.db');
let child = null;
let host = '';

function stopDaemon() {
  return new Promise((resolve) => {
    if (!child) {
      resolve();
      return;
    }
    const current = child;
    child = null;
    const timer = setTimeout(() => {
      try { current.kill('SIGKILL'); } catch {}
      resolve();
    }, 3000);
    current.on('exit', () => { clearTimeout(timer); resolve(); });
    current.kill('SIGTERM');
  });
}

function startDaemon() {
  return new Promise((resolve, reject) => {
    const proc = spawn(bin, [], {
      env: {
        ...process.env,
        CATHEDRAL_DB: dbPath,
        CATHEDRAL_PORT: '0',
        CATHEDRAL_FAKE_LLM: '1',
        CATHEDRAL_STATIC_DIR: 'packages/ui/dist',
        CATHEDRAL_WORKSPACE: '.',
        CATHEDRAL_SUBAGENT_LIMIT: '1',
      },
      stdio: ['ignore', 'pipe', 'pipe'],
    });
    child = proc;
    let buf = '';
    const timer = setTimeout(() => reject(new Error('daemon start timeout: ' + buf)), 10000);
    proc.stdout.on('data', (chunk) => {
      buf += chunk.toString();
      const m = buf.match(/^CATHEDRAL_LISTEN=(http:\/\/[^\s]+)/m);
      if (m) {
        clearTimeout(timer);
        host = m[1];
        resolve();
      }
    });
    proc.stderr.on('data', (chunk) => { buf += chunk.toString(); });
  });
}

async function j(url, init) {
  const res = await fetch(host + url, init);
  const body = await res.json().catch(() => ({}));
  return { status: res.status, body };
}
const post = (url, payload) => j(url, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(payload) });
const get = (url) => j(url);
const del = (url) => j(url, { method: 'DELETE' });

function fail(message, extra) {
  console.error('SUBAGENTS FAIL:', message, extra === undefined ? '' : JSON.stringify(extra));
  process.exit(1);
}
function expect(value, message, extra) {
  if (!value) fail(message, extra);
}
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

async function waitTask(sessionId, taskId) {
  for (let i = 0; i < 100; i++) {
    const tasks = await get('/api/plugins/cathedral-subagents/api/subagents?session_id=' + sessionId);
    const task = (tasks.body.tasks || []).find((item) => item.id === taskId);
    if (task && task.status !== 'running') return task;
    await sleep(100);
  }
  fail('task did not finish', taskId);
}

async function waitTerminal(sessionId, taskId) {
  for (let i = 0; i < 150; i++) {
    const tasks = await get('/api/plugins/cathedral-subagents/api/subagents?session_id=' + sessionId);
    const task = (tasks.body.tasks || []).find((item) => item.id === taskId);
    if (task && ['done', 'failed', 'cancelled'].includes(task.status)) return task;
    await sleep(100);
  }
  fail('task did not reach a terminal state', taskId);
}

try {
  await startDaemon();
  await post('/api/settings/default-model', { provider: 'fake', model: 'fake-default' });
  const role = await post('/api/plugins/cathedral-subagents/api/roles', {
    name: 'sub-smoke',
    provider: 'fake',
    model: 'fake-default',
    thinking: 'high',
    policy_overrides: [],
  });
  expect(role.status === 201 && role.body.thinking === 'high', 'role with thinking', role);
  const roleId = role.body.id;

  const badRole = await post('/api/plugins/cathedral-subagents/api/roles', {
    name: 'bad-model',
    provider: 'fake',
    model: 'fake-no-window',
    thinking: '',
    policy_overrides: [],
  });
  const badSession = await post('/api/sessions', { title: 'Bad Role' });
  const badSpawn = await post('/api/plugins/cathedral-subagents/api/subagents', {
    session_id: badSession.body.id,
    role_id: badRole.body.id,
    prompt: 'should not start',
  });
  expect(badSpawn.status === 400 && /invalid model|context window/.test(badSpawn.body.error || ''), 'invalid role model refused', badSpawn);
  const badTasks = await get('/api/plugins/cathedral-subagents/api/subagents?session_id=' + badSession.body.id);
  expect((badTasks.body.tasks || []).length === 0, 'invalid role created no task', badTasks.body);

  const missing = await post('/api/plugins/cathedral-subagents/api/subagents', {
    session_id: badSession.body.id,
    role_id: 'role_missing',
    prompt: 'no role',
  });
  expect(missing.status === 400 && /role not found/.test(missing.body.error || ''), 'missing role refused', missing);
  await del('/api/sessions/' + badSession.body.id);

  // wait path: result is collected by the tool and no notification turn starts
  const waitSession = await post('/api/sessions', { title: 'Sub Wait' });
  const waitSid = waitSession.body.id;
  const longPrompt = 'word '.repeat(80);
  const spawned = await post('/api/plugins/cathedral-subagents/api/subagents', { session_id: waitSid, role_id: roleId, prompt: longPrompt });
  expect(spawned.status === 201 && spawned.body.status === 'running', 'spawn returns immediately', spawned);
  const waited = await post('/api/tools/run', {
    session_id: waitSid,
    tool: 'subagent_wait',
    args: { task_ids: spawned.body.id },
  });
  expect(waited.status === 200 && /result:/.test(waited.body.output || ''), 'wait returns the result', waited);
  await sleep(400);
  const waitMessages = await get('/api/sessions/' + waitSid + '/messages');
  expect((waitMessages.body.messages || []).length === 0, 'wait path starts no notification turn', waitMessages.body);

  // idle completion starts exactly one combined notification turn
  const autoSession = await post('/api/sessions', { title: 'Sub Auto' });
  const autoSid = autoSession.body.id;
  const autoSpawn = await post('/api/plugins/cathedral-subagents/api/subagents', { session_id: autoSid, role_id: roleId, prompt: 'short sub task' });
  const autoTask = await waitTask(autoSid, autoSpawn.body.id);
  expect(autoTask.status === 'done' && autoTask.result_text.includes('[fake:fake-default]'), 'task result persisted', autoTask);
  let autoMessages = { body: { messages: [] } };
  for (let i = 0; i < 60; i++) {
    autoMessages = await get('/api/sessions/' + autoSid + '/messages');
    if ((autoMessages.body.messages || []).length >= 2) break;
    await sleep(100);
  }
  const messages = autoMessages.body.messages || [];
  expect(messages.length === 2, 'one combined notification turn', messages);
  expect(messages[0].content.includes('Результаты сабагентов'), 'notification turn describes results', messages[0]);
  expect(messages[1].author === 'assistant', 'notification turn persisted assistant reply', messages[1]);
  await sleep(500);
  const stillMessages = await get('/api/sessions/' + autoSid + '/messages');
  expect((stillMessages.body.messages || []).length === 2, 'no duplicate notification turn', stillMessages.body);

  // admission queue: one slot means the second run waits, exposes started_at,
  // and can be cancelled before it ever reaches the provider.
  const queueSession = await post('/api/sessions', { title: 'Sub Queue' });
  const queueSid = queueSession.body.id;
  const firstRun = await post('/api/plugins/cathedral-subagents/api/subagents', {
    session_id: queueSid,
    role_id: roleId,
    prompt: 'word '.repeat(500),
  });
  expect(firstRun.status === 201 && firstRun.body.status === 'running', 'first run admitted', firstRun);
  expect(typeof firstRun.body.started_at === 'string' && firstRun.body.started_at !== '', 'admitted run records started_at', firstRun.body);
  await sleep(40);
  const secondRun = await post('/api/plugins/cathedral-subagents/api/subagents', {
    session_id: queueSid,
    role_id: roleId,
    prompt: 'word '.repeat(500),
  });
  expect(secondRun.status === 201 && secondRun.body.status === 'queued', 'second run waits for a slot', secondRun);
  expect(secondRun.body.started_at === '', 'queued run has no started_at', secondRun.body);
  const queuedCancel = await post('/api/plugins/cathedral-subagents/api/subagents/' + secondRun.body.id + '/cancel', {});
  expect(queuedCancel.status === 200 && /cancelled/.test(queuedCancel.body.status || ''), 'queued run cancels', queuedCancel);
  const queuedTask = await get('/api/plugins/cathedral-subagents/api/subagents/' + secondRun.body.id);
  expect(queuedTask.body.status === 'cancelled' && queuedTask.body.error_text === 'cancelled by user', 'queued cancellation persisted', queuedTask.body);

  // promotion: a task left in the queue starts when the slot frees, records
  // started_at, and finishes without another spawn.
  const promotedRun = await post('/api/plugins/cathedral-subagents/api/subagents', {
    session_id: queueSid,
    role_id: roleId,
    prompt: 'promoted task',
  });
  expect(promotedRun.status === 201 && promotedRun.body.status === 'queued' && promotedRun.body.started_at === '', 'promotion candidate waits', promotedRun);
  await post('/api/plugins/cathedral-subagents/api/subagents/' + firstRun.body.id + '/cancel', {});
  const cancelledFirst = await waitTask(queueSid, firstRun.body.id);
  expect(cancelledFirst.status === 'cancelled', 'running run cancels', cancelledFirst);
  const promoted = await waitTerminal(queueSid, promotedRun.body.id);
  expect(promoted.status === 'done', 'queued run promoted and finished', promoted);
  expect(typeof promoted.started_at === 'string' && promoted.started_at !== '', 'promoted run records started_at', promoted);
  expect((promoted.result_text || '').includes('[fake:fake-default]'), 'promoted run keeps its result', promoted);
  await del('/api/sessions/' + queueSid);

  // daemon restart fails a running task and never restarts it
  const restartSession = await post('/api/sessions', { title: 'Sub Restart' });
  const restartSid = restartSession.body.id;
  const restartSpawn = await post('/api/plugins/cathedral-subagents/api/subagents', {
    session_id: restartSid,
    role_id: roleId,
    prompt: 'word '.repeat(500),
  });
  await sleep(80);
  await stopDaemon();
  await startDaemon();
  const restartedTasks = await get('/api/plugins/cathedral-subagents/api/subagents?session_id=' + restartSid);
  const restartedTask = (restartedTasks.body.tasks || [])[0];
  expect(restartSpawn.body.id === restartedTask?.id, 'task survives restart record', restartedTasks.body);
  expect(restartedTask.status === 'failed' && restartedTask.error_text === 'daemon restarted', 'running task failed after restart', restartedTask);

  // fork does not inherit tasks, delete removes them
  const forkSource = await post('/api/sessions', { title: 'Sub Fork Source' });
  const forkSid = forkSource.body.id;
  await post('/api/sessions/' + forkSid + '/messages', { content: 'root for fork' });
  const forkSpawn = await post('/api/plugins/cathedral-subagents/api/subagents', { session_id: forkSid, role_id: roleId, prompt: 'fork task' });
  const forkWaited = await post('/api/tools/run', {
    session_id: forkSid,
    tool: 'subagent_wait',
    args: { task_ids: forkSpawn.body.id },
  });
  expect(forkWaited.status === 200, 'fork source task waited', forkWaited);
  const sourceMessages = await get('/api/sessions/' + forkSid + '/messages');
  const head = (sourceMessages.body.messages || []).slice(-1)[0];
  const forked = await post('/api/sessions/' + forkSid + '/fork', { message_id: head.id });
  expect(forked.status === 201, 'fork created', forked);
  const forkTasks = await get('/api/plugins/cathedral-subagents/api/subagents?session_id=' + forked.body.session.id);
  expect((forkTasks.body.tasks || []).length === 0, 'fork sees no tasks', forkTasks.body);
  const sourceTasks = await get('/api/plugins/cathedral-subagents/api/subagents?session_id=' + forkSid);
  expect((sourceTasks.body.tasks || []).length === 1, 'source keeps its task', sourceTasks.body);

  const deleteSession = await post('/api/sessions', { title: 'Sub Delete' });
  const deleteSid = deleteSession.body.id;
  await post('/api/plugins/cathedral-subagents/api/subagents', { session_id: deleteSid, role_id: roleId, prompt: 'word '.repeat(500) });
  const deleted = await del('/api/sessions/' + deleteSid);
  expect(deleted.status === 200, 'delete parent chat', deleted);
  const deletedTasks = await get('/api/plugins/cathedral-subagents/api/subagents?session_id=' + deleteSid);
  expect((deletedTasks.body.tasks || []).length === 0, 'tasks removed with the chat', deletedTasks.body);

  // disable/enable gate: the plugin namespace 404s while disabled and the
  // legacy unprefixed routes stay gone; re-enabling restores the routes.
  const put = (url, payload) => j(url, { method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(payload) });
  const disabled = await put('/api/plugins/cathedral-subagents', { enabled: false });
  expect(disabled.status === 200 && disabled.body.enabled === false, 'disable cathedral-subagents', disabled);
  const rolesWhileDisabled = await get('/api/plugins/cathedral-subagents/api/roles');
  expect(rolesWhileDisabled.status === 404, 'roles 404 while disabled', rolesWhileDisabled);
  const tasksWhileDisabled = await get('/api/plugins/cathedral-subagents/api/subagents');
  expect(tasksWhileDisabled.status === 404, 'subagents 404 while disabled', tasksWhileDisabled);
  const legacy = await get('/api/roles');
  expect(legacy.status === 404, 'legacy /api/roles route removed', legacy);
  const enabled = await put('/api/plugins/cathedral-subagents', { enabled: true });
  expect(enabled.status === 200 && enabled.body.enabled === true, 're-enable cathedral-subagents', enabled);
  const rolesRestored = await get('/api/plugins/cathedral-subagents/api/roles');
  expect(rolesRestored.status === 200 && (rolesRestored.body.roles || []).some((r) => r.id === roleId), 'roles restored after re-enable', rolesRestored);

  console.log('Subagents ok: role/model validation, admission queue + queued cancel + promotion, wait without duplicate turn, one combined notification turn, restart failure, fork isolation, delete cleanup, plugin disable/enable gate');
} finally {
  await stopDaemon();
  fs.rmSync(dir, { recursive: true, force: true });
}
