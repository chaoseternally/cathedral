import fs from 'node:fs';
import zlib from 'node:zlib';

const host = process.argv[2];
if (!host) {
  console.error('usage: node hooks.mjs <host>');
  process.exit(1);
}

async function j(url, init) {
  const res = await fetch(host + url, init);
  const body = await res.json().catch(() => ({}));
  return { status: res.status, body };
}
const post = (url, payload) =>
  j(url, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(payload) });

function fail(message, extra) {
  console.error('HOOKS FAIL:', message, extra === undefined ? '' : JSON.stringify(extra));
  process.exit(1);
}

(async () => {
  const session = await post('/api/sessions', { title: 'Hooks Test' });
  if (session.status !== 201) fail('create session', session);
  const sessionId = session.body.id;

  const created = await post('/api/hooks', {
    name: 'block-env',
    event: 'tool_call',
    match_tool: ['write'],
    command: [
      'sh',
      '-c',
      "if grep -q '\\.env'; then echo 'Нельзя править .env' >&2; exit 2; fi; exit 0",
    ],
    timeout_ms: 3000,
    fail_policy: 'closed',
    enabled: true,
    priority: 10,
  });
  if (created.status !== 201 || created.body.id === '' || created.body.source !== 'global') {
    fail('create hook', created);
  }
  const hookId = created.body.id;

  const listed = await j('/api/hooks');
  if (listed.status !== 200 || !listed.body.hooks.some((hook) => hook.id === hookId)) fail('hook listed', listed);

  const envPath = '.cathedral-smoke.env';
  const blocked = await post('/api/tools/run', {
    session_id: sessionId,
    tool: 'write',
    args: { path: envPath, content: 'SHOULD NOT LAND' },
  });
  if (blocked.status !== 403 || !String(blocked.body.error || '').includes('Нельзя править .env')) {
    fail('tool_call hook did not block write', blocked);
  }
  if (fs.existsSync(envPath)) {
    fs.rmSync(envPath, { force: true });
    fail('blocked write still touched the file');
  }

  const logs = await j('/api/hooks/logs?limit=20');
  const entry = (logs.body.logs || []).find(
    (log) => log.hook_id === hookId && log.action === 'block' && log.tool === 'write',
  );
  if (logs.status !== 200 || !entry) fail('hook log entry', logs);
  if (!String(entry.error_text || '').includes('Нельзя')) fail('log carries stderr reason', entry);

  const exported = await j('/api/config/export?include_secrets=0');
  if (exported.status !== 200 || !String(exported.body.bundle || '').startsWith('cath1_')) {
    fail('export bundle', exported);
  }

  const deleted = await j('/api/hooks/' + encodeURIComponent(hookId), { method: 'DELETE' });
  if (deleted.status !== 200) fail('delete hook', deleted);
  const afterDelete = await j('/api/hooks');
  if (afterDelete.body.hooks.some((hook) => hook.id === hookId)) fail('deleted hook still listed', afterDelete);

  const imported = await post('/api/config/import', { bundle: exported.body.bundle });
  if (imported.status !== 200) fail('import bundle', imported);
  const afterImport = await j('/api/hooks');
  if (!afterImport.body.hooks.some((hook) => hook.id === hookId)) fail('hook restored from bundle', afterImport);

  // A bundle written by an older client has no `hooks` field: import must not fail.
  const legacy = {
    version: 1,
    default_model: '',
    theme: 'blooming-dark',
    roles: [],
    settings: {},
    secrets: {},
  };
  const legacyBundle =
    'cath1_' + zlib.gzipSync(Buffer.from(JSON.stringify(legacy))).toString('base64url');
  const legacyImport = await post('/api/config/import', { bundle: legacyBundle });
  if (legacyImport.status !== 200) fail('legacy bundle without hooks', legacyImport);
  const afterLegacy = await j('/api/hooks');
  if (!afterLegacy.body.hooks.some((hook) => hook.id === hookId)) fail('legacy import kept hooks', afterLegacy);

  const projectDelete = await j('/api/hooks/' + encodeURIComponent('proj:block-env'), { method: 'DELETE' });
  if (projectDelete.status !== 400) fail('project hook delete must be rejected', projectDelete);

  console.log('Hooks ok: global CRUD, tool_call block with stderr reason, journal, export/import, legacy bundle');
})().catch((err) => {
  console.error('HOOKS FAIL:', err);
  process.exit(1);
});
