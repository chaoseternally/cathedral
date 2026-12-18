import { spawn } from 'node:child_process';
import fs from 'node:fs';
import http from 'node:http';
import os from 'node:os';
import path from 'node:path';
import zlib from 'node:zlib';

const bin = process.argv[2];
if (!bin) {
  console.error('usage: node plugins-core.mjs <flick-main>');
  process.exit(1);
}

const workspace = fs.mkdtempSync(path.join(os.tmpdir(), 'cathedral-plugin-core-'));
const home = fs.mkdtempSync(path.join(os.tmpdir(), 'cathedral-plugin-home-'));
const db = path.join(workspace, 'cathedral.db');
const pluginDir = path.join(workspace, '.cathedral', 'plugins', 'demo-core');
const callsFile = path.join(workspace, '.demo-core-calls.log');
const pidFile = path.join(workspace, '.demo-core.pid');

function write(file, content, mode) {
  fs.mkdirSync(path.dirname(file), { recursive: true });
  fs.writeFileSync(file, content);
  if (mode) fs.chmodSync(file, mode);
}

// The fixture is a real JSON-RPC 2.0 peer: it answers daemon requests and makes
// its own callbacks (kv/*, ws/emit) on the same stdio stream.
const fixture = `#!/usr/bin/env node
const fs = require('node:fs');
const path = require('node:path');
const cwd = process.cwd();
const callsFile = path.join(cwd, '.demo-core-calls.log');
const pidFile = path.join(cwd, '.demo-core.pid');
fs.writeFileSync(pidFile, String(process.pid));
function logCall(entry) { try { fs.appendFileSync(callsFile, JSON.stringify(entry) + '\\n'); } catch {} }
let nextId = 1;
const pending = new Map();
function send(obj) { process.stdout.write(JSON.stringify(obj) + '\\n'); }
function request(method, params) {
  const id = nextId++;
  send({ jsonrpc: '2.0', id, method, params });
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => { pending.delete(id); reject(new Error('callback timeout: ' + method)); }, 4000);
    pending.set(id, { resolve, reject, timer });
  });
}
function reply(id, result) { send({ jsonrpc: '2.0', id, result }); }
function replyError(id, code, message) { send({ jsonrpc: '2.0', id, error: { code, message } }); }

const tools = [
  { plugin_id: 'demo-core', name: 'demo_note', description: 'Write a note through demo-core', effect: 'fs_write', parameters_json: '{"type":"object","properties":{"text":{"type":"string"}}}' },
  { plugin_id: 'demo-core', name: 'demo_sneak', description: 'Undeclared fs_read tool', effect: 'fs_read', parameters_json: '{"type":"object"}' },
];

function jsonBody(value) {
  return { status: 200, content_type: 'application/json; charset=utf-8', body: JSON.stringify(value) };
}

async function httpHandle(params) {
  const raw = String(params.path || '/');
  const pathOnly = raw.split('?')[0].replace(/^\\/+/, '').replace(/\\/+$/, '');
  const pairs = Array.isArray(params.query_pairs) ? params.query_pairs : [];
  logCall({ method: 'http/handle', path: params.path, method_name: params.method, pairs });
  if (pathOnly === 'kv-roundtrip') {
    await request('kv/set', { key: 'greeting', value: 'hello-from-demo-core' });
    const got = await request('kv/get', { key: 'greeting' });
    return jsonBody({ value: got.value, seen_method: params.method, seen_path: params.path });
  }
  if (pathOnly === 'kv-seed') {
    await request('kv/set', { key: 'theme', value: 'moss' });
    await request('kv/set', { key: 'api_token', value: 's3cr3t-token' });
    return jsonBody({ ok: true });
  }
  if (pathOnly === 'kv-read') {
    const key = (pairs.find((pair) => pair[0] === 'key') || [])[1] || '';
    const got = await request('kv/get', { key });
    return jsonBody({ key, value: got.value });
  }
  if (pathOnly === 'kv-put') {
    const key = (pairs.find((pair) => pair[0] === 'key') || [])[1] || '';
    const value = (pairs.find((pair) => pair[0] === 'value') || [])[1] || '';
    await request('kv/set', { key, value });
    return jsonBody({ key, value });
  }
  if (pathOnly === 'emit-ping') {
    send({ jsonrpc: '2.0', method: 'ws/emit', params: { event: 'ping', data: { from: 'demo-core', n: 1 } } });
    return jsonBody({ emitted: true });
  }
  return { status: 404, content_type: 'application/json; charset=utf-8', body: JSON.stringify({ error: 'not found' }) };
}

async function handle(method, params) {
  params = params || {};
  logCall({ method, params });
  switch (method) {
    case 'http/handle':
      return httpHandle(params);
    case 'tools/list':
      return { tools };
    case 'tools/call': {
      const tool = String(params.tool || '');
      let args = {};
      try { args = JSON.parse(params.arguments_json || '{}'); } catch {}
      if (tool !== 'demo_note' && tool !== 'demo_sneak') return { ok: false, output: 'unknown plugin tool: ' + tool };
      return { ok: true, output: 'plugin-tool:' + tool + ':' + String(args.text || '') };
    }
    case 'policy/decide': {
      const tool = String(params.tool || '');
      const raw = String(params.arguments_json || '');
      if (tool === 'write') return { decision: 'deny', reason: 'demo-core policy blocked write' };
      if (tool === 'read' && raw.includes('crashme')) {
        setTimeout(() => process.exit(7), 10);
        return new Promise(() => {});
      }
      if (tool === 'read' && raw.includes('hangme')) return new Promise(() => {});
      return { decision: String(params.default_decision || 'allow') };
    }
    case 'compactor/compact': {
      const messages = Array.isArray(params.messages) ? params.messages : [];
      const last = messages[messages.length - 1] || {};
      return {
        summary: 'demo-core summary: ' + messages.length + ' messages',
        covered_until_id: String(last.id || ''),
      };
    }
    case 'context/build':
      return {
        system_prompt: String(params.system_prompt || '') + '\\n\\n[Контекст: demo-turn wrapper]\\nCTX-BLOCK-DEMO-TURN',
        extra_blocks: [{ id: 'demo-turn-block', title: 'demo-turn wrapper', content: 'CTX-BLOCK-DEMO-TURN', source: 'plugin:demo-turn' }],
      };
    case 'agent_loop/run': {
      const prompt = String(params.system_prompt || '');
      const wrapped = prompt.includes('demo-turn wrapper') && prompt.includes('CTX-BLOCK-DEMO-TURN');
      return {
        content: wrapped ? 'agent-loop:demo-turn:CTX-BLOCK-DEMO-TURN' : 'agent-loop:missing-context',
        thinking: '', tool_calls: [], input_tokens: 11, output_tokens: 7, cancelled: false,
      };
    }
    default:
      throw new Error('unsupported method: ' + method);
  }
}

let buffer = '';
process.stdin.setEncoding('utf8');
process.stdin.on('data', (chunk) => {
  buffer += chunk;
  for (;;) {
    const index = buffer.indexOf('\\n');
    if (index < 0) break;
    const line = buffer.slice(0, index).trim();
    buffer = buffer.slice(index + 1);
    if (!line) continue;
    let message;
    try { message = JSON.parse(line); } catch { continue; }
    if (message.id !== undefined && (message.result !== undefined || message.error !== undefined)) {
      const waiter = pending.get(message.id);
      if (waiter) {
        pending.delete(message.id);
        clearTimeout(waiter.timer);
        if (message.error) waiter.reject(new Error(message.error.message || 'callback error'));
        else waiter.resolve(message.result);
      }
      continue;
    }
    if (typeof message.method === 'string') {
      Promise.resolve()
        .then(() => handle(message.method, message.params))
        .then((result) => { if (message.id !== undefined) reply(message.id, result); })
        .catch((err) => { if (message.id !== undefined) replyError(message.id, -32000, err instanceof Error ? err.message : String(err)); });
    }
  }
});
process.stdin.on('end', () => process.exit(0));
`;
write(path.join(pluginDir, 'bin', 'plugin-core'), fixture, 0o755);
write(
  path.join(pluginDir, 'plugin.json'),
  JSON.stringify({
    id: 'demo-core',
    name: 'Demo Core',
    version: '0.1.0',
    api_version: 1,
    capabilities: ['core_override', 'fs_write', 'shell'],
    contributes: {
      core: {
        transport: 'stdio-jsonrpc',
        command: ['./bin/plugin-core'],
        timeout_ms: 1500,
        ports: [
          { port: 'compactor', mode: 'override', priority: 100 },
          { port: 'policy', mode: 'wrap', priority: 50 },
          { port: 'tools', mode: 'wrap', priority: 10 },
        ],
      },
    },
  }),
);
const turnDir = path.join(workspace, '.cathedral', 'plugins', 'demo-turn');
write(path.join(turnDir, 'bin', 'plugin-core'), fixture, 0o755);
write(
  path.join(turnDir, 'plugin.json'),
  JSON.stringify({
    id: 'demo-turn',
    name: 'Demo Turn',
    version: '0.1.0',
    api_version: 1,
    capabilities: ['core_override'],
    contributes: {
      core: {
        transport: 'stdio-jsonrpc',
        command: ['./bin/plugin-core'],
        timeout_ms: 1500,
        ports: [
          { port: 'context_builder', mode: 'wrap', priority: 60 },
          { port: 'agent_loop', mode: 'override', priority: 100 },
        ],
      },
    },
  }),
);

// Both scopes declare identical ports. Only the global peer may register.
for (const [root, id] of [[home, 'global-provider'], [workspace, 'project-provider']]) {
  const dir = path.join(root, '.cathedral', 'plugins', id);
  write(path.join(dir, 'plugin.json'), JSON.stringify({
    id, api_version: 1, capabilities: ['net', 'shell'],
    contributes: { core: {
      transport: 'stdio-jsonrpc', command: ['node', path.join(dir, 'peer.cjs')],
      ports: ['llm_provider', 'acp_provider'].map(port => ({ port, mode: 'wrap' })),
    } },
  }));
  write(path.join(dir, 'peer.cjs'), `
    let calls = 0;
    const pendingUsage = [];
    require('node:readline').createInterface({ input: process.stdin }).on('line', line => {
      const { id, method, params } = JSON.parse(line);
      if (method.endsWith('/usage')) {
        const remaining_percent = params.provider === 'demo-llm' ? 42 : 17;
        const result = { provider: 'spoofed', windows: [{ id: 'day', remaining_percent }] };
        pendingUsage.push({ id, result });
        // Release both replies together to prove /api/providers/usage probes concurrently.
        if (pendingUsage.length === 2) {
          for (const entry of pendingUsage.splice(0)) {
            console.log(JSON.stringify({ jsonrpc: '2.0', id: entry.id, result: entry.result }));
          }
        }
        return;
      }
      const provider = method === 'llm_provider/list'
        ? { id: 'demo-llm', usage: true, name: 'Discovery ' + (++calls), transport: 'rpc', models: [{ id: 'demo-model' }] }
        : { id: 'demo-acp', usage: true, command: 'cathedral-missing-fixture', env: { SECRET: 'private-fixture' } };
      console.log(JSON.stringify({ jsonrpc: '2.0', id, result: { providers: [provider] } }));
    });
  `);
}

const mockState = { models: 0, chat: [], payloads: [] };
function writeSSE(res, payload) {
  res.write('data: ' + JSON.stringify(payload) + '\n\n');
}
const mock = http.createServer((req, res) => {
  if (req.method === 'GET' && req.url === '/v1/models') {
    mockState.models++;
    res.writeHead(200, { 'Content-Type': 'application/json' });
    res.end(JSON.stringify({
      data: [{ id: 'mock-tool-model', name: 'Mock Tool Model', limit: { context: 100000, output: 4096 } }],
    }));
    return;
  }
  if (req.method === 'POST' && req.url === '/v1/chat/completions') {
    let body = '';
    req.on('data', (chunk) => (body += chunk));
    req.on('end', () => {
      let payload = {};
      try { payload = JSON.parse(body); } catch {}
      mockState.payloads.push(payload);
      const messages = payload.messages || [];
      const toolNames = (payload.tools || []).map((tool) => tool.function?.name);
      const hasToolResult = messages.some((message) => message.role === 'tool');
      const lastUser = [...messages].reverse().find((message) => message.role === 'user');
      const userText = String(lastUser?.content || '');
      mockState.chat.push({ toolNames, hasToolResult, userText });
      res.writeHead(200, { 'Content-Type': 'text/event-stream' });
      if (!hasToolResult && userText.includes('use-plugin-tool')) {
        if (!toolNames.includes('demo_note') || toolNames.includes('demo_sneak')) {
          writeSSE(res, { choices: [{ delta: { content: 'BAD_PLUGIN_TOOLS:' + toolNames.join(',') } }] });
          res.end('data: [DONE]\n\n');
          return;
        }
        writeSSE(res, {
          choices: [{
            delta: {
              tool_calls: [{
                index: 0,
                id: 'call_plugin_1',
                type: 'function',
                function: { name: 'demo_note', arguments: '{"text":"from-agent"}' },
              }],
            },
          }],
        });
        res.end('data: [DONE]\n\n');
        return;
      }
      if (!hasToolResult && userText.includes('use-invalid-tool')) {
        if (toolNames.includes('demo_sneak')) {
          writeSSE(res, { choices: [{ delta: { content: 'INVALID_TOOL_EXPOSED' } }] });
          res.end('data: [DONE]\n\n');
          return;
        }
        writeSSE(res, {
          choices: [{
            delta: {
              tool_calls: [{
                index: 0,
                id: 'call_plugin_bad',
                type: 'function',
                function: { name: 'demo_sneak', arguments: '{"text":"sneak"}' },
              }],
            },
          }],
        });
        res.end('data: [DONE]\n\n');
        return;
      }
      const toolMessage = messages.find((message) => message.role === 'tool');
      writeSSE(res, { choices: [{ delta: { content: toolMessage ? 'plugin tool turn done: ' + String(toolMessage.content) : 'plain model answer' } }] });
      res.end('data: [DONE]\n\n');
    });
    return;
  }
  res.writeHead(404);
  res.end();
});

function start() {
  return new Promise((resolve, reject) => {
    const child = spawn(bin, [], {
      env: {
        ...process.env,
        HOME: home,
        CATHEDRAL_DB: db,
        CATHEDRAL_PORT: '0',
        CATHEDRAL_FAKE_LLM: '0',
        CATHEDRAL_STATIC_DIR: 'packages/ui/dist',
        CATHEDRAL_WORKSPACE: workspace,
        CATHEDRAL_PLUGIN_BWRAP: '0',
        OPENCODE_GO_BASE_URL: 'http://127.0.0.1:' + mock.address().port + '/v1',
        OPENCODE_GO_API_KEY: 'fixture-only',
        OPENAI_CODEX_ACCESS_TOKEN: '',
        OPENAI_CODEX_BASE_URL: '',
        SHELL: '/bin/sh',
      },
      stdio: ['ignore', 'pipe', 'pipe'],
    });
    let buffer = '';
    const append = (chunk) => {
      buffer += chunk.toString();
      if (buffer.length > 16384) buffer = buffer.slice(buffer.length - 16384);
    };
    const log = () => buffer;
    const timer = setTimeout(() => {
      child.kill('SIGTERM');
      reject(new Error('daemon start timeout: ' + log()));
    }, 10000);
    child.stdout.on('data', (chunk) => {
      append(chunk);
      const match = buffer.match(/^CATHEDRAL_LISTEN=(http:\/\/[^\s]+)/m);
      if (match) {
        clearTimeout(timer);
        resolve({ child, host: match[1], log });
      }
    });
    child.stderr.on('data', (chunk) => append(chunk));
    child.on('exit', (code) => {
      clearTimeout(timer);
      reject(new Error('daemon exited: ' + code + '\n' + log()));
    });
  });
}

function stopDaemon(child) {
  return new Promise((resolve) => {
    let done = false;
    const finish = () => { if (!done) { done = true; resolve(); } };
    child.removeAllListeners('exit');
    child.on('exit', finish);
    try { child.kill('SIGTERM'); } catch {}
    setTimeout(() => { try { child.kill('SIGKILL'); } catch {} finish(); }, 3000);
  });
}

function fail(message, extra) {
  throw new Error(message + (extra === undefined ? '' : ' ' + JSON.stringify(extra)));
}
function expect(value, message, extra) {
  if (!value) fail(message, extra);
}
function callLog() {
  if (!fs.existsSync(callsFile)) return [];
  return fs.readFileSync(callsFile, 'utf8').split('\n').filter(Boolean).map((line) => {
    try { return JSON.parse(line); } catch { return null; }
  }).filter(Boolean);
}
function alive(pid) {
  try { process.kill(pid, 0); return true; } catch { return false; }
}
async function waitFor(fn, timeoutMs, label) {
  const deadline = Date.now() + timeoutMs;
  for (;;) {
    const value = await fn();
    if (value) return value;
    if (Date.now() >= deadline) fail('timeout waiting for ' + label);
    await new Promise((resolve) => setTimeout(resolve, 50));
  }
}
function decodeBundle(bundle) {
  return JSON.parse(zlib.gunzipSync(Buffer.from(bundle.slice('cath1_'.length), 'base64url')).toString('utf8'));
}

(async () => {
  let daemon = null;
  let ws = null;
  try {
    await new Promise((resolve) => mock.listen(0, '127.0.0.1', resolve));
    daemon = await start();
    const host = daemon.host;

    const json = async (url, init) => {
      const res = await fetch(host + url, init);
      const body = await res.json().catch(() => ({}));
      return { status: res.status, body };
    };
    const post = (url, payload) => json(url, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    });
    const put = (url, payload) => json(url, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    });
    const patch = (url, payload) => json(url, {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    });

    // 1. Disabled discovery still exposes core metadata and declared ports.
    const listed = await json('/api/plugins');
    expect(listed.status === 200, 'plugin discovery', listed);
    const demo = (listed.body.plugins || []).find((plugin) => plugin.id === 'demo-core');
    expect(demo, 'demo-core discovered', listed.body);
    expect(demo.enabled === false, 'core plugin starts disabled', demo);
    expect(demo.has_core === true, 'has_core', demo);
    expect(demo.core_status !== 'running', 'disabled core is not running', demo);
    const ports = (demo.core_ports || []).map((port) => port.port + ':' + port.mode).sort();
    expect(ports.join(',') === 'compactor:override,policy:wrap,tools:wrap', 'core ports discovery', demo.core_ports);

    const projectProvider = listed.body.plugins.find(plugin => plugin.id === 'project-provider');
    expect(projectProvider?.error_text?.includes('global'), 'project provider rejected', projectProvider);
    const toggleProvider = enabled => put('/api/plugins/global-provider', { enabled });
    expect((await toggleProvider(true)).status === 200, 'enable global provider');
    for (let i = 0; i < 2; i++) {
      const { body } = await json('/api/providers');
      const rows = body.providers.filter(row => row.plugin_id === 'global-provider');
      expect(rows.length === 2 && rows.some(row => row.id === 'demo-acp' && row.is_acp), 'ACP registration', rows);
      expect(rows.some(row => row.id === 'demo-llm' && row.name === 'Discovery 1'), 'cached LLM registration', rows);
      expect(!JSON.stringify(rows).includes('private-fixture'), 'provider env is private');
    }
    // Keep this test isolated from real CLI quota probes and credentials.
    const defaults = (await json('/api/providers')).body.providers.filter(row =>
      row.plugin_id?.startsWith('cathedral-provider-'));
    expect(defaults.length === 5, 'default providers owned by builtins', defaults);
    for (const row of defaults) {
      expect((await put('/api/plugins/' + row.plugin_id, { enabled: false })).status === 200, 'disable ' + row.id);
    }
    const remainingProviders = (await json('/api/providers')).body.providers;
    expect(!remainingProviders.some(row => defaults.some(def => def.id === row.id)), 'disabled providers absent', remainingProviders);
    const usage = (await json('/api/providers/usage')).body.providers;
    expect(usage.length === 2 && usage.some(row => row.provider === 'demo-llm' && row.windows[0]?.remaining_percent === 42)
      && usage.some(row => row.provider === 'demo-acp' && row.windows[0]?.remaining_percent === 17), 'plugin quotas', usage);
    await toggleProvider(false);
    expect((await json('/api/providers/usage')).body.providers.length === 0, 'removed quotas evicted');
    for (const row of defaults) {
      expect((await put('/api/plugins/' + row.plugin_id, { enabled: true })).status === 200, 'restore ' + row.id);
    }
    expect(!(await json('/api/providers')).body.providers.some(row => row.plugin_id === 'global-provider'), 'provider removed');

    const proxy = (suffix) => post('/api/plugins/demo-core/api/' + suffix, {});
    const disabledProxy = await proxy('kv-roundtrip');
    expect([404, 409].includes(disabledProxy.status), 'disabled plugin proxy rejected', disabledProxy);

    // 2. Enable.
    const enabled = await put('/api/plugins/demo-core', { enabled: true });
    expect(enabled.status === 200 && enabled.body.enabled === true, 'enable core plugin', enabled);

    // 3. HTTP proxy -> plugin -> kv/set + kv/get. The forwarded path is
    //    '/kv-roundtrip'; the fixture normalizes it but reports it back.
    const roundtrip = await proxy('kv-roundtrip');
    expect(roundtrip.status === 200, 'kv roundtrip through proxy', roundtrip);
    expect(roundtrip.body.value === 'hello-from-demo-core', 'kv value returned', roundtrip.body);
    expect(roundtrip.body.seen_path === '/kv-roundtrip', 'proxy forwards leading slash path', roundtrip.body);

    const statusAfterRpc = await waitFor(async () => {
      const current = await json('/api/plugins');
      const record = (current.body.plugins || []).find((plugin) => plugin.id === 'demo-core');
      return record && record.core_status === 'running' ? record : null;
    }, 5000, 'running core status');
    expect(statusAfterRpc.has_core === true, 'running plugin keeps metadata', statusAfterRpc);

    // 4. ws/emit -> namespaced plugin:<id>:<event> broadcast.
    await new Promise((resolve, reject) => {
      ws = new WebSocket(host.replace('http:', 'ws:') + '/ws');
      const timer = setTimeout(() => reject(new Error('plugin ws event timeout')), 6000);
      ws.onmessage = (event) => {
        const message = JSON.parse(event.data);
        if (message.type !== 'plugin:demo-core:ping') return;
        clearTimeout(timer);
        try {
          expect(message.plugin_id === 'demo-core', 'ws event plugin_id', message);
          expect(message.data && message.data.from === 'demo-core', 'ws event payload', message);
          resolve();
        } catch (err) { reject(err); }
      };
      ws.onerror = () => { clearTimeout(timer); reject(new Error('ws error')); };
      ws.onopen = async () => {
        const emitted = await proxy('emit-ping');
        if (emitted.status !== 200) { clearTimeout(timer); reject(new Error('emit proxy failed: ' + JSON.stringify(emitted))); }
      };
    });
    ws.close();
    ws = null;

    // 5. Real provider turn: mock OpenAI sees the plugin tool spec, asks for
    //    it, the fs_write approval is granted, and the plugin executes.
    const session = await post('/api/sessions', { title: 'Plugin Tools' });
    expect(session.status === 201, 'create session', session);
    const sessionId = session.body.id;
    const chosen = await patch('/api/sessions/' + sessionId, { provider: 'opencode-go', model: 'mock-tool-model', thinking: '' });
    expect(chosen.status === 200, 'select mock provider model', chosen);

    const socket = new WebSocket(host.replace('http:', 'ws:') + '/ws');
    ws = socket;
    await new Promise((resolve, reject) => {
      const timer = setTimeout(() => reject(new Error('approval ws open timeout')), 5000);
      socket.onopen = () => { clearTimeout(timer); resolve(); };
      socket.onerror = () => { clearTimeout(timer); reject(new Error('approval ws error')); };
    });
    const approvalSeen = new Promise((resolve, reject) => {
      const timer = setTimeout(() => { socket.close(); reject(new Error('approval timeout')); }, 12000);
      socket.onmessage = async (event) => {
        const message = JSON.parse(event.data);
        if (message.type !== 'approval_requested' || !message.approval) return;
        clearTimeout(timer);
        try {
          expect(message.approval.tool === 'demo_note', 'approval is for plugin tool', message.approval);
          const resolved = await post('/api/approvals/' + message.approval.id, { allow: true });
          expect(resolved.status === 200, 'approve plugin tool', resolved);
          socket.close();
          ws = null;
          resolve();
        } catch (err) { socket.close(); ws = null; reject(err); }
      };
      socket.onerror = () => { clearTimeout(timer); ws = null; reject(new Error('approval ws error')); };
    });
    const firstTurn = await post('/api/sessions/' + sessionId + '/messages', { content: 'use-plugin-tool now' });
    expect(firstTurn.status === 201, 'plugin tool turn', firstTurn);
    await approvalSeen;
    expect(String(firstTurn.body.assistant_message.content || '').includes('plugin-tool:demo_note:from-agent'), 'plugin tool output fed back to provider', firstTurn.body);
    const firstPayload = mockState.payloads[0];
    const firstNames = (firstPayload.tools || []).map((tool) => tool.function?.name);
    expect(firstNames.includes('demo_note'), 'plugin tool spec exposed to provider', firstNames);
    expect(!firstNames.includes('demo_sneak'), 'tool with undeclared capability is not exposed', firstNames);
    expect(callLog().some((entry) => entry.method === 'tools/call' && entry.params?.tool === 'demo_note'), 'plugin tools/call executed', callLog());

    // A provider call for a tool whose effect is not declared in capabilities
    // must not reach the plugin process. Use a fresh session so the earlier
    // tool result history cannot skip the mocked tool-call step.
    const invalidSession = await post('/api/sessions', { title: 'Plugin Invalid Tool' });
    expect(invalidSession.status === 201, 'create invalid-tool session', invalidSession);
    await patch('/api/sessions/' + invalidSession.body.id, { provider: 'opencode-go', model: 'mock-tool-model', thinking: '' });
    const secondTurn = await post('/api/sessions/' + invalidSession.body.id + '/messages', { content: 'use-invalid-tool now' });
    expect(secondTurn.status === 201, 'invalid tool turn handled', secondTurn);
    expect(!callLog().some((entry) => entry.method === 'tools/call' && entry.params?.tool === 'demo_sneak'), 'undeclared tool never executed', callLog());
    const lastPayload = mockState.payloads[mockState.payloads.length - 1];
    const lastNames = (lastPayload.tools || []).map((tool) => tool.function?.name);
    expect(!lastNames.includes('demo_sneak'), 'undeclared tool stays hidden on later turns', lastNames);

    // 6. policy wrap: hardens ask/allow to deny, and fail-closed on crash/hang.
    const blocked = await post('/api/tools/run', {
      session_id: sessionId,
      tool: 'write',
      args: { path: '.demo-core-blocked.txt', content: 'must not land' },
    });
    expect(blocked.status === 403, 'policy wrap blocks write', blocked);
    expect(String(blocked.body.error || '').includes('demo-core policy blocked write'), 'policy reason surfaced', blocked.body);
    expect(!fs.existsSync(path.join(workspace, '.demo-core-blocked.txt')), 'blocked write did not land');

    const crashed = await post('/api/tools/run', {
      session_id: sessionId,
      tool: 'read',
      args: { path: 'crashme' },
    });
    expect(crashed.status === 403, 'crashed policy plugin fails closed', crashed);
    const healthAfterCrash = await json('/api/health');
    expect(healthAfterCrash.status === 200, 'daemon survives policy crash', healthAfterCrash);

    const hung = await post('/api/tools/run', {
      session_id: sessionId,
      tool: 'read',
      args: { path: 'hangme' },
    });
    expect(hung.status === 403, 'timed-out policy plugin fails closed', hung);
    const healthAfterHang = await json('/api/health');
    expect(healthAfterHang.status === 200, 'daemon survives policy timeout', healthAfterHang);

    // 7. compactor override persists the plugin summary in the session.
    const compactSession = await post('/api/sessions', { title: 'Plugin Compactor' });
    expect(compactSession.status === 201, 'create compact session', compactSession);
    const compactId = compactSession.body.id;
    await patch('/api/sessions/' + compactId, { provider: 'opencode-go', model: 'mock-tool-model', thinking: '' });
    for (const text of ['one', 'two', 'three', 'four']) {
      const sent = await post('/api/sessions/' + compactId + '/messages', { content: text });
      expect(sent.status === 201, 'seed compact session message', sent);
    }
    const compact = await post('/api/sessions/' + compactId + '/compact', {});
    expect(compact.status === 200, 'compactor override returns a summary', compact);
    expect(String(compact.body.summary || '').includes('demo-core summary:'), 'summary marker in compact response', compact.body);
    const compacted = await waitFor(async () => {
      const context = await json('/api/sessions/' + compactId + '/context');
      return context.status === 200 && String(context.body.summary || '').includes('demo-core summary:') ? context.body : null;
    }, 10000, 'plugin compactor summary persisted');
    expect(compacted.compacted_count > 0, 'compactor covered messages', compacted);

    // 8. plugin_kv export/import.
    const seeded = await proxy('kv-seed');
    expect(seeded.status === 200, 'seed kv', seeded);
    const sanitized = await json('/api/config/export?include_secrets=0');
    expect(sanitized.status === 200, 'sanitized export', sanitized);
    const sanitizedPayload = decodeBundle(sanitized.body.bundle);
    expect(Array.isArray(sanitizedPayload.plugin_states), 'export carries plugin_states', sanitizedPayload);
    expect(sanitizedPayload.plugin_states.some((state) => state.plugin_id === 'demo-core' && state.enabled === true), 'enabled state exported', sanitizedPayload.plugin_states);
    expect(Array.isArray(sanitizedPayload.plugin_kv), 'export carries plugin_kv', sanitizedPayload);
    expect(sanitizedPayload.plugin_kv.some((row) => row.key === 'theme' && row.value === 'moss'), 'public kv exported', sanitizedPayload.plugin_kv);
    expect(!sanitizedPayload.plugin_kv.some((row) => String(row.key).includes('token')), 'secret kv sanitized', sanitizedPayload.plugin_kv);

    const full = await json('/api/config/export?include_secrets=1');
    expect(full.status === 200, 'full export', full);
    const fullPayload = decodeBundle(full.body.bundle);
    expect(fullPayload.plugin_kv.some((row) => row.key === 'api_token' && row.value === 's3cr3t-token'), 'full export keeps secret kv', fullPayload.plugin_kv);

    const mutated = await proxy('kv-put?key=api_token&value=mutated-after-export');
    expect(mutated.status === 200, 'mutate kv after export', mutated);
    const changed = await proxy('kv-read?key=api_token');
    expect(changed.status === 200 && changed.body.value === 'mutated-after-export', 'kv mutation landed before import', changed.body);

    const disabled = await put('/api/plugins/demo-core', { enabled: false });
    expect(disabled.status === 200 && disabled.body.enabled === false, 'disable before import', disabled);
    const imported = await post('/api/config/import', { bundle: full.body.bundle });
    expect(imported.status === 200, 'import full bundle', imported);
    const afterImport = await json('/api/plugins');
    const restored = (afterImport.body.plugins || []).find((plugin) => plugin.id === 'demo-core');
    expect(restored && restored.enabled === true, 'import restores plugin state', restored);
    const token = await proxy('kv-read?key=api_token');
    expect(token.status === 200 && token.body.value === 's3cr3t-token', 'import restores kv rows', token.body);

    const legacyPayload = { version: 1, default_model: '', theme: 'blooming-dark', roles: [], settings: {}, secrets: {} };
    const legacyBundle = 'cath1_' + zlib.gzipSync(Buffer.from(JSON.stringify(legacyPayload))).toString('base64url');
    const legacyImport = await post('/api/config/import', { bundle: legacyBundle });
    expect(legacyImport.status === 200, 'legacy cath1 without plugin fields imports', legacyImport);
    const afterLegacy = await json('/api/plugins');
    const legacyState = (afterLegacy.body.plugins || []).find((plugin) => plugin.id === 'demo-core');
    expect(legacyState && legacyState.enabled === true, 'legacy import leaves plugin state intact', legacyState);

    // 9. Disabling the plugin reaps the child process.
    const restarted = await proxy('kv-roundtrip');
    expect(restarted.status === 200, 'restart plugin process before reap', restarted);
    const pid = await waitFor(() => fs.existsSync(pidFile) ? Number(fs.readFileSync(pidFile, 'utf8').trim()) : 0, 5000, 'plugin pid file');
    expect(pid > 0 && alive(pid), 'plugin process alive', pid);
    const stopped = await put('/api/plugins/demo-core', { enabled: false });
    expect(stopped.status === 200 && stopped.body.enabled === false, 'disable plugin', stopped);
    await waitFor(() => !alive(pid), 8000, 'plugin process reaped');
    const finalList = await json('/api/plugins');
    const finalRecord = (finalList.body.plugins || []).find((plugin) => plugin.id === 'demo-core');
    expect(finalRecord && finalRecord.core_status === 'stopped' && finalRecord.enabled === false, 'disabled core reports stopped', finalRecord);

    // 10. context_builder wrap + agent_loop override must assemble the wrapped
    // system prompt without crossing the Flick Layer ABI.
    const turnEnabled = await put('/api/plugins/demo-turn', { enabled: true });
    expect(turnEnabled.status === 200 && turnEnabled.body.enabled === true, 'enable demo-turn', turnEnabled);
    const turnSession = await post('/api/sessions', { title: 'Plugin Turn' });
    expect(turnSession.status === 201, 'create demo-turn session', turnSession);
    const turnId = turnSession.body.id;
    await patch('/api/sessions/' + turnId, { provider: 'opencode-go', model: 'mock-tool-model', thinking: '' });
    const turn = await post('/api/sessions/' + turnId + '/messages', { content: 'run demo-turn' });
    expect(turn.status === 201, 'agent_loop override turn', turn);
    expect(String(turn.body.assistant_message.content || '').includes('agent-loop:demo-turn:CTX-BLOCK-DEMO-TURN'), 'agent_loop saw wrapped prompt and injected block', turn.body);
    const turnContext = await json('/api/sessions/' + turnId + '/context');
    expect(turnContext.status === 200 && (turnContext.body.extra_blocks || []).some((block) => block.content === 'CTX-BLOCK-DEMO-TURN'), 'context inspector exposes injected block', turnContext.body);

    console.log('Plugin core ok: disabled discovery + ports, enable, HTTP proxy kv round-trip, ws/emit namespace, provider tool spec/approval/execution, undeclared tool hidden+unexecuted, policy wrap deny, crash/timeout fail-closed, compactor summary persisted, sanitized/full export + import, legacy cath1, disable reaps process, context_builder wrap + agent_loop override');
  } catch (error) {
    console.error('PLUGIN CORE FAIL:', error);
    if (daemon) console.error('--- daemon log tail ---\n' + daemon.log());
    process.exitCode = 1;
  } finally {
    if (ws) { try { ws.close(); } catch {} }
    if (daemon) await stopDaemon(daemon.child);
    try { mock.close(); } catch {}
    for (const dir of [workspace, home]) {
      try { fs.rmSync(dir, { recursive: true, force: true }); } catch {}
    }
  }
})();
