// Rich `@` context references end-to-end: workspace boundary and symlink
// security, the 1 MiB/binary `@file` rules, the bounded `@dir` walk (depth,
// file, per-file and total caps, ignore rules), `@session` extraction and
// access control, the persisted snapshot, and delivery to both the
// OpenAI-compatible and ACP providers without the 16 000-byte chat cap.
import http from 'node:http';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { execFileSync, spawn } from 'node:child_process';

const bin = process.argv[2] ? path.resolve(process.argv[2]) : '';
if (!bin) {
  console.error('usage: node references.mjs <flick-main>');
  process.exit(1);
}

const root = fs.mkdtempSync(path.join(os.tmpdir(), 'cathedral-refs-'));
const home = path.join(root, 'home');
const workspace = path.join(root, 'workspace');
const outside = path.join(root, 'outside');
const acpBin = path.join(root, 'bin');
const acpLog = path.join(root, 'acp.log');
fs.mkdirSync(home, { recursive: true });
fs.mkdirSync(workspace, { recursive: true });
fs.mkdirSync(outside, { recursive: true });
fs.mkdirSync(acpBin, { recursive: true });
fs.writeFileSync(acpLog, '');
fs.copyFileSync(new URL('./mock-agy.mjs', import.meta.url), path.join(acpBin, 'agy'));
fs.chmodSync(path.join(acpBin, 'agy'), 0o755);

const OUTSIDE_SECRET = 'OUTSIDE-SECRET-MUST-NOT-LEAK';
fs.writeFileSync(path.join(outside, 'secret.txt'), OUTSIDE_SECRET + '\n');

/* ---------- workspace fixtures ---------- */

function write(rel, content) {
  const full = path.join(workspace, rel);
  fs.mkdirSync(path.dirname(full), { recursive: true });
  fs.writeFileSync(full, content);
}

write('src/a.ts', 'FILE-A-LINE\nsecond line\n');
write('src/lib/b.ts', 'export const B = "FILE-B-LINE";\n');
write('src/bin.dat', Buffer.from([0x00, 0x01, 0x02, 0x00, 0x03]));
write('README.md', '# Fixture\n');

// Delivery proof: larger than the 16 000-byte chat cap, with a tail marker.
const BIG_HEAD = 'BIG-REF-HEAD\n';
const BIG_TAIL = '\nBIG-REF-TAIL';
const BIG_BODY = BIG_HEAD + 'x'.repeat(24000) + BIG_TAIL;
write('big.txt', BIG_BODY + '\n');

// A file beyond the 1 MiB read cap.
write('huge.txt', 'HUGE-HEAD\n' + 'y'.repeat(1100000));

// The bounded walk fixtures.
write('scan/keep.txt', 'SCAN-KEEP\n');
write('scan/skip.log', 'SCAN-SKIP\n');
write('scan/node_modules/pkg/index.js', 'SCAN-NODE-MODULES\n');
write('scan/bin.dat', Buffer.from([0x00, 0x00, 0x00]));
write('scan/sub/deep.txt', 'SCAN-DEEP\n');
fs.symlinkSync(path.join(outside, 'secret.txt'), path.join(workspace, 'scan/link.txt'));
fs.symlinkSync(path.join(outside, 'secret.txt'), path.join(workspace, 'escape.txt'));
fs.symlinkSync(outside, path.join(workspace, 'escape-dir'));

for (let i = 1; i <= 30; i += 1) {
  write(`many/f${String(i).padStart(2, '0')}.txt`, `MANY-${i}\n`);
}
for (let i = 1; i <= 4; i += 1) {
  write(`huge-cap/h${i}.txt`, `HUGE-CAP-${i}\n` + 'z'.repeat(61400));
}
write('deep/d1/d2/d3/d4/INSIDE.txt', 'DEPTH-INSIDE\n');
write('deep/d1/d2/d3/d4/d5/OUTSIDE.txt', 'DEPTH-OUTSIDE\n');

fs.writeFileSync(path.join(workspace, '.gitignore'), 'ignored.txt\nscan/skip.log\n');
write('ignored.txt', 'GITIGNORED-FILE\n');
execFileSync('git', ['init', '-q', workspace]);

/* ---------- mock OpenAI-compatible provider ---------- */

const openaiPayloads = [];
const mockOpenAI = http.createServer((req, res) => {
  if (req.method === 'GET' && req.url === '/v1/models') {
    res.writeHead(200, { 'Content-Type': 'application/json' });
    res.end(
      JSON.stringify({
        data: [{ id: 'text-capable', limit: { context: 400000, output: 1000 }, modalities: { input: ['text'] } }],
      }),
    );
    return;
  }
  if (req.method === 'POST' && req.url === '/v1/chat/completions') {
    let raw = '';
    req.on('data', (chunk) => (raw += chunk));
    req.on('end', () => {
      openaiPayloads.push(JSON.parse(raw));
      res.writeHead(200, { 'Content-Type': 'text/event-stream' });
      res.write('data: ' + JSON.stringify({ choices: [{ delta: { content: 'MOCK-ASSISTANT-REPLY' } }] }) + '\n\n');
      res.write(
        'data: ' +
          JSON.stringify({ choices: [{ delta: {}, finish_reason: 'stop' }], usage: { prompt_tokens: 10, completion_tokens: 2 } }) +
          '\n\n',
      );
      res.end('data: [DONE]\n\n');
    });
    return;
  }
  res.writeHead(404).end();
});

function fail(message, extra) {
  console.error('REFERENCES FAIL:', message, extra === undefined ? '' : JSON.stringify(extra));
  process.exit(1);
}

const openaiPort = await new Promise((resolve) => {
  mockOpenAI.listen(0, '127.0.0.1', () => resolve(mockOpenAI.address().port));
});

const baseEnv = {
  ...process.env,
  PATH: acpBin + ':' + (process.env.PATH || ''),
  MOCK_ACP_LOG: acpLog,
  OPENCODE_GO_BASE_URL: `http://127.0.0.1:${openaiPort}/v1`,
  OPENCODE_GO_API_KEY: 'test-key',
  HOME: home,
  CATHEDRAL_PORT: '0',
  CATHEDRAL_STATIC_DIR: path.resolve('packages/ui/dist'),
  CATHEDRAL_WORKSPACE: workspace,
  CATHEDRAL_PROJECT_INSTRUCTIONS: '0',
};

const daemons = [];

function startDaemon() {
  const child = spawn(bin, [], {
    env: { ...baseEnv, CATHEDRAL_DB: path.join(root, `refs-${daemons.length + 1}.db`) },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  daemons.push(child);
  return new Promise((resolve, reject) => {
    let buf = '';
    const timer = setTimeout(() => reject(new Error('daemon start timeout: ' + buf)), 15000);
    const capture = (chunk) => {
      buf += chunk.toString();
      const match = buf.match(/^CATHEDRAL_LISTEN=(http:\/\/[^\s]+)/m);
      if (match) {
        clearTimeout(timer);
        resolve({ host: match[1], child });
      }
    };
    child.stdout.on('data', capture);
    child.stderr.on('data', capture);
  });
}

function clientFor(host) {
  const j = async (url, init) => {
    const res = await fetch(host + url, init);
    const type = res.headers.get('content-type') || '';
    const body = type.includes('application/json') ? await res.json().catch(() => ({})) : await res.text();
    return { status: res.status, type, body };
  };
  const post = (url, payload) =>
    j(url, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(payload) });
  const patch = (url, payload) =>
    j(url, { method: 'PATCH', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(payload) });
  return { j, post, patch };
}

function cleanup() {
  for (const child of daemons) child.kill('SIGTERM');
  mockOpenAI.close();
  fs.rmSync(root, { recursive: true, force: true });
}

function userMessage(payload) {
  const messages = payload.messages || [];
  const user = [...messages].reverse().find((message) => message.role === 'user');
  if (typeof user?.content === 'string') return user.content;
  if (Array.isArray(user?.content)) {
    return user.content.map((part) => part.text || '').join('\n');
  }
  return '';
}

/** Sends one turn and returns the newest OpenAI user message text. */
async function sendTurn(post, sessionId, content, references) {
  const turn = await post('/api/sessions/' + sessionId + '/messages', {
    content,
    ...(references ? { references } : {}),
  });
  if (turn.status !== 201) fail('turn failed', turn);
  return { text: userMessage(openaiPayloads.at(-1)), turn };
}

function referenceOf(node, kind, target) {
  const refs = node?.context?.references || [];
  return refs.find((ref) => ref.reference_kind === kind && ref.target === target);
}

try {
  const { host } = await startDaemon();
  const { j, post, patch } = clientFor(host);
  const acpPrompts = () =>
    fs
      .readFileSync(acpLog, 'utf8')
      .split('\n')
      .filter(Boolean)
      .map((line) => JSON.parse(line));

  await j('/api/models?refresh=1');

  const created = await post('/api/sessions', { title: 'References', workspace });
  if (created.status !== 201) fail('session creation failed', created);
  const sessionId = created.body.id;
  await patch('/api/sessions/' + sessionId, { provider: 'opencode-go', model: 'text-capable' });

  /* ---------- workspace boundary: symlinks may not escape ---------- */

  const escapedFile = await j('/api/workspace/file?path=escape.txt');
  if (escapedFile.status !== 400) fail('a symlinked file escaping the workspace was served', escapedFile);
  if (JSON.stringify(escapedFile.body).includes(OUTSIDE_SECRET)) fail('the outside secret leaked', escapedFile.body);
  const escapedDir = await j('/api/workspace/tree?path=escape-dir');
  if (escapedDir.status !== 400) fail('a symlinked directory escaping the workspace was listed', escapedDir);
  const traversal = await j('/api/workspace/file?path=' + encodeURIComponent('../outside/secret.txt'));
  if (traversal.status !== 400) fail('a .. traversal was served', traversal);

  /* ---------- @file: content, binary, symlink, truncation ---------- */

  const fileTurn = await sendTurn(post, sessionId, 'look at the file', [
    { kind: 'file', target: 'src/a.ts' },
    { kind: 'file', target: 'src/a.ts' },
  ]);
  if (!fileTurn.text.includes('<attached_context>')) fail('no attached_context wrapper', fileTurn.text.slice(0, 300));
  if (!fileTurn.text.includes('<file path="src/a.ts"')) fail('no <file> block', fileTurn.text.slice(0, 300));
  if (!fileTurn.text.includes('FILE-A-LINE')) fail('the file body did not reach the provider', fileTurn.text.length);
  if ((fileTurn.text.match(/<file path="src\/a.ts"/g) || []).length !== 1) {
    fail('a duplicated reference was injected twice', fileTurn.text.length);
  }

  let history = await j('/api/sessions/' + sessionId + '/messages');
  let userNode = (history.body.messages || []).find((message) => message.author === 'user');
  const fileSnapshot = referenceOf(userNode, 'file', 'src/a.ts');
  if (!fileSnapshot) fail('the file reference was not snapshotted', userNode?.context);
  if (fileSnapshot.status !== 'ok') fail('a readable file must be ok', fileSnapshot);
  if (!(fileSnapshot.bytes > 0)) fail('the snapshot has no byte count', fileSnapshot);
  if (JSON.stringify(userNode.context).includes('OUTSIDE-SECRET')) fail('a secret leaked into the snapshot', userNode.context);

  const binaryTurn = await sendTurn(post, sessionId, 'binary file', [{ kind: 'file', target: 'src/bin.dat' }]);
  if (binaryTurn.text.includes('\u0000')) fail('binary bytes reached the provider', binaryTurn.text.length);
  if (!binaryTurn.text.includes('status="binary"')) fail('a binary file was not marked', binaryTurn.text.slice(0, 300));

  const escapedTurn = await sendTurn(post, sessionId, 'escaped file', [{ kind: 'file', target: 'escape.txt' }]);
  if (escapedTurn.text.includes(OUTSIDE_SECRET)) fail('a symlinked file leaked its target', escapedTurn.text.length);
  if (!escapedTurn.text.includes('<file path="escape.txt" status="missing"/>')) {
    fail('an escaping symlink was not reported missing', escapedTurn.text.slice(0, 300));
  }

  const traversalTurn = await sendTurn(post, sessionId, 'traversal file', [
    { kind: 'file', target: '../outside/secret.txt' },
  ]);
  if (traversalTurn.text.includes(OUTSIDE_SECRET)) fail('a traversal leaked its target', traversalTurn.text.length);

  const bigTurn = await sendTurn(post, sessionId, 'big file', [{ kind: 'file', target: 'big.txt' }]);
  if (!bigTurn.text.includes('BIG-REF-HEAD') || !bigTurn.text.includes('BIG-REF-TAIL')) {
    fail('the 16 000-byte chat cap truncated a reference', bigTurn.text.length);
  }
  if (bigTurn.text.includes('...[truncated]')) fail('a reference was passed through truncateForModel', bigTurn.text.length);

  const hugeTurn = await sendTurn(post, sessionId, 'huge file', [{ kind: 'file', target: 'huge.txt' }]);
  if (!hugeTurn.text.includes('HUGE-HEAD')) fail('the 1 MiB read did not even start', hugeTurn.text.length);
  if (!hugeTurn.text.includes('файл усечён')) fail('a >1 MiB file was cut silently', hugeTurn.text.length);
  history = await j('/api/sessions/' + sessionId + '/messages');
  const hugeNode = (history.body.messages || []).filter((message) => message.author === 'user').at(-1);
  const hugeSnapshot = referenceOf(hugeNode, 'file', 'huge.txt');
  if (hugeSnapshot?.status !== 'truncated') fail('a cut file must be marked truncated', hugeSnapshot);

  /* ---------- @dir: bounds, ignore rules, binary and symlink skips ---------- */

  const scanTurn = await sendTurn(post, sessionId, 'scan the folder', [{ kind: 'dir', target: 'scan' }]);
  if (!scanTurn.text.includes('<dir path="scan"')) fail('no <dir> block', scanTurn.text.slice(0, 300));
  if (!scanTurn.text.includes('SCAN-KEEP')) fail('an included file is missing', scanTurn.text.slice(0, 400));
  if (!scanTurn.text.includes('SCAN-DEEP')) fail('a nested file is missing', scanTurn.text.slice(0, 400));
  if (scanTurn.text.includes('SCAN-SKIP')) fail('.gitignore was not honoured', scanTurn.text.slice(0, 400));
  if (scanTurn.text.includes('SCAN-NODE-MODULES')) fail('Workspace.ignore_dirs was not honoured', scanTurn.text.length);
  if (scanTurn.text.includes('.git/')) fail('the .git folder was walked', scanTurn.text.length);
  if (scanTurn.text.includes(OUTSIDE_SECRET)) fail('a symlinked file leaked inside a directory', scanTurn.text.length);
  if (!scanTurn.text.includes('бинарных файлов пропущено: 1')) {
    fail('the binary skip was not reported', scanTurn.text.slice(-400));
  }
  if (!scanTurn.text.includes('симлинков пропущено: 1')) {
    fail('the symlink skip was not reported', scanTurn.text.slice(-400));
  }
  if (!scanTurn.text.includes('игнорируемых путей пропущено')) {
    fail('the ignore count was not reported', scanTurn.text.slice(-400));
  }

  const manyTurn = await sendTurn(post, sessionId, 'many files', [{ kind: 'dir', target: 'many' }]);
  if (!manyTurn.text.includes('files="25"')) fail('the 25-file cap was not enforced', manyTurn.text.slice(0, 200));
  if (!manyTurn.text.includes('пропущено файлов (лимиты dir)')) {
    fail('the omitted file count is not explicit', manyTurn.text.slice(-400));
  }

  const hugeCapTurn = await sendTurn(post, sessionId, 'total cap', [{ kind: 'dir', target: 'huge-cap' }]);
  if (!hugeCapTurn.text.includes('files="3"')) {
    fail('the 200 KiB total cap was not enforced', hugeCapTurn.text.slice(0, 200));
  }
  if (!hugeCapTurn.text.includes('пропущено файлов (лимиты dir): 1')) {
    fail('the total-cap omission is not explicit', hugeCapTurn.text.slice(-400));
  }
  if (hugeCapTurn.text.includes('HUGE-CAP-4')) fail('the fourth file exceeded the total budget', hugeCapTurn.text.length);

  const deepTurn = await sendTurn(post, sessionId, 'depth cap', [{ kind: 'dir', target: 'deep' }]);
  if (!deepTurn.text.includes('DEPTH-INSIDE')) fail('a file within four levels is missing', deepTurn.text.slice(0, 400));
  if (deepTurn.text.includes('DEPTH-OUTSIDE')) fail('the walk went deeper than four levels', deepTurn.text.length);

  history = await j('/api/sessions/' + sessionId + '/messages');
  const dirNode = (history.body.messages || []).filter((message) => message.author === 'user').find((message) =>
    (message.context?.references || []).some((ref) => ref.reference_kind === 'dir' && ref.target === 'scan'),
  );
  const dirSnapshot = referenceOf(dirNode, 'dir', 'scan');
  if (dirSnapshot?.status !== 'truncated') fail('a bounded walk with skips must be truncated', dirSnapshot);

  /* ---------- @session: extraction and access control ---------- */

  const other = await post('/api/sessions', { title: 'Origin chat', workspace });
  if (other.status !== 201) fail('origin session creation failed', other);
  const originId = other.body.id;
  await patch('/api/sessions/' + originId, { provider: 'opencode-go', model: 'text-capable' });
  const originFirst = await sendTurn(post, originId, 'ORIGIN-FIRST-REQUEST');
  if (!originFirst.text.includes('ORIGIN-FIRST-REQUEST')) fail('the origin turn did not run', originFirst.text);
  const originLatest = await sendTurn(post, originId, 'ORIGIN-LATEST-USER');
  if (!originLatest.text.includes('ORIGIN-LATEST-USER')) fail('the origin second turn did not run', originLatest.text);

  const sessionTurn = await sendTurn(post, sessionId, 'continue the other chat', [
    { kind: 'session', target: originId },
  ]);
  if (!sessionTurn.text.includes('<session id="' + originId + '"')) {
    fail('no <session> block', sessionTurn.text.slice(0, 300));
  }
  if (!sessionTurn.text.includes('title="Origin chat"')) fail('the session title is missing', sessionTurn.text.slice(0, 300));
  if (!sessionTurn.text.includes('messages="4"')) fail('the lazy session message count is missing', sessionTurn.text.slice(0, 400));
  if (!sessionTurn.text.includes('read_session')) fail('the lazy session block must point to read_session', sessionTurn.text.slice(0, 400));
  if (sessionTurn.text.includes('ORIGIN-FIRST-REQUEST')) fail('lazy session reference should not inline full transcript', sessionTurn.text.slice(0, 600));

  const readSess = await post('/api/tools/run', {
    session_id: sessionId,
    tool: 'read_session',
    args: { session_id: originId, offset: '0', limit: '10' },
  });
  if (readSess.status !== 200 || !String(readSess.body?.output || '').includes('ORIGIN-FIRST-REQUEST') || !String(readSess.body?.output || '').includes('ORIGIN-LATEST-USER')) {
    fail('read_session tool did not return origin chat messages', readSess);
  }

  history = await j('/api/sessions/' + sessionId + '/messages');
  const sessionNode = (history.body.messages || []).filter((message) => message.author === 'user').at(-1);
  const sessionSnapshot = referenceOf(sessionNode, 'session', originId);
  if (sessionSnapshot?.status !== 'ok') fail('an accessible session must resolve', sessionSnapshot);

  const foreign = await post('/api/sessions', { title: 'FOREIGN-PRIVATE-TITLE', workspace: outside });
  if (foreign.status !== 201) fail('foreign session creation failed', foreign);
  const foreignId = foreign.body.id;
  const foreignTurn = await sendTurn(post, sessionId, 'reach the foreign chat', [
    { kind: 'session', target: foreignId },
  ]);
  if (foreignTurn.text.includes('FOREIGN-PRIVATE-TITLE')) fail('an inaccessible session leaked its title', foreignTurn.text.length);
  if (!foreignTurn.text.includes('<session id="' + foreignId + '" status="missing"/>')) {
    fail('an inaccessible session was not reported missing', foreignTurn.text.slice(0, 400));
  }
  const missingSession = await sendTurn(post, sessionId, 'no such chat', [
    { kind: 'session', target: 'ses_does_not_exist' },
  ]);
  if (!missingSession.text.includes('status="missing"')) fail('a missing session was not reported', missingSession.text.slice(0, 300));

  /* ---------- preflight endpoint ---------- */

  const preflight = await post('/api/sessions/' + sessionId + '/references', {
    references: [
      { kind: 'file', target: 'src/a.ts' },
      { kind: 'file', target: 'nope.txt' },
      { kind: 'dir', target: 'scan' },
      { kind: 'session', target: originId },
      { kind: 'session', target: foreignId },
    ],
  });
  if (preflight.status !== 200) fail('the references preflight failed', preflight);
  const byTarget = Object.fromEntries((preflight.body.references || []).map((ref) => [ref.target, ref]));
  if (byTarget['src/a.ts']?.status !== 'ok') fail('preflight missed a readable file', byTarget);
  if (byTarget['nope.txt']?.status !== 'missing') fail('preflight missed a missing file', byTarget);
  if (byTarget.scan?.reference_kind !== 'dir') fail('preflight missed the directory', byTarget);
  if (byTarget[originId]?.status !== 'ok') fail('preflight missed the accessible session', byTarget);
  if (byTarget[foreignId]?.status !== 'missing') fail('preflight exposed an inaccessible session', byTarget);
  const badKind = await post('/api/sessions/' + sessionId + '/references', {
    references: [{ kind: 'model', target: 'x' }],
  });
  if (badKind.status !== 400) fail('an unknown reference kind must be rejected', badKind);

  /* ---------- snapshot survives a fork and reaches ACP ---------- */

  const fork = await post('/api/sessions/' + sessionId + '/fork', { message_id: userNode.id });
  if (fork.status !== 201) fail('fork failed', fork);
  const forkedUser = (fork.body.messages || []).find((message) => message.author === 'user');
  const forkedSnapshot = referenceOf(forkedUser, 'file', 'src/a.ts');
  if (!forkedSnapshot || forkedSnapshot.content !== fileSnapshot.content) {
    fail('the fork lost the reference snapshot', forkedUser?.context);
  }

  await patch('/api/sessions/' + sessionId, { provider: 'agy-acp', model: 'test-model' });
  const acpTurn = await post('/api/sessions/' + sessionId + '/messages', {
    content: 'acp references turn',
    references: [
      { kind: 'file', target: 'src/a.ts' },
      { kind: 'session', target: originId },
    ],
  });
  if (acpTurn.status !== 201) fail('ACP turn with references failed', acpTurn);
  const acpPrompt = acpPrompts().find((entry) => entry.prompt.includes('acp references turn'));
  if (!acpPrompt) fail('the ACP prompt was not recorded', acpPrompts().length);
  const joined = (acpPrompt.blocks || [])
    .filter((block) => block.type === 'text')
    .map((block) => block.text)
    .join('\n');
  if (!joined.includes('<attached_context>')) fail('the ACP prompt has no attached context', joined.slice(0, 400));
  // ACP file references travel as `@path` lines plus a baseline
  // resource_link block — the body is NOT inlined into the prompt.
  if (!joined.includes('@src/a.ts')) fail('the ACP prompt lost the file reference path', joined.slice(0, 400));
  if (joined.includes('FILE-A-LINE')) fail('the ACP prompt inlined the file body instead of linking it', joined.length);
  const fileLink = (acpPrompt.blocks || []).find((block) => block.type === 'resource_link' && block.name === 'a.ts');
  if (!fileLink || !String(fileLink.uri || '').endsWith('/src/a.ts')) {
    fail('the ACP prompt lost the file resource_link', acpPrompt.blocks);
  }
  if (!joined.includes('<session id="' + originId + '"')) fail('the ACP prompt lost the session reference', joined.slice(0, 400));

  /* ---------- a plain turn stays byte-identical ---------- */

  await patch('/api/sessions/' + sessionId, { provider: 'opencode-go', model: 'text-capable' });
  const plain = await sendTurn(post, sessionId, 'plain turn without refs');
  if (plain.text.includes('<attached_context>')) fail('a plain turn grew an attached context', plain.text.slice(0, 300));
  const afterPlain = await j('/api/sessions/' + sessionId + '/messages');
  const plainNode = (afterPlain.body.messages || []).filter((message) => message.author === 'user').at(-1);
  if (plainNode.context) fail('a turn without references must not serialize a context', plainNode.context);

  cleanup();
  console.log('references: ok');
} catch (error) {
  cleanup();
  fail(error?.stack || String(error));
}
