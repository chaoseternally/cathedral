// Skills end-to-end: discovery sources and precedence, full SKILL.md delivery
// to OpenAI-compatible and ACP providers, the per-message snapshot that keeps
// retries and forks reproducible, and the deleted-skill error path.
import http from 'node:http';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { spawn } from 'node:child_process';

const bin = process.argv[2] ? path.resolve(process.argv[2]) : '';
if (!bin) {
  console.error('usage: node skills.mjs <flick-main>');
  process.exit(1);
}

const root = fs.mkdtempSync(path.join(os.tmpdir(), 'cathedral-skills-'));
const home = path.join(root, 'home');
const workspace = path.join(root, 'workspace');
const acpBin = path.join(root, 'bin');
fs.mkdirSync(home, { recursive: true });
fs.mkdirSync(workspace, { recursive: true });
fs.mkdirSync(acpBin, { recursive: true });
const acpLog = path.join(root, 'acp.log');
fs.writeFileSync(acpLog, '');
const mockAcp = new URL('./mock-agy.mjs', import.meta.url);
const acpTarget = path.join(acpBin, 'agy');
fs.copyFileSync(mockAcp, acpTarget);
fs.chmodSync(acpTarget, 0o755);

const globalSkills = path.join(home, '.cathedral', 'skills');
const agentsSkills = path.join(home, '.agents', 'skills');
const projectSkills = path.join(workspace, '.cathedral', 'skills');

/**
 * A body large enough that the 16 000-byte chat truncation would be visible in
 * the provider request, with markers at both ends.
 */
const LONG_BODY = [
  '---',
  'name: go-backend',
  'description: Go service conventions for Cathedral',
  '---',
  '# Go backend',
  'FIRST-SKILL-LINE',
  ...Array.from({ length: 700 }, (_, i) => `rule ${i + 1}: ${'keep it simple '.repeat(4)}`),
  'LAST-SKILL-LINE',
].join('\n');

const PLAN_BODY = '---\nname: plan\ndescription: Writes implementation plans\n---\n\nWrite a short plan.\n';

function writeSkill(dir, name, body) {
  fs.mkdirSync(path.join(dir, name), { recursive: true });
  fs.writeFileSync(path.join(dir, name, 'SKILL.md'), body);
}

/* ---------- mock OpenAI-compatible provider ---------- */

const openaiPayloads = [];
const mockOpenAI = http.createServer((req, res) => {
  if (req.method === 'GET' && req.url === '/v1/models') {
    res.writeHead(200, { 'Content-Type': 'application/json' });
    res.end(
      JSON.stringify({
        data: [{ id: 'text-capable', limit: { context: 200000, output: 1000 }, modalities: { input: ['text'] } }],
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
      res.write('data: ' + JSON.stringify({ choices: [{ delta: { content: 'skill ok' } }] }) + '\n\n');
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
  console.error('SKILLS FAIL:', message, extra === undefined ? '' : JSON.stringify(extra));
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

function startDaemon(extraEnv) {
  const child = spawn(bin, [], {
    env: { ...baseEnv, CATHEDRAL_DB: path.join(root, `skills-${daemons.length + 1}.db`), ...extraEnv },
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

function systemMessage(payload) {
  const messages = payload.messages || [];
  const system = messages.find((message) => message.role === 'system');
  return typeof system?.content === 'string' ? system.content : '';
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

/** Discovery, sources and precedence, plus the detail route and its guards. */
async function verifyDiscovery(j) {
  const listed = await j('/api/plugins/cathedral-skills/api/skills');
  if (listed.status !== 200) fail('skill listing failed', listed);
  const byName = Object.fromEntries((listed.body.skills || []).map((skill) => [skill.name, skill]));
  for (const name of ['go-backend', 'agents-only', 'project-only', 'plan']) {
    if (!byName[name]) fail(`skill ${name} was not discovered`, listed.body.skills);
  }
  if (byName['go-backend'].source !== 'global') fail('global skill source is wrong', byName['go-backend']);
  if (byName['agents-only'].source !== 'agents') fail('agents skill source is wrong', byName['agents-only']);
  if (byName['project-only'].source !== 'project') fail('project skill source is wrong', byName['project-only']);
  // The same name in a lower-precedence root must not replace the global one.
  if (byName.plan.source !== 'global') fail('a project skill shadowed the global one', byName.plan);
  if (!String(byName['go-backend'].location).endsWith('SKILL.md')) {
    fail('skill location does not point at SKILL.md', byName['go-backend']);
  }
  if (JSON.stringify(listed.body).includes('"path"')) fail('skill listing still exposes the old `path` field', listed.body);
  if (JSON.stringify(listed.body).includes(LONG_BODY)) fail('the listing must not inline skill bodies', listed.body);

  const detail = await j('/api/plugins/cathedral-skills/api/skills/go-backend');
  if (detail.status !== 200) fail('skill detail failed', detail);
  if (detail.body.content !== LONG_BODY) fail('skill detail body is not the whole SKILL.md', detail.body.content?.length);
  if (detail.body.source !== 'global' || !detail.body.description.includes('Go service')) {
    fail('skill detail lost its metadata', detail.body);
  }

  const missing = await j('/api/plugins/cathedral-skills/api/skills/nope');
  if (missing.status !== 404) fail('a missing skill must be 404', missing);
  const traversal = await j('/api/plugins/cathedral-skills/api/skills/' + encodeURIComponent('../secrets'));
  if (traversal.status !== 400) fail('a traversal skill name must be 400', traversal);
}

try {
  writeSkill(globalSkills, 'go-backend', LONG_BODY);
  writeSkill(globalSkills, 'plan', PLAN_BODY);
  writeSkill(agentsSkills, 'agents-only', '---\nname: agents-only\ndescription: From ~/.agents\n---\nbody\n');
  writeSkill(projectSkills, 'project-only', '---\nname: project-only\ndescription: Project skill\n---\nbody\n');
  writeSkill(projectSkills, 'plan', PLAN_BODY.replace('Writes implementation plans', 'Shadowed plan'));

  const { host } = await startDaemon({ CATHEDRAL_FAKE_LLM: '0' });
  const { j, post, patch } = clientFor(host);
  const acpPrompts = () =>
    fs
      .readFileSync(acpLog, 'utf8')
      .split('\n')
      .filter(Boolean)
      .map((line) => JSON.parse(line));

  await j('/api/models?refresh=1');
  await verifyDiscovery(j);

  const created = await post('/api/sessions', { title: 'Skills' });
  if (created.status !== 201) fail('session creation failed', created);
  const sessionId = created.body.id;
  await patch('/api/sessions/' + sessionId, { provider: 'opencode-go', model: 'text-capable' });

  /* ---------- OpenAI delivery ---------- */

  const turn = await post('/api/sessions/' + sessionId + '/messages', {
    content: 'use the skills',
    skills: ['go-backend', 'plan', 'go-backend'],
  });
  if (turn.status !== 201) fail('turn with skills failed', turn);
  const payload = openaiPayloads.at(-1);
  const system = systemMessage(payload);
  if (!system.includes('<active_skills>')) fail('the system prompt has no skills section', system.slice(0, 400));
  if (!system.includes('name="go-backend" source="global"')) fail('the skill block lost its source', system.slice(0, 400));
  if (!system.includes('FIRST-SKILL-LINE') || !system.includes('LAST-SKILL-LINE')) {
    fail('the full SKILL.md did not reach the provider', system.length);
  }
  if (system.includes('...[truncated]')) fail('the skill body was truncated by the chat cap', system.length);
  if ((system.match(/name="go-backend"/g) || []).length !== 1) fail('a duplicated skill was injected twice', system.length);
  if (!system.includes('name="plan" source="global"')) fail('a second skill was not combined', system.slice(-400));
  const userText = userMessage(payload);
  if (userText.includes('<skill') || userText.includes('FIRST-SKILL-LINE')) {
    fail('skill content leaked into the user text', userText.slice(0, 400));
  }

  /* ---------- snapshot on the message ---------- */

  const history = await j('/api/sessions/' + sessionId + '/messages');
  const userMessageNode = (history.body.messages || []).find((message) => message.author === 'user');
  if (!userMessageNode) fail('the user message is missing', history.body);
  const snapshots = userMessageNode.context?.skills || [];
  if (snapshots.length !== 2) fail('the message did not snapshot both skills', userMessageNode.context);
  if (snapshots[0].name !== 'go-backend' || snapshots[0].source !== 'global') {
    fail('the snapshot lost the skill metadata', snapshots[0]);
  }
  if (snapshots[0].content !== LONG_BODY) fail('the snapshot body is not the whole SKILL.md', snapshots[0].content?.length);
  if (!(snapshots[0].bytes > 16000)) fail('the snapshot does not carry the body size', snapshots[0].bytes);
  const assistantNode = (history.body.messages || []).find((message) => message.author === 'assistant');
  if (assistantNode?.context) fail('an assistant message must not carry a skill snapshot', assistantNode.context);
  const plainTurn = await post('/api/sessions/' + sessionId + '/messages', { content: 'no skills here' });
  if (plainTurn.status !== 201) fail('a plain turn failed', plainTurn);
  const afterPlain = await j('/api/sessions/' + sessionId + '/messages');
  const plainNode = (afterPlain.body.messages || []).filter((message) => message.author === 'user').at(-1);
  if (plainNode.context) fail('a turn without skills must not serialize a context', plainNode.context);

  /* ---------- ACP delivery of the active turn ---------- */

  await patch('/api/sessions/' + sessionId, { provider: 'agy-acp', model: 'test-model' });
  const acpTurn = await post('/api/sessions/' + sessionId + '/messages', {
    content: 'acp skill turn',
    skills: ['project-only'],
  });
  if (acpTurn.status !== 201) fail('ACP turn with a skill failed', acpTurn);
  const acpPrompt = acpPrompts().find((entry) => entry.prompt.includes('acp skill turn'));
  if (!acpPrompt) fail('the ACP prompt was not recorded', acpPrompts().length);
  const blocks = (acpPrompt.blocks || []).filter((block) => block.type === 'text').map((block) => block.text);
  const joined = blocks.join('\n');
  if (!joined.includes('<active_skills>')) fail('the ACP prompt has no skills section', joined.slice(0, 400));
  if (!joined.includes('name="project-only" source="project"')) {
    fail('the ACP prompt lost the active skill', joined.slice(0, 400));
  }
  // A fresh ACP session already receives the system prompt, so the active turn's
  // skills must travel exactly once: a second copy would double the instructions.
  // (The replayed history of earlier turns carries its own snapshots, which is
  // why the count is per skill and not per section.)
  if ((joined.match(/name="project-only"/g) || []).length !== 1) {
    fail('the ACP prompt sent the active skill twice', joined.slice(0, 500));
  }

  // A follow-up ACP turn reuses the agent session: the prefix becomes a delta
  // without the system prompt, so the active turn's skills must travel with the
  // request itself or the agent would silently lose them.
  const acpDelta = await post('/api/sessions/' + sessionId + '/messages', {
    content: 'acp delta turn',
    skills: ['plan'],
  });
  if (acpDelta.status !== 201) fail('the ACP delta turn failed', acpDelta);
  const deltaPrompt = acpPrompts().find((entry) => entry.prompt.includes('acp delta turn'));
  if (!deltaPrompt) fail('the ACP delta prompt was not recorded', acpPrompts().length);
  if (deltaPrompt.prompt.includes('=== Системные инструкции Cathedral ===')) {
    fail('a delta turn must not re-send the system prompt', deltaPrompt.prompt.slice(0, 300));
  }
  if (!deltaPrompt.prompt.includes('<active_skills>') || !deltaPrompt.prompt.includes('name="plan"')) {
    fail('the ACP delta turn lost its active skill', deltaPrompt.prompt.slice(0, 400));
  }
  if (deltaPrompt.prompt.includes('name="project-only"')) {
    fail('the ACP delta turn carried a skill from an earlier message', deltaPrompt.prompt.slice(0, 400));
  }

  /* ---------- fork keeps the snapshot, ACP re-sync replays it ---------- */

  const fork = await post('/api/sessions/' + sessionId + '/fork', { message_id: userMessageNode.id });
  if (fork.status !== 201) fail('fork failed', fork);
  const forkedUser = (fork.body.messages || []).find((message) => message.author === 'user');
  const forkedSkills = forkedUser?.context?.skills || [];
  if (forkedSkills.length !== 2) fail('the fork dropped the skill snapshot', forkedUser?.context);
  if (forkedSkills[0].content !== LONG_BODY) fail('the fork truncated the snapshot', forkedSkills[0].content?.length);

  // A skill edited after the turn must not rewrite history: the snapshot is what
  // the provider saw, and a fresh ACP session replays it from the message.
  writeSkill(globalSkills, 'go-backend', '---\nname: go-backend\n---\nEDITED-BODY\n');
  await patch('/api/sessions/' + fork.body.session.id, { provider: 'agy-acp', model: 'test-model' });
  const resync = await post('/api/sessions/' + fork.body.session.id + '/messages', { content: 'resync please' });
  if (resync.status !== 201) fail('the re-sync turn failed', resync);
  const resyncPrompt = acpPrompts().find((entry) => entry.prompt.includes('resync please'));
  if (!resyncPrompt) fail('the re-sync ACP prompt was not recorded', acpPrompts().length);
  if (!resyncPrompt.prompt.includes('LAST-SKILL-LINE')) {
    fail('the ACP re-sync dropped the snapshotted skill from history', resyncPrompt.prompt.slice(0, 400));
  }
  if (resyncPrompt.prompt.includes('EDITED-BODY')) {
    fail('the ACP re-sync re-read the edited skill instead of the snapshot', resyncPrompt.prompt.slice(-400));
  }

  /* ---------- a deleted skill rejects the send ---------- */

  const before = (await j('/api/sessions/' + sessionId + '/messages')).body.messages.length;
  fs.rmSync(path.join(agentsSkills, 'agents-only'), { recursive: true, force: true });
  const refused = await post('/api/sessions/' + sessionId + '/messages', {
    content: 'stale chip',
    skills: ['agents-only'],
  });
  if (refused.status !== 404) fail('a deleted skill must fail the send with 404', refused);
  if (!String(JSON.stringify(refused.body)).includes("Skill 'agents-only' not found")) {
    fail('the deleted-skill error does not name the skill', refused.body);
  }
  const after = (await j('/api/sessions/' + sessionId + '/messages')).body.messages.length;
  if (after !== before) fail('a refused turn still persisted a message', { before, after });
  const stillListed = (await j('/api/plugins/cathedral-skills/api/skills')).body.skills.map((skill) => skill.name);
  if (stillListed.includes('agents-only')) fail('a deleted skill is still discovered', stillListed);

  const invalid = await post('/api/sessions/' + sessionId + '/messages', {
    content: 'bad name',
    skills: ['../etc/passwd'],
  });
  if (invalid.status !== 400) fail('a traversal skill name must be 400', invalid);

  console.log(
    'Skills ok: discovery sources (global > agents > project), SkillDetail with the whole SKILL.md, traversal 400, full body delivered to OpenAI without the 16 000-byte cap, one block per deduplicated skill, snapshot persisted on the user message only, ACP active-turn delivery without a double section, ACP delta turn keeps its skills, fork keeps the snapshot, ACP re-sync replays the snapshot over later edits, deleted skill refuses the send with 404 and persists nothing',
  );
  cleanup();
  process.exit(0);
} catch (error) {
  cleanup();
  fail(error.stack || error.message || String(error));
}
