import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { spawn } from 'node:child_process';

// Regression: reading the model catalog, the context window or the provider
// auth state must never spawn `agy acp`. Only a machine with no persisted
// catalog (or an explicit ?refresh=1) pays for a probe session.
const bin = process.argv[2];
if (!bin) {
  console.error('usage: node acp-probe.mjs <core-binary>');
  process.exit(1);
}

function fail(message, extra) {
  console.error('ACP PROBE FAIL:', message, extra === undefined ? '' : JSON.stringify(extra));
  process.exit(1);
}
function expect(value, message, extra) {
  if (!value) fail(message, extra);
}

const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'cathedral-acp-probe-'));
const binDir = path.join(dir, 'bin');
const dbPath = path.join(dir, 'test.db');
const spawnLog = path.join(dir, 'spawn.log');
const mockSource = new URL('./mock-agy.mjs', import.meta.url).pathname;
fs.mkdirSync(binDir, { recursive: true });
fs.writeFileSync(spawnLog, '');

// Every invocation of `agy` (acp or usage) is recorded before delegating to
// the ACP mock, so the test sees exactly how many agent processes the daemon
// started.
const wrapper = `#!/bin/sh
echo "$@" >> "${spawnLog}"
exec node "${mockSource}" "$@"
`;
const agyPath = path.join(binDir, 'agy');
fs.writeFileSync(agyPath, wrapper);
fs.chmodSync(agyPath, 0o755);

function acpSpawns() {
  return fs
    .readFileSync(spawnLog, 'utf8')
    .split('\n')
    .filter((line) => line.trim() === 'acp').length;
}

async function startDaemon() {
  const env = {
    ...process.env,
    PATH: binDir + ':' + (process.env.PATH || ''),
    CATHEDRAL_DB: dbPath,
    CATHEDRAL_PORT: '0',
    CATHEDRAL_FAKE_LLM: '0',
    CATHEDRAL_STATIC_DIR: 'packages/ui/dist',
    CATHEDRAL_WORKSPACE: '.',
    CATHEDRAL_PROJECT_INSTRUCTIONS: '0',
  };
  // No other ACP providers in this scenario.
  for (const key of ['OPENCODE_GO_API_KEY', 'OPENAI_CODEX_ACCESS_TOKEN']) delete env[key];
  const child = spawn(bin, [], { env, stdio: ['ignore', 'pipe', 'pipe'] });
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
  return { child, host };
}

async function stopDaemon(child) {
  try {
    child.kill('SIGKILL');
  } catch {}
}

async function j(host, url, init) {
  const res = await fetch(host + url, init);
  const body = await res.json().catch(() => ({}));
  return { status: res.status, body };
}

const cleanup = () => {
  try {
    fs.rmSync(dir, { recursive: true, force: true });
  } catch {}
};

let current = null;
try {
  current = await startDaemon();
  const { host } = current;

  // The very first catalog load on a fresh DB is the one allowed probe.
  const catalog = await j(host, '/api/models');
  expect(catalog.status === 200, 'catalog answers', catalog);
  const agyModel = (catalog.body.models || []).find((m) => m.provider === 'agy-acp');
  expect(agyModel, 'catalog lists the agy model', catalog.body.models);
  const afterFirstProbe = acpSpawns();
  expect(afterFirstProbe >= 1, 'fresh machine probes once to learn the catalog', acpSpawns());

  // Read paths: repeated catalog/context/auth reads must not spawn the agent.
  const session = await j(host, '/api/sessions', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ title: 'Probe-free reads' }),
  });
  expect(session.status === 201, 'create session', session);
  const sessionId = session.body.id;
  const patched = await j(host, '/api/sessions/' + sessionId, {
    method: 'PATCH',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ provider: 'agy-acp', model: agyModel.id }),
  });
  expect(patched.status === 200, 'select the agy model', patched);

  for (let i = 0; i < 5; i++) {
    await j(host, '/api/models');
    await j(host, '/api/sessions/' + sessionId + '/context?draft=' + encodeURIComponent('hello '.repeat(i + 1)));
    await j(host, '/api/providers/acp-auth?provider=agy-acp&refresh=1');
    await new Promise((resolve) => setTimeout(resolve, 100));
  }
  expect(
    acpSpawns() === afterFirstProbe,
    'catalog/context/auth reads never spawn `agy acp`',
    { before: afterFirstProbe, after: acpSpawns(), log: fs.readFileSync(spawnLog, 'utf8') },
  );

  // A daemon restart with the persisted catalog stays probe-free as well.
  await stopDaemon(current.child);
  current = await startDaemon();
  await j(current.host, '/api/models');
  await j(current.host, '/api/sessions/' + sessionId + '/context');
  await new Promise((resolve) => setTimeout(resolve, 200));
  expect(
    acpSpawns() === afterFirstProbe,
    'restart reuses the persisted catalog instead of probing',
    { before: afterFirstProbe, after: acpSpawns(), log: fs.readFileSync(spawnLog, 'utf8') },
  );

  // An explicit refresh is the documented way to probe again.
  await j(current.host, '/api/models?refresh=1');
  expect(acpSpawns() > afterFirstProbe, 'explicit ?refresh=1 probes the agent', acpSpawns());

  await stopDaemon(current.child);
  cleanup();
  console.log('ACP probe ok: one startup probe, probe-free catalog/context/auth reads, persisted across restart, explicit refresh probes');
  process.exit(0);
} catch (err) {
  if (current) await stopDaemon(current.child);
  cleanup();
  fail(err instanceof Error ? err.message : String(err));
}
