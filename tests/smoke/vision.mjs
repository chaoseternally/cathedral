import http from 'node:http';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { spawn } from 'node:child_process';

const bin = process.argv[2] ? path.resolve(process.argv[2]) : '';
if (!bin) {
  console.error('usage: node vision.mjs <flick-main>');
  process.exit(1);
}

const PNG = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAFgwJ/lK3V0wAAAABJRU5ErkJggg==',
  'base64',
);
const PNG_DATA = 'data:image/png;base64,' + PNG.toString('base64');
const payloads = [];

function fail(message, extra) {
  console.error('VISION FAIL:', message, extra === undefined ? '' : JSON.stringify(extra));
  process.exit(1);
}

const mock = http.createServer((req, res) => {
  if (req.method === 'GET' && req.url === '/v1/models') {
    res.writeHead(200, { 'Content-Type': 'application/json' });
    res.end(JSON.stringify({
      data: [
        { id: 'vision-one', limit: { context: 20000, output: 1000 }, modalities: { input: ['text', 'image'] } },
        { id: 'mime-vision', limit: { context: 20000, output: 1000 }, modalities: { input: ['text', 'image/png', 'image/webp'] } },
        { id: 'attachment-flag', limit: { context: 20000, output: 1000 }, attachment: true, modalities: { input: ['text'] } },
        { id: 'text-only', limit: { context: 20000, output: 1000 }, modalities: { input: ['text'] } },
        { id: 'unknown-vision', limit: { context: 20000, output: 1000 } },
      ],
    }));
    return;
  }
  if (req.method === 'POST' && req.url === '/v1/chat/completions') {
    let body = '';
    req.on('data', (chunk) => (body += chunk));
    req.on('end', () => {
      payloads.push(JSON.parse(body));
      res.writeHead(200, { 'Content-Type': 'text/event-stream' });
      res.write('data: ' + JSON.stringify({ choices: [{ delta: { content: 'vision ok' } }] }) + '\n\n');
      res.write('data: ' + JSON.stringify({ choices: [{ delta: {}, finish_reason: 'stop' }], usage: { prompt_tokens: 10, completion_tokens: 2 } }) + '\n\n');
      res.end('data: [DONE]\n\n');
    });
    return;
  }
  res.writeHead(404).end();
});

const mockPort = await new Promise((resolve) => {
  mock.listen(0, '127.0.0.1', () => resolve(mock.address().port));
});

const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'cathedral-vision-'));
const child = spawn(bin, [], {
  env: {
    ...process.env,
    OPENCODE_GO_BASE_URL: `http://127.0.0.1:${mockPort}/v1`,
    OPENCODE_GO_API_KEY: 'test-key',
    CATHEDRAL_DB: path.join(dir, 'vision.db'),
    CATHEDRAL_PORT: '0',
    CATHEDRAL_FAKE_LLM: '0',
    CATHEDRAL_STATIC_DIR: path.resolve('packages/ui/dist'),
    CATHEDRAL_WORKSPACE: dir,
  },
  stdio: ['ignore', 'pipe', 'pipe'],
});

function cleanup() {
  child.kill('SIGTERM');
  mock.close();
  fs.rmSync(dir, { recursive: true, force: true });
}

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

  const j = async (url, init) => {
    const res = await fetch(host + url, init);
    return { status: res.status, body: await res.json().catch(() => ({})) };
  };
  const post = (url, payload) => j(url, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(payload) });
  const patch = (url, payload) => j(url, { method: 'PATCH', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(payload) });

  const catalog = await j('/api/models?refresh=1');
  const byId = Object.fromEntries((catalog.body.models || []).map((model) => [model.id, model]));
  if (byId['vision-one']?.supports_images !== true) fail('modalities.input=image must map to true', byId['vision-one']);
  if (byId['mime-vision']?.supports_images !== true) fail('image/* modalities must map to true', byId['mime-vision']);
  if (byId['attachment-flag']?.supports_images !== true) fail('models.dev attachment=true must map to true', byId['attachment-flag']);
  if (byId['text-only']?.supports_images !== false) fail('text-only modalities must map to false', byId['text-only']);
  if ('supports_images' in (byId['unknown-vision'] || {})) fail('missing metadata must stay unknown', byId['unknown-vision']);

  const created = await post('/api/sessions', { title: 'Vision' });
  const sessionId = created.body.id;
  await patch('/api/sessions/' + sessionId, { provider: 'opencode-go', model: 'vision-one' });

  const uploaded = await post('/api/sessions/' + sessionId + '/attachments', {
    name: 'pixel.png', mime: 'image/png', data_url: PNG_DATA, width: 1, height: 1,
  });
  if (uploaded.status !== 201) fail('image upload failed', uploaded);

  const first = await post('/api/sessions/' + sessionId + '/messages', {
    content: 'see image', attachment_ids: [uploaded.body.id],
  });
  if (first.status !== 201) fail('vision turn failed', first);
  const firstPayload = payloads[0];
  const userMessage = [...(firstPayload.messages || [])].reverse().find((message) => message.role === 'user');
  const parts = Array.isArray(userMessage?.content) ? userMessage.content : [];
  const imagePart = parts.find((part) => part.type === 'image_url');
  if (!parts.some((part) => part.type === 'text' && part.text === 'see image') ||
      !imagePart?.image_url?.url?.startsWith('data:image/png;base64,')) {
    fail('OpenAI payload has no image_url content part', userMessage);
  }

  const second = await post('/api/sessions/' + sessionId + '/messages', { content: 'follow-up' });
  if (second.status !== 201) fail('follow-up turn failed', second);
  const secondPayload = payloads[1];
  const historyImage = (secondPayload.messages || []).some(
    (message) => Array.isArray(message.content) && message.content.some((part) => part.type === 'image_url'),
  );
  if (!historyImage) fail('image history is missing from the next OpenAI turn', secondPayload.messages);

  await patch('/api/sessions/' + sessionId, { provider: 'opencode-go', model: 'text-only' });
  const blocked = await post('/api/sessions/' + sessionId + '/messages', {
    content: 'should block', attachment_ids: [uploaded.body.id],
  });
  if (blocked.status !== 400 || !/изображения/.test(blocked.body.error || '')) {
    fail('backend accepted images for an explicitly text-only model', blocked);
  }

  console.log('Vision ok: OpenAI metadata (image, image/* MIME, attachment flag, missing) maps three states, image_url parts serialize, image history persists, text-only models reject images');
  cleanup();
  process.exit(0);
} catch (error) {
  cleanup();
  fail(error.stack || error.message || String(error));
}
