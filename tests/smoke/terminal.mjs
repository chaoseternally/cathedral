import assert from 'node:assert/strict';
import { once } from 'node:events';
import { existsSync, mkdtempSync, readFileSync, realpathSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { setTimeout as delay } from 'node:timers/promises';

const host = process.argv[2];
const encoder = new TextEncoder();
const ringLimit = 512 * 1024;
const root = mkdtempSync(join(tmpdir(), 'cathedral-pty-'));
const terminals = new Set();

async function request(path, init) {
  const response = await fetch(host + path, init);
  assert.equal(response.status, 200, `${init?.method ?? 'GET'} ${path}`);
  return response.json();
}

function socketFor(id) {
  const ws = new WebSocket(`${host.replace(/^http/, 'ws')}/ws/terminals/${id}`);
  ws.binaryType = 'arraybuffer';
  return ws;
}

async function until(check, message) {
  const deadline = performance.now() + 5000;
  do {
    const result = check();
    if (result) return result;
    await delay(10);
  } while (performance.now() < deadline);
  assert.fail(message);
}

function connect(id) {
  const ws = socketFor(id);
  const closed = once(ws, 'close');
  const decoder = new TextDecoder();
  const frames = [];
  let output = '';
  ws.onmessage = ({ data }) => {
    if (typeof data === 'string') {
      frames.push(JSON.parse(data));
    } else {
      if (frames.length === 1) frames.push(data);
      output += decoder.decode(data, { stream: true });
    }
  };
  return {
    async snapshot() {
      await until(() => frames.length >= 2, 'ready and snapshot not received');
      assert.equal(frames[0].type, 'ready');
      assert.ok(frames[1] instanceof ArrayBuffer);
      return new TextDecoder().decode(frames[1]);
    },
    send(command) { ws.send(encoder.encode(command + '\r')); },
    resize(cols, rows) { ws.send(JSON.stringify({ type: 'resize', cols, rows })); },
    waitFor(pattern) { return until(() => pattern.exec(output), `missing output: ${pattern}`); },
    waitExit() { return until(() => frames.find((frame) => frame.type === 'exit'), 'exit frame not received'); },
    async close() { ws.close(); await closed; },
  };
}

function running(pid) {
  try {
    const stat = readFileSync(`/proc/${pid}/stat`, 'utf8');
    return stat[stat.lastIndexOf(')') + 2] !== 'Z';
  } catch (err) {
    if (err.code === 'ENOENT') return false;
    throw err;
  }
}

try {
  const project = await request('/api/projects/open', {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ path: root }),
  });
  const projectTerminals = `/api/projects/${project.id}/plugins/cathedral-terminal/api/terminals`;
  const terminalItem = (id) => `/api/plugins/cathedral-terminal/api/terminals/${id}`;
  const create = async () => {
    const terminal = await request(projectTerminals, { method: 'POST' });
    assert.equal(terminal.root, realpathSync(root));
    assert.ok(terminal.terminal_id);
    terminals.add(terminal.terminal_id);
    return terminal.terminal_id;
  };
  const remove = async (id) => {
    await request(terminalItem(id), { method: 'DELETE' });
    terminals.delete(id);
  };

  assert.equal((await fetch(host + projectTerminals, {
    method: 'POST', headers: { Origin: 'https://example.invalid' },
  })).status, 403);
  const firstId = await create();
  const otherId = await create();
  assert.notEqual(firstId, otherId);
  const first = connect(firstId);
  const other = connect(otherId);
  await Promise.all([first.snapshot(), other.snapshot()]);
  first.resize(123, 45);
  first.send('printf "\\nROOT=%s\\nPID=%s\\nSIZE=%s\\nTERM=%s\\n" "$(pwd)" "$$" "$(stty size)" "$TERM"');
  const [, cwd, shellPid, size, term] = await first.waitFor(/\r\nROOT=([^\r\n]+)\r\nPID=(\d+)\r\nSIZE=([^\r\n]+)\r\nTERM=([^\r\n]+)/);
  assert.equal(cwd, realpathSync(root));
  assert.equal(size, '45 123');
  assert.equal(term, 'xterm-256color');
  other.send('printf "\\nPID=%s\\n" "$$"');
  const [, otherPid] = await other.waitFor(/\r\nPID=(\d+)\r\n/);
  assert.notEqual(shellPid, otherPid, 'tabs must not share a shell');
  await first.close();
  assert.ok(running(shellPid), 'disconnect killed shell');
  const back = connect(firstId);
  assert.ok((await back.snapshot()).includes(`\r\nPID=${shellPid}\r\n`), 'reconnect did not replay output');

  // Overflow the ring while detached; reconnect must get only the last 512 KiB.
  back.send('printf "\\nRING=%s\\n" START; sleep 0.2; head -c 600000 /dev/zero | tr "\\000" x; printf "\\nRING=%s\\n" END; touch .ring-done');
  await back.waitFor(/\r\nRING=START\r\n/);
  await back.close();
  await until(() => existsSync(join(root, '.ring-done')), 'detached shell stopped producing output');
  const tail = connect(firstId);
  await tail.snapshot();
  await tail.waitFor(/\r\nRING=END\r\n/);
  await tail.close();
  const replay = connect(firstId);
  const snapshot = await replay.snapshot();
  assert.equal(snapshot.length, ringLimit);
  assert.ok(snapshot.startsWith('x'.repeat(64)) && snapshot.includes('\r\nRING=END\r\n'));
  const listed = await request(projectTerminals);
  const info = listed.terminals.find(({ terminal_id }) => terminal_id === firstId);
  assert.deepEqual([info.cols, info.rows, info.buffered_bytes], [123, 45, ringLimit]);

  replay.send('(trap "" HUP TERM; exec sleep 1000) & printf "\\nJOB=%s\\n" "$!"');
  const [, job] = await replay.waitFor(/\r\nJOB=(\d+)\r\n/);
  assert.ok(running(job), 'background job never started');
  await remove(firstId);
  await until(() => !running(shellPid) && !running(job), 'shell or job survived explicit close');
  assert.ok(running(otherPid), 'closing one tab stopped a separate shell');
  await replay.close();
  assert.equal((await fetch(`${host}${terminalItem(firstId)}`, { method: 'HEAD' })).status, 404);
  const gone = socketFor(firstId);
  gone.onopen = () => assert.fail('closed terminal accepted a websocket');
  await once(gone, 'close', { signal: AbortSignal.timeout(5000) });

  other.send('printf "\\nBYE=%s\\n" done; exit 9');
  await other.waitFor(/\r\nBYE=done\r\n/);
  assert.equal((await other.waitExit()).code, 9);
  await other.close();
  assert.deepEqual((await request(projectTerminals)).terminals, []);
  const exited = connect(otherId);
  assert.ok((await exited.snapshot()).includes('\r\nBYE=done\r\n'));
  assert.equal((await exited.waitExit()).code, 9);
  await exited.close();
  await remove(otherId);

  // Disabling `cathedral-terminal` closes shells and refuses every terminal
  // route (HTTP and the WS PTY upgrade); re-enabling restores them.
  const gatedId = await create();
  const gated = connect(gatedId);
  await gated.snapshot();
  const renamed = await request(terminalItem(gatedId), {
    method: 'PATCH', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ title: 'smoke' }),
  });
  assert.equal(renamed.terminal_id, gatedId);
  const setTerminalEnabled = async (enabled) => {
    const response = await fetch(`${host}/api/plugins/cathedral-terminal`, {
      method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ enabled }),
    });
    assert.equal(response.status, 200, `toggle cathedral-terminal to ${enabled}`);
    assert.equal((await response.json()).enabled, enabled);
  };
  await setTerminalEnabled(false);
  assert.equal((await fetch(host + projectTerminals)).status, 404, 'list while disabled');
  assert.equal((await fetch(host + projectTerminals, { method: 'POST' })).status, 404, 'create while disabled');
  assert.equal((await fetch(`${host}${terminalItem(gatedId)}`, { method: 'HEAD' })).status, 404, 'exists while disabled');
  assert.equal((await fetch(`${host}${terminalItem(gatedId)}`, {
    method: 'PATCH', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ title: 'x' }),
  })).status, 404, 'rename while disabled');
  assert.equal((await fetch(`${host}${terminalItem(gatedId)}`, { method: 'DELETE' })).status, 404, 'close while disabled');
  assert.equal((await fetch(`${host}/api/plugins/cathedral-terminal/api/config`)).status, 404, 'config while disabled');
  const refused = socketFor(gatedId);
  refused.onopen = () => assert.fail('disabled terminal accepted a websocket');
  await once(refused, 'close', { signal: AbortSignal.timeout(5000) });
  await gated.close();
  terminals.delete(gatedId);
  await setTerminalEnabled(true);
  const restoredId = await create();
  const restored = connect(restoredId);
  await restored.snapshot();
  await restored.close();
  await remove(restoredId);
  console.log('PTY ok: project cwd, raw I/O, resize, independent shells, bounded replay, exit status, process cleanup, origin check and plugin disable/enable gate');
} finally {
  await Promise.allSettled([...terminals].map((id) => fetch(`${host}/api/plugins/cathedral-terminal/api/terminals/${id}`, { method: 'DELETE' })));
  rmSync(root, { recursive: true, force: true });
}
