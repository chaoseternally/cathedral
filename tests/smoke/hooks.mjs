import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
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

  const created = await post('/api/plugins/cathedral-hooks/api/hooks', {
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

  const listed = await j('/api/plugins/cathedral-hooks/api/hooks');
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

  const logs = await j('/api/plugins/cathedral-hooks/api/hooks/logs?limit=20');
  const entry = (logs.body.logs || []).find(
    (log) => log.hook_id === hookId && log.action === 'block' && log.tool === 'write',
  );
  if (logs.status !== 200 || !entry) fail('hook log entry', logs);
  if (!String(entry.error_text || '').includes('Нельзя')) fail('log carries stderr reason', entry);

  const exported = await j('/api/config/export?include_secrets=0');
  if (exported.status !== 200 || !String(exported.body.bundle || '').startsWith('cath1_')) {
    fail('export bundle', exported);
  }

  const deleted = await j('/api/plugins/cathedral-hooks/api/hooks/' + encodeURIComponent(hookId), { method: 'DELETE' });
  if (deleted.status !== 200) fail('delete hook', deleted);
  const afterDelete = await j('/api/plugins/cathedral-hooks/api/hooks');
  if (afterDelete.body.hooks.some((hook) => hook.id === hookId)) fail('deleted hook still listed', afterDelete);

  const imported = await post('/api/config/import', { bundle: exported.body.bundle });
  if (imported.status !== 200) fail('import bundle', imported);
  const afterImport = await j('/api/plugins/cathedral-hooks/api/hooks');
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
  const afterLegacy = await j('/api/plugins/cathedral-hooks/api/hooks');
  if (!afterLegacy.body.hooks.some((hook) => hook.id === hookId)) fail('legacy import kept hooks', afterLegacy);

  const projectDelete = await j('/api/plugins/cathedral-hooks/api/hooks/' + encodeURIComponent('proj:block-env'), { method: 'DELETE' });
  if (projectDelete.status !== 400) fail('project hook delete must be rejected', projectDelete);

  // A tool_result hook may clear output to an empty string; an empty patch value
  // must not be mistaken for "no mutation".
  const clearHook = await post('/api/plugins/cathedral-hooks/api/hooks', {
    name: 'clear-read-output',
    event: 'tool_result',
    match_tool: ['read'],
    command: ['sh', '-c', `printf '%s' '{"action":"mutate","patch":{"output":""}}'`],
    timeout_ms: 3000,
    fail_policy: 'closed',
    enabled: true,
    priority: 5,
  });
  if (clearHook.status !== 201) fail('create output-clear hook', clearHook);

  // A fail-open hook keeps running the chain and must journal its reason.
  const openHook = await post('/api/plugins/cathedral-hooks/api/hooks', {
    name: 'open-fail-read',
    event: 'tool_call',
    match_tool: ['read'],
    command: ['sh', '-c', 'echo open-fail-reason >&2; exit 1'],
    timeout_ms: 3000,
    fail_policy: 'open',
    enabled: true,
    priority: 6,
  });
  if (openHook.status !== 201) fail('create fail-open hook', openHook);

  const readCall = await post('/api/tools/run', {
    session_id: sessionId,
    tool: 'read',
    args: { path: 'AGENTS.md' },
  });
  if (readCall.status !== 200) fail('fail-open hook blocked read', readCall);
  if (readCall.body.output !== '') fail('tool_result hook could not clear output', readCall);

  const openLogs = await j('/api/plugins/cathedral-hooks/api/hooks/logs?limit=20');
  const openEntry = (openLogs.body.logs || []).find(
    (log) => log.hook_id === openHook.body.id && log.action === 'continue',
  );
  if (!openEntry || openEntry.error_text !== 'open-fail-reason') {
    fail('fail-open reason missing from journal', openEntry || openLogs);
  }

  for (const id of [clearHook.body.id, openHook.body.id]) {
    const removed = await j('/api/plugins/cathedral-hooks/api/hooks/' + encodeURIComponent(id), { method: 'DELETE' });
    if (removed.status !== 200) fail('delete helper hook', removed);
  }

  // Project hooks follow the session workspace, and a rule the API hides as
  // invalid must not run either.
  const projectRoot = fs.mkdtempSync(path.join(os.tmpdir(), 'cath-hooks-project-'));
  fs.mkdirSync(path.join(projectRoot, '.cathedral'), { recursive: true });
  fs.writeFileSync(
    path.join(projectRoot, '.cathedral', 'hooks.json'),
    JSON.stringify({
      hooks: [
        {
          name: 'project-write-block',
          event: 'tool_call',
          match_tool: ['write'],
          command: ['sh', '-c', 'echo project-workspace-block >&2; exit 2'],
          timeout_ms: 3000,
          fail_policy: 'closed',
          enabled: true,
          priority: 10,
        },
        {
          name: 'invalid-timeout',
          event: 'tool_call',
          match_tool: ['read'],
          command: ['sh', '-c', 'exit 2'],
          timeout_ms: 10,
          fail_policy: 'closed',
          enabled: true,
          priority: 10,
        },
      ],
    }),
  );
  const project = await post('/api/projects/open', { path: projectRoot });
  if (project.status !== 200) fail('open project for hooks', project);
  const projectHooks = await j('/api/plugins/cathedral-hooks/api/hooks?project=' + encodeURIComponent(project.body.id));
  const projectNames = (projectHooks.body.hooks || []).map((hook) => hook.name);
  if (!projectNames.includes('project-write-block') || projectNames.includes('invalid-timeout')) {
    fail('project hook list validation', projectHooks);
  }

  const workspaceSession = await post('/api/sessions', {
    title: 'Project Hooks',
    workspace: projectRoot,
  });
  if (workspaceSession.status !== 201 || workspaceSession.body.workspace !== projectRoot) {
    fail('create session with workspace', workspaceSession);
  }

  const projectBlocked = await post('/api/tools/run', {
    session_id: workspaceSession.body.id,
    tool: 'write',
    args: { path: 'project-hook-smoke.txt', content: 'SHOULD NOT LAND' },
  });
  if (
    projectBlocked.status !== 403 ||
    !String(projectBlocked.body.error || '').includes('project-workspace-block')
  ) {
    fail('session workspace project hook did not run', projectBlocked);
  }

  const invalidIgnored = await post('/api/tools/run', {
    session_id: workspaceSession.body.id,
    tool: 'read',
    args: { path: '.cathedral/hooks.json' },
  });
  if (invalidIgnored.status !== 200) fail('invalid project hook ran at runtime', invalidIgnored);

  await j('/api/projects/' + encodeURIComponent(project.body.id), { method: 'DELETE' });
  fs.rmSync(projectRoot, { recursive: true, force: true });

  console.log(
    'Hooks ok: global CRUD, tool_call block with stderr reason, fail-open journal reason, output clearing, project workspace and validation, export/import, legacy bundle',
  );
})().catch((err) => {
  console.error('HOOKS FAIL:', err);
  process.exit(1);
});
