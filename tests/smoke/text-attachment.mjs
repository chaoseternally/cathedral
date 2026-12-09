import http from 'node:http';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { spawn } from 'node:child_process';

const bin = process.argv[2] ? path.resolve(process.argv[2]) : '';
if (!bin) {
  console.error('usage: node text-attachment.mjs <flick-main>');
  process.exit(1);
}

const root = fs.mkdtempSync(path.join(os.tmpdir(), 'cathedral-text-attachment-'));
const home = path.join(root, 'home');
const workspace = path.join(root, 'workspace');
const acpBin = path.join(root, 'bin');
fs.mkdirSync(home, { recursive: true });
fs.mkdirSync(workspace, { recursive: true });
fs.mkdirSync(acpBin, { recursive: true });
const acpLog = path.join(root, 'acp.log');
fs.writeFileSync(acpLog, '');
const mockAcp = new URL('./mock-agy.mjs', import.meta.url);
for (const name of ['agy']) {
  const target = path.join(acpBin, name);
  fs.copyFileSync(mockAcp, target);
  fs.chmodSync(target, 0o755);
}

/** A paste large enough that the 16 000-byte chat truncation would be visible. */
const LONG_TEXT = [
  'FIRST-PASTE-LINE',
  ...Array.from({ length: 900 }, (_, i) => `row ${i + 1}: ${'payload '.repeat(6)}`),
  'LAST-PASTE-LINE',
].join('\n');
const LONG_BYTES = Buffer.byteLength(LONG_TEXT, 'utf8');

const openaiPayloads = [];
const mockOpenAI = http.createServer((req, res) => {
  if (req.method === 'GET' && req.url === '/v1/models') {
    res.writeHead(200, { 'Content-Type': 'application/json' });
    res.end(
      JSON.stringify({
        data: [
          { id: 'text-capable', limit: { context: 200000, output: 1000 }, modalities: { input: ['text'] } },
        ],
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
      res.write('data: ' + JSON.stringify({ choices: [{ delta: { content: 'text ok' } }] }) + '\n\n');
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
  console.error('TEXT ATTACHMENT FAIL:', message, extra === undefined ? '' : JSON.stringify(extra));
  process.exit(1);
}

const openaiPort = await new Promise((resolve) => {
  mockOpenAI.listen(0, '127.0.0.1', () => resolve(mockOpenAI.address().port));
});

/** Env every daemon of this scenario shares; each start only varies the rest. */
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

/** Starts one daemon with its own database and waits for its listen address. */
function startDaemon(extraEnv) {
  const child = spawn(bin, [], {
    env: { ...baseEnv, CATHEDRAL_DB: path.join(root, `text-${daemons.length + 1}.db`), ...extraEnv },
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

/**
 * The daemon's own forecast (auto-compaction and the fake provider) must measure
 * a text attachment in bytes. The vision tile rule would report ~1000 tokens for
 * every text attachment, because text carries no width or height.
 */
async function verifyTokenEstimate() {
  const { host } = await startDaemon({ CATHEDRAL_FAKE_LLM: '1' });
  const { j, post, patch } = clientFor(host);
  const created = await post('/api/sessions', { title: 'Token estimate' });
  if (created.status !== 201) fail('token-estimate session failed', created);
  const sessionId = created.body.id;
  const configured = await patch('/api/sessions/' + sessionId, { provider: 'fake', model: 'fake-default' });
  if (configured.status !== 200) fail('fake model selection failed', configured);

  const bytes = 400_000;
  const uploaded = await post('/api/sessions/' + sessionId + '/attachments', {
    kind: 'text',
    name: 'big.txt',
    content: 'x'.repeat(bytes),
  });
  if (uploaded.status !== 201) fail('large text upload failed', uploaded);
  const turn = await post('/api/sessions/' + sessionId + '/messages', {
    content: 'estimate me',
    attachment_ids: [uploaded.body.id],
  });
  if (turn.status !== 201) fail('fake turn with a text attachment failed', turn);

  const ctx = await j('/api/sessions/' + sessionId + '/context');
  const expected = Math.floor(bytes / 4) + 1;
  const measured = ctx.body.measured_input_tokens || 0;
  if (measured < expected * 0.9) {
    fail('the daemon forecast did not measure the text attachment in bytes', { measured, expected });
  }
}

try {
  const { host } = await startDaemon({ CATHEDRAL_FAKE_LLM: '0' });
  const { j, post, patch } = clientFor(host);
  const acpPrompts = () =>
    fs
      .readFileSync(acpLog, 'utf8')
      .split('\n')
      .filter(Boolean)
      .map((line) => JSON.parse(line));

  await j('/api/models?refresh=1');
  const created = await post('/api/sessions', { title: 'Text attachments' });
  if (created.status !== 201) fail('session creation failed', created);
  const sessionId = created.body.id;
  await patch('/api/sessions/' + sessionId, { provider: 'opencode-go', model: 'text-capable' });

  /* ---------- upload, serve and guards ---------- */

  const uploaded = await post('/api/sessions/' + sessionId + '/attachments', {
    kind: 'text',
    name: 'pasted-1.txt',
    content: LONG_TEXT,
  });
  if (uploaded.status !== 201) fail('text upload failed', uploaded);
  const attachment = uploaded.body;
  if (attachment.attachment_kind !== 'text') fail('kind is not text', attachment);
  if (attachment.mime !== 'text/plain') fail('text attachment MIME must be text/plain', attachment);
  if (attachment.size !== LONG_BYTES) fail('stored size is not the UTF-8 byte length', attachment);
  if (attachment.line_count !== LONG_TEXT.split('\n').length) fail('line count is wrong', attachment);
  if (attachment.width !== 0 || attachment.height !== 0) fail('text attachments have no dimensions', attachment);
  if (attachment.has_thumbnail) fail('text attachments never get a thumbnail', attachment);
  const stored = path.join(home, '.cathedral', 'attachments', sessionId, attachment.id + '.txt');
  if (!fs.existsSync(stored)) fail('text bytes are not under the global home', stored);
  if (fs.readFileSync(stored, 'utf8') !== LONG_TEXT) fail('stored text was normalized or truncated');

  const served = await j('/api/sessions/' + sessionId + '/attachments/' + attachment.id + '/text');
  if (served.status !== 200 || !/^text\/plain/.test(served.type) || served.body !== LONG_TEXT) {
    fail('text body was not served verbatim', { status: served.status, type: served.type });
  }
  const original = await j('/api/sessions/' + sessionId + '/attachments/' + attachment.id);
  if (original.status !== 200 || original.body !== LONG_TEXT) fail('original text URL is not readable', original);

  const crlf = 'line one\r\nline two\r\n';
  const crlfUpload = await post('/api/sessions/' + sessionId + '/attachments', {
    kind: 'text',
    name: 'pasted-2.txt',
    content: crlf,
  });
  const crlfServed = await j('/api/sessions/' + sessionId + '/attachments/' + crlfUpload.body.id + '/text');
  if (crlfServed.body !== crlf) fail('CRLF line endings were normalized', crlfServed.body);

  // A paste of only whitespace/newlines is still content: presence is decided by
  // the JSON field, so the empty-body check belongs to the FFI boundary.
  const blank = '\n'.repeat(400) + '   ';
  const blankUpload = await post('/api/sessions/' + sessionId + '/attachments', {
    kind: 'text',
    name: 'pasted-blank.txt',
    content: blank,
  });
  if (blankUpload.status !== 201) fail('a whitespace-only paste was rejected as empty', blankUpload);
  if (blankUpload.body.size !== Buffer.byteLength(blank, 'utf8')) fail('blank paste size is wrong', blankUpload.body);
  const blankServed = await j('/api/sessions/' + sessionId + '/attachments/' + blankUpload.body.id + '/text');
  if (blankServed.body !== blank) fail('blank paste was trimmed', JSON.stringify(blankServed.body));

  // The same body may arrive base64-encoded; the stored bytes must match.
  const encoded = await post('/api/sessions/' + sessionId + '/attachments', {
    kind: 'text',
    name: 'pasted-encoded.txt',
    data_url: 'data:text/plain;base64,' + Buffer.from(crlf, 'utf8').toString('base64'),
  });
  if (encoded.status !== 201) fail('data_url text upload failed', encoded);
  const encodedServed = await j('/api/sessions/' + sessionId + '/attachments/' + encoded.body.id + '/text');
  if (encodedServed.body !== crlf) fail('data_url text body did not round-trip', encodedServed.body);

  const emptyBody = await post('/api/sessions/' + sessionId + '/attachments', {
    kind: 'text',
    name: 'pasted-empty.txt',
    content: '',
  });
  if (emptyBody.status !== 400) fail('an explicit empty body was accepted', emptyBody);

  const nul = await post('/api/sessions/' + sessionId + '/attachments', {
    kind: 'text',
    name: 'bad.txt',
    content: 'before\u0000after',
  });
  if (nul.status !== 400 || !/NUL|двоичные|binary/.test(nul.body.error || '')) fail('NUL bytes were accepted', nul);

  const oversized = await post('/api/sessions/' + sessionId + '/attachments', {
    kind: 'text',
    name: 'big.txt',
    content: 'x'.repeat(2 * 1024 * 1024 + 1),
  });
  if (oversized.status !== 400 || !/2 MiB/.test(oversized.body.error || '')) {
    fail('the 2 MiB text cap was not enforced', oversized);
  }

  const wrongMime = await post('/api/sessions/' + sessionId + '/attachments', {
    kind: 'text',
    name: 'x.bin',
    mime: 'application/pdf',
    content: 'text',
  });
  if (wrongMime.status !== 400) fail('non text/plain text attachment was accepted', wrongMime);

  const other = await post('/api/sessions', { title: 'Other' });
  const cross = await j('/api/sessions/' + other.body.id + '/attachments/' + attachment.id + '/text');
  if (cross.status !== 404) fail('cross-session text access was allowed', cross);

  /* ---------- OpenAI-compatible serialization ---------- */

  const turn = await post('/api/sessions/' + sessionId + '/messages', {
    content: 'look at this paste',
    attachment_ids: [attachment.id],
  });
  if (turn.status !== 201) fail('turn with a text attachment failed', turn);
  const sent = openaiPayloads[0];
  const userMessage = (sent?.messages || []).find((message) => message.role === 'user');
  const userText = typeof userMessage?.content === 'string' ? userMessage.content : '';
  if (!userText.startsWith('look at this paste')) fail('user text is missing from the turn', userMessage);
  if (!userText.includes(`<attachment name="pasted-1.txt" mime="text/plain" size="${LONG_BYTES}"`)) {
    fail('text attachment block header is missing', userText.slice(0, 300));
  }
  if (!userText.includes('FIRST-PASTE-LINE') || !userText.includes('LAST-PASTE-LINE')) {
    fail('text attachment was truncated by the chat limit', { length: userText.length });
  }
  if (JSON.stringify(userMessage).includes('image_url')) fail('text attachment became a vision part', userMessage);

  // A retry sends the already-uploaded id again: the turn must reuse it, not
  // duplicate or reject it.
  const retry = await post('/api/sessions/' + sessionId + '/messages', {
    content: 'retry the same paste',
    attachment_ids: [attachment.id, attachment.id],
  });
  if (retry.status !== 201) fail('retry with an uploaded text attachment failed', retry);
  const retryAttachments = retry.body.user_message?.attachments || [];
  if (retryAttachments.length !== 1 || retryAttachments[0].id !== attachment.id) {
    fail('retry duplicated or dropped the text attachment', retryAttachments);
  }

  // The same text-only model still rejects vision parts: text attachments are
  // never gated by `supports_images === false`.
  const png = Buffer.from(
    'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAFgwJ/lK3V0wAAAABJRU5ErkJggg==',
    'base64',
  );
  const image = await post('/api/sessions/' + sessionId + '/attachments', {
    name: 'pixel.png',
    mime: 'image/png',
    data_url: 'data:image/png;base64,' + png.toString('base64'),
    width: 1,
    height: 1,
  });
  if (image.status !== 201) fail('image upload for the vision guard failed', image);
  const blockedImage = await post('/api/sessions/' + sessionId + '/messages', {
    content: 'image please',
    attachment_ids: [image.body.id],
  });
  if (blockedImage.status !== 400) fail('a text-only model accepted an image', blockedImage);

  /* ---------- ACP serialization ---------- */

  await patch('/api/sessions/' + sessionId, { provider: 'agy-acp', model: 'test-model' });
  const acpTurn = await post('/api/sessions/' + sessionId + '/messages', {
    content: 'acp with paste',
    attachment_ids: [crlfUpload.body.id],
  });
  if (acpTurn.status !== 201) fail('ACP turn with a text attachment failed', acpTurn);
  const acpPrompt = acpPrompts().find((entry) => entry.prompt.includes('acp with paste'));
  if (!acpPrompt) fail('ACP prompt was not recorded', acpPrompts());
  const textBlocks = (acpPrompt.blocks || []).filter((block) => block.type === 'text');
  const blockText = textBlocks.map((block) => block.text).join('\n');
  if (!blockText.includes('acp with paste')) fail('ACP prompt lost the user text', blockText.slice(0, 200));
  if (!blockText.includes('<attachment name="pasted-2.txt" mime="text/plain"')) {
    fail('ACP prompt has no text attachment block', blockText.slice(0, 400));
  }
  if (!blockText.includes('line one\r\nline two')) fail('ACP text attachment lost its line endings', blockText.slice(-200));
  if ((acpPrompt.blocks || []).some((block) => block.type === 'image')) {
    fail('text attachment became an ACP image block', acpPrompt.blocks);
  }

  /* ---------- fork copies the stored text ---------- */

  const history = await j('/api/sessions/' + sessionId + '/messages');
  const attachedUserMessage = (history.body.messages || []).find(
    (message) => message.author === 'user' && (message.attachments || []).length > 0,
  );
  if (!attachedUserMessage) fail('the text attachment is missing from the message history', history.body);
  const fork = await post('/api/sessions/' + sessionId + '/fork', { message_id: attachedUserMessage.id });
  if (fork.status !== 201) fail('fork with a text attachment failed', fork);
  const forkedAttachment = (fork.body.messages[0].attachments || [])[0];
  if (!forkedAttachment || forkedAttachment.id === attachment.id) fail('fork reused the original id', forkedAttachment);
  if (forkedAttachment.attachment_kind !== 'text' || forkedAttachment.line_count !== attachment.line_count) {
    fail('forked attachment lost its text metadata', forkedAttachment);
  }
  const forkedPath = path.join(home, '.cathedral', 'attachments', fork.body.session.id, forkedAttachment.id + '.txt');
  if (!fs.existsSync(forkedPath)) fail('fork did not copy the text file', forkedPath);
  const forkedBody = await j('/api/sessions/' + fork.body.session.id + '/attachments/' + forkedAttachment.id + '/text');
  if (forkedBody.body !== LONG_TEXT) fail('forked text is not independent', forkedBody.body?.length);

  // A fresh ACP session (no watermark, as after a fork) replays the history
  // prefix: text attachments of earlier turns must travel with their messages.
  // Forking the last attached message keeps both the small and the long paste in
  // the inherited chain.
  const lastAttached = (history.body.messages || [])
    .filter((message) => message.author === 'user' && (message.attachments || []).length > 0)
    .pop();
  if (!lastAttached) fail('no attached user message to fork for the re-sync check', history.body);
  const resyncFork = await post('/api/sessions/' + sessionId + '/fork', { message_id: lastAttached.id });
  if (resyncFork.status !== 201) fail('fork for the ACP re-sync failed', resyncFork);
  await patch('/api/sessions/' + resyncFork.body.session.id, { provider: 'agy-acp', model: 'test-model' });
  const resyncTurn = await post('/api/sessions/' + resyncFork.body.session.id + '/messages', {
    content: 'resync after fork',
  });
  if (resyncTurn.status !== 201) fail('ACP turn after fork failed', resyncTurn);
  const resyncPrompt = acpPrompts().find((entry) => entry.prompt.includes('resync after fork'));
  if (!resyncPrompt) fail('the ACP re-sync prompt was not recorded', acpPrompts());
  if (!/Активный контекст Cathedral/.test(resyncPrompt.prompt)) {
    fail('the fork did not open a fresh ACP session with context', resyncPrompt.prompt.slice(0, 300));
  }
  if (!resyncPrompt.prompt.includes('<attachment name="pasted-2.txt"') ||
      !resyncPrompt.prompt.includes('line one\r\nline two')) {
    fail('the history prefix dropped a text attachment of an earlier turn', resyncPrompt.prompt.slice(-400));
  }
  if (!resyncPrompt.prompt.includes('FIRST-PASTE-LINE')) {
    fail('the history prefix dropped the long paste instead of bounding it', resyncPrompt.prompt.slice(-400));
  }
  if (!/…\[вложение усечено: 6000 из \d+ символов\]/.test(resyncPrompt.prompt)) {
    fail('a bounded history attachment must carry an explicit truncation marker', resyncPrompt.prompt.slice(-400));
  }

  /* ---------- removal ---------- */

  const removed = await j('/api/sessions/' + sessionId + '/attachments/' + attachment.id, { method: 'DELETE' });
  if (removed.status !== 200) fail('text attachment delete failed', removed);
  if (fs.existsSync(stored)) fail('deleted text attachment left its bytes behind', stored);

  await verifyTokenEstimate();

  console.log(
    'Text attachments ok: upload metadata (kind, line count), UTF-8/CRLF preserved, whitespace-only accepted, NUL and 2 MiB rejected, session-scoped, OpenAI block untruncated, retry reuses the id, ACP text block, ACP re-sync replays attachments, daemon tokens measured in bytes, fork copies the file, delete cleans up',
  );
  cleanup();
  process.exit(0);
} catch (error) {
  cleanup();
  fail(error.stack || error.message || String(error));
}
