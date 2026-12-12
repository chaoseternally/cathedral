import { spawn } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';

const bin = process.argv[2] ? path.resolve(process.argv[2]) : '';
if (!bin) {
  console.error('usage: node home-layout.mjs <flick-main>');
  process.exit(1);
}

const root = fs.mkdtempSync(path.join(os.tmpdir(), 'cathedral-home-'));

function write(file, content) {
  fs.mkdirSync(path.dirname(file), { recursive: true });
  fs.writeFileSync(file, content);
}

function start({ home, cwd, db, extraEnv = {} }) {
  return new Promise((resolve, reject) => {
    fs.mkdirSync(home, { recursive: true });
    fs.mkdirSync(cwd, { recursive: true });
    const env = {
      ...process.env,
      HOME: home,
      CATHEDRAL_PORT: '0',
      CATHEDRAL_FAKE_LLM: '1',
      CATHEDRAL_STATIC_DIR: path.resolve('packages/ui/dist'),
      CATHEDRAL_WORKSPACE: cwd,
      SHELL: '/bin/sh',
      ...extraEnv,
    };
    if (db) env.CATHEDRAL_DB = db;
    else delete env.CATHEDRAL_DB;
    const child = spawn(bin, [], { env, cwd, stdio: ['ignore', 'pipe', 'pipe'] });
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
        resolve({ child, host: match[1], log: () => log });
      }
    };
    child.stdout.on('data', capture);
    child.stderr.on('data', capture);
    child.on('exit', (code) => {
      clearTimeout(timer);
      if (code !== null) reject(new Error('daemon exited ' + code + ': ' + log));
    });
  });
}

async function stop(server) {
  server.child.kill('SIGTERM');
  await new Promise((resolve) => server.child.once('exit', resolve));
}

async function get(host, url) {
  const res = await fetch(host + url);
  return { status: res.status, body: await res.json().catch(() => ({})) };
}

function fail(message, extra) {
  console.error('HOME LAYOUT FAIL:', message, extra === undefined ? '' : JSON.stringify(extra));
  process.exit(1);
}

(async () => {
  // 1. Default database and master key live in the global home.
  const homeDefault = path.join(root, 'home-default');
  const cwdDefault = path.join(root, 'cwd-default');
  let server = await start({ home: homeDefault, cwd: cwdDefault });
  await stop(server);
  const defaultDb = path.join(homeDefault, '.cathedral', 'cathedral.db');
  if (!fs.existsSync(defaultDb)) fail('default database was not created in ~/.cathedral', defaultDb);
  if (!fs.existsSync(path.join(homeDefault, '.cathedral', 'master.key'))) fail('master key was not created in ~/.cathedral');

  // 2. A legacy database only produces a warning and is never relocated.
  const legacy = path.join(cwdDefault, '.cathedral', 'cathedral.db');
  write(legacy, 'legacy-bytes');
  const legacySize = fs.statSync(legacy).size;
  server = await start({ home: homeDefault, cwd: cwdDefault });
  const legacyLog = server.log();
  await stop(server);
  if (!legacyLog.includes('legacy database detected')) fail('legacy database warning missing', legacyLog);
  if (!legacyLog.includes('no automatic migration')) fail('legacy warning does not explain manual migration', legacyLog);
  if (!fs.existsSync(legacy) || fs.statSync(legacy).size !== legacySize) fail('legacy database was modified or removed');

  // 3. CATHEDRAL_DB overrides the default completely.
  const homeOverride = path.join(root, 'home-override');
  const overrideDb = path.join(root, 'override', 'custom.db');
  server = await start({ home: homeOverride, cwd: path.join(root, 'cwd-override'), db: overrideDb });
  await stop(server);
  if (!fs.existsSync(overrideDb)) fail('CATHEDRAL_DB override was ignored');
  if (fs.existsSync(path.join(homeOverride, '.cathedral', 'cathedral.db'))) fail('default db was created despite CATHEDRAL_DB');

  // A ~ in CATHEDRAL_DB expands to the isolated HOME without a shell.
  const homeTilde = path.join(root, 'home-tilde');
  server = await start({ home: homeTilde, cwd: path.join(root, 'cwd-tilde'), db: '~/tilde.db' });
  await stop(server);
  if (!fs.existsSync(path.join(homeTilde, 'tilde.db'))) fail('CATHEDRAL_DB ~ expansion failed');

  // 4. Resource precedence: global Cathedral first, then compatibility, then project.
  const homePrec = path.join(root, 'home-precedence');
  const workspace = path.join(root, 'workspace-precedence');
  const db = path.join(root, 'precedence.db');
  const skill = (where, description) => write(
    path.join(where, 'dup', 'SKILL.md'),
    `---\nname: dup\ndescription: ${description}\n---\n`,
  );
  skill(path.join(homePrec, '.cathedral', 'skills'), 'global');
  skill(path.join(homePrec, '.agents', 'skills'), 'agents');
  skill(path.join(workspace, '.cathedral', 'skills'), 'project');
  write(
    path.join(homePrec, '.agents', 'skills', 'compat', 'SKILL.md'),
    '---\nname: compat\ndescription: compatibility root\n---\n',
  );

  const plugin = (where, name) => write(
    path.join(where, 'dup', 'plugin.json'),
    JSON.stringify({ id: 'dup', name, version: '0.1.0', api_version: 1 }),
  );
  plugin(path.join(homePrec, '.cathedral', 'plugins'), 'Global Plugin');
  plugin(path.join(workspace, '.cathedral', 'plugins'), 'Project Plugin');

  write(path.join(workspace, '.cathedral', 'prompts', 'dup.md'), '---\nname: dup\ndescription: project\n---\nproject');
  write(path.join(homePrec, '.cathedral', 'prompts', 'dup.md'), '---\nname: dup\ndescription: global\n---\nglobal');

  server = await start({ home: homePrec, cwd: workspace, db });
  try {
    const skills = await get(server.host, '/api/plugins/cathedral-skills/api/skills');
    const dup = (skills.body.skills || []).find((entry) => entry.name === 'dup');
    if (!dup || !dup.description.includes('global')) fail('global skill did not win', skills.body);
    if (!(skills.body.skills || []).some((entry) => entry.name === 'compat')) fail('~/.agents/skills compatibility root disappeared', skills.body);

    const plugins = await get(server.host, '/api/plugins');
    const pluginRecord = (plugins.body.plugins || []).find((entry) => entry.id === 'dup');
    if (!pluginRecord || pluginRecord.name !== 'Global Plugin') fail('global plugin did not win', plugins.body);

    const prompts = await get(server.host, '/api/plugins/cathedral-prompts/api/prompts');
    const prompt = (prompts.body.prompts || []).find((entry) => entry.name === 'dup');
    if (!prompt || prompt.source !== 'global') fail('global prompt did not win', prompts.body);
  } finally {
    await stop(server);
  }

  fs.rmSync(root, { recursive: true, force: true });
  console.log('Home layout ok: ~/.cathedral db+key, legacy warning without relocation, CATHEDRAL_DB override, global skills/plugins/prompts precedence, agents compatibility');
})().catch((error) => fail(error.message || String(error)));
