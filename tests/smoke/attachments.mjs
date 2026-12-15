import { spawn } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';

const bin = process.argv[2] ? path.resolve(process.argv[2]) : '';
if (!bin) {
  console.error('usage: node attachments.mjs <flick-main>');
  process.exit(1);
}

const root = fs.mkdtempSync(path.join(os.tmpdir(), 'cathedral-attachments-'));
const home = path.join(root, 'home');
const workspace = path.join(root, 'workspace');
const db = path.join(root, 'attachments.db');
fs.mkdirSync(home, { recursive: true });
fs.mkdirSync(workspace, { recursive: true });

const PNG = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAFgwJ/lK3V0wAAAABJRU5ErkJggg==',
  'base64',
);
const PNG_DATA = 'data:image/png;base64,' + PNG.toString('base64');

function start() {
  return new Promise((resolve, reject) => {
    const child = spawn(bin, [], {
      env: {
        ...process.env,
        HOME: home,
        CATHEDRAL_DB: db,
        CATHEDRAL_PORT: '0',
        CATHEDRAL_FAKE_LLM: '1',
        CATHEDRAL_STATIC_DIR: path.resolve('packages/ui/dist'),
        CATHEDRAL_WORKSPACE: workspace,
        SHELL: '/bin/sh',
      },
      stdio: ['ignore', 'pipe', 'pipe'],
    });
    let log = '';
    const timer = setTimeout(() => {
      child.kill('SIGTERM');
      reject(new Error('daemon start timeout: ' + log));
    }, 8000);
    const capture = (chunk) => {
      log += chunk.toString();
      const match = log.match(/^CATHEDRAL_LISTEN=(http:\/\/[^\s]+)/m);
      if (match) {
        clearTimeout(timer);
        resolve({ child, host: match[1] });
      }
    };
    child.stdout.on('data', capture);
    child.stderr.on('data', capture);
    child.on('exit', (code) => {
      if (code !== null) reject(new Error('daemon exited ' + code + ': ' + log));
    });
  });
}

function fail(message, extra) {
  console.error('ATTACHMENTS FAIL:', message, extra === undefined ? '' : JSON.stringify(extra));
  process.exit(1);
}

async function call(host, url, init) {
  const res = await fetch(host + url, init);
  const type = res.headers.get('content-type') || '';
  const body = type.includes('application/json') ? await res.json().catch(() => ({})) : await res.text();
  return { status: res.status, type, body };
}

async function bytes(host, url) {
  const res = await fetch(host + url);
  return { status: res.status, type: res.headers.get('content-type') || '', body: Buffer.from(await res.arrayBuffer()) };
}

async function json(host, url, method, payload) {
  return call(host, url, {
    method,
    headers: payload === undefined ? undefined : { 'Content-Type': 'application/json' },
    body: payload === undefined ? undefined : JSON.stringify(payload),
  });
}

(async () => {
  const server = await start();
  try {
    const created = await json(server.host, '/api/sessions', 'POST', { title: 'Images' });
    const session = created.body;
    await json(server.host, '/api/sessions/' + session.id, 'PATCH', { provider: 'fake', model: 'fake-default' });

    const models = await call(server.host, '/api/models');
    const byId = Object.fromEntries((models.body.models || []).map((model) => [model.id, model]));
    if (byId['fake-default'].supports_images !== true) fail('fake-default should declare vision', byId['fake-default']);
    if (byId['fake-alt'].supports_images !== false) fail('fake-alt should declare no vision', byId['fake-alt']);
    if ('supports_images' in byId['fake-no-window']) fail('unknown vision must stay absent', byId['fake-no-window']);

    const uploaded = await json(server.host, '/api/sessions/' + session.id + '/attachments', 'POST', {
      name: 'pixel.png',
      mime: 'image/png',
      data_url: PNG_DATA,
      thumbnail: PNG_DATA,
      width: 1,
      height: 1,
    });
    if (uploaded.status !== 201) fail('upload failed', uploaded);
    const attachment = uploaded.body;
    if (attachment.size !== PNG.length || attachment.mime !== 'image/png' || !attachment.has_thumbnail) {
      fail('upload metadata is wrong', attachment);
    }
    const stored = path.join(home, '.cathedral', 'attachments', session.id, attachment.id + '.png');
    if (!fs.existsSync(stored)) fail('image bytes are not under the global home', stored);

    const original = await bytes(server.host, '/api/sessions/' + session.id + '/attachments/' + attachment.id);
    if (original.status !== 200 || original.type !== 'image/png' || !original.body.equals(PNG)) {
      fail('original image was not served byte-for-byte', original);
    }
    const thumbnail = await bytes(server.host, '/api/sessions/' + session.id + '/attachments/' + attachment.id + '/thumbnail');
    if (thumbnail.status !== 200 || thumbnail.type !== 'image/png' || !thumbnail.body.equals(PNG)) fail('thumbnail was not served', thumbnail);

    // Binary multipart/form-data POST (what the UI sends, zero base64).
    const form = new FormData();
    form.append('kind', 'image');
    form.append('name', 'multi.png');
    form.append('mime', 'image/png');
    form.append('width', '1');
    form.append('height', '1');
    form.append('file', new Blob([PNG], { type: 'image/png' }), 'multi.png');
    form.append('thumbnail', new Blob([PNG], { type: 'image/png' }), 'thumbnail');
    const multipartRes = await fetch(server.host + '/api/sessions/' + session.id + '/attachments', {
      method: 'POST',
      body: form,
    });
    if (multipartRes.status !== 201) fail('multipart upload failed', { status: multipartRes.status, body: await multipartRes.text() });
    const multiAtt = await multipartRes.json();
    if (multiAtt.size !== PNG.length || multiAtt.mime !== 'image/png' || !multiAtt.has_thumbnail) {
      fail('multipart metadata is wrong', multiAtt);
    }
    const multiOrig = await bytes(server.host, '/api/sessions/' + session.id + '/attachments/' + multiAtt.id);
    if (multiOrig.status !== 200 || !multiOrig.body.equals(PNG)) fail('multipart image mismatch', multiOrig);

    // Raw binary PUT with Content-Type: image/png.
    const rawPut = await call(server.host, '/api/sessions/' + session.id + '/attachments?name=raw.png&width=1&height=1', {
      method: 'PUT',
      headers: { 'Content-Type': 'image/png' },
      body: PNG,
    });
    if (rawPut.status !== 201 || rawPut.body.size !== PNG.length || rawPut.body.has_thumbnail) {
      fail('raw PUT upload failed', rawPut);
    }
    const rawBad = await call(server.host, '/api/sessions/' + session.id + '/attachments?name=bad.png', {
      method: 'POST',
      headers: { 'Content-Type': 'image/png' },
      body: Buffer.from('not a png'),
    });
    if (rawBad.status !== 400) fail('invalid raw image was accepted', rawBad);

    const badMime = await json(server.host, '/api/sessions/' + session.id + '/attachments', 'POST', {
      name: 'x.svg', mime: 'image/svg+xml', data_url: PNG_DATA, width: 1, height: 1,
    });
    if (badMime.status !== 400) fail('unsupported MIME was accepted', badMime);

    const fakeBytes = Buffer.concat([PNG, Buffer.alloc(10 * 1024 * 1024)]);
    const tooLarge = await json(server.host, '/api/sessions/' + session.id + '/attachments', 'POST', {
      name: 'big.png',
      mime: 'image/png',
      data_url: 'data:image/png;base64,' + fakeBytes.toString('base64'),
      width: 1,
      height: 1,
    });
    if (tooLarge.status !== 400 || !/10 MiB/.test(tooLarge.body.error || '')) fail('10 MiB limit not enforced', tooLarge);

    const oversizedBody = await call(server.host, '/api/sessions/' + session.id + '/attachments', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ name: 'huge.png', mime: 'image/png', data_url: 'data:image/png;base64,' + 'A'.repeat(17 * 1024 * 1024), width: 1, height: 1 }),
    });
    if (oversizedBody.status !== 413) fail('16 MiB request limit not enforced', oversizedBody.status);

    const second = await json(server.host, '/api/sessions/' + session.id + '/attachments', 'POST', {
      name: 'second.png', mime: 'image/png', data_url: PNG_DATA, width: 1, height: 1,
    });
    const crossCreated = await json(server.host, '/api/sessions', 'POST', { title: 'Other' });
    const cross = await call(
      server.host,
      '/api/sessions/' + crossCreated.body.id + '/attachments/' + attachment.id,
    );
    if (cross.status !== 404) fail('cross-session attachment access was allowed', cross);

    const removed = await json(
      server.host,
      '/api/sessions/' + session.id + '/attachments/' + second.body.id,
      'DELETE',
    );
    if (removed.status !== 200) fail('delete attachment failed', removed);
    const gone = await call(server.host, '/api/sessions/' + session.id + '/attachments/' + second.body.id);
    if (gone.status !== 404) fail('deleted attachment is still served', gone);

    const message = await json(server.host, '/api/sessions/' + session.id + '/messages', 'POST', {
      content: 'look at this',
      attachment_ids: [attachment.id],
    });
    if (message.status !== 201) fail('message with attachment failed', message);
    if (!message.body.user_message.attachments?.length) fail('message lost attachments', message.body);
    if (!/\[images: 1\]/.test(message.body.assistant_message.content || '')) {
      fail('fake provider did not expose the attachment', message.body.assistant_message);
    }
    const history = await call(server.host, '/api/sessions/' + session.id + '/messages');
    if (history.body.messages[0].attachments[0].id !== attachment.id) fail('history lost attachment metadata', history.body);

    const fork = await json(server.host, '/api/sessions/' + session.id + '/fork', 'POST', {
      message_id: history.body.messages[0].id,
    });
    if (fork.status !== 201) fail('fork failed', fork);
    const forkedSession = fork.body.session;
    const forkedAttachment = fork.body.messages[0].attachments[0];
    if (forkedAttachment.id === attachment.id) fail('fork reused the original attachment id');
    const forkedPath = path.join(home, '.cathedral', 'attachments', forkedSession.id, forkedAttachment.id + '.png');
    if (!fs.existsSync(forkedPath)) fail('fork did not copy the image file', forkedPath);
    const forkedOriginal = await bytes(
      server.host,
      '/api/sessions/' + forkedSession.id + '/attachments/' + forkedAttachment.id,
    );
    if (forkedOriginal.status !== 200 || !forkedOriginal.body.equals(PNG)) fail('forked image is not independent', forkedOriginal);

    const originalDir = path.join(home, '.cathedral', 'attachments', session.id);
    await json(server.host, '/api/sessions/' + session.id, 'DELETE');
    if (fs.existsSync(originalDir)) fail('deleting a session left its attachment directory', originalDir);
    const afterDelete = await call(
      server.host,
      '/api/sessions/' + forkedSession.id + '/attachments/' + forkedAttachment.id,
    );
    if (afterDelete.status !== 200) fail('fork stopped working after the original session was deleted', afterDelete);

    // Missing file is a clean 404, not a daemon error.
    fs.unlinkSync(forkedPath);
    const missing = await call(
      server.host,
      '/api/sessions/' + forkedSession.id + '/attachments/' + forkedAttachment.id,
    );
    if (missing.status !== 404 || !/missing/.test(missing.body.error || '')) fail('missing file is not a clean 404', missing);

    console.log('Attachments ok: vision states, upload/limit/validation, home storage, original+thumbnail, ownership, delete, multi-part message, fake provider, forked file copy, deletion independence, missing-file 404');
  } finally {
    server.child.kill('SIGTERM');
    fs.rmSync(root, { recursive: true, force: true });
  }
})().catch((error) => fail(error.stack || error.message || String(error)));
