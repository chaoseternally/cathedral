import { spawn } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';

const bin = process.argv[2];
if (!bin) {
  console.error('usage: node plugins.mjs <flick-main>');
  process.exit(1);
}

const workspace = fs.mkdtempSync(path.join(os.tmpdir(), 'cathedral-plugins-'));
const secondWorkspace = fs.mkdtempSync(path.join(os.tmpdir(), 'cathedral-plugins-b-'));
const db = path.join(workspace, 'cathedral.db');
const pluginRoot = path.join(workspace, '.cathedral', 'plugins');
const secondPluginRoot = path.join(secondWorkspace, '.cathedral', 'plugins');

function write(file, content) {
  fs.mkdirSync(path.dirname(file), { recursive: true });
  fs.writeFileSync(file, content);
}

write(
  path.join(pluginRoot, 'demo-ui', 'plugin.json'),
  JSON.stringify({
    id: 'demo-ui',
    name: 'Demo UI',
    version: '0.1.0',
    api_version: 1,
    capabilities: ['ui_slot'],
    contributes: {
      prompts_dir: './prompts',
      ui: { entry: './ui/entry.js', styles: ['./ui/style.css'] },
    },
  }),
);
write(
  path.join(pluginRoot, 'demo-ui', 'ui', 'entry.js'),
  'export function activate() {}\nexport function deactivate() {}\n',
);
write(path.join(pluginRoot, 'demo-ui', 'ui', 'style.css'), '.demo { color: inherit; }\n');
write(
  path.join(pluginRoot, 'demo-ui', 'prompts', 'review.md'),
  '---\nname: review\ndescription: Review a diff\n---\nPlease review $1 with $@\n',
);
write(
  path.join(pluginRoot, 'bad-ui', 'plugin.json'),
  JSON.stringify({ id: 'bad-ui', name: 'Bad UI', api_version: 2 }),
);
write(
  path.join(secondPluginRoot, 'demo-ui', 'plugin.json'),
  JSON.stringify({
    id: 'demo-ui',
    name: 'Second Demo',
    version: '0.1.0',
    api_version: 1,
    contributes: { ui: { entry: './ui/entry.js' } },
  }),
);
write(
  path.join(secondPluginRoot, 'demo-ui', 'ui', 'entry.js'),
  'export function activate() { return "second"; }\n',
);

function start() {
  return new Promise((resolve, reject) => {
    const child = spawn(bin, [], {
      env: {
        ...process.env,
        CATHEDRAL_DB: db,
        CATHEDRAL_PORT: '0',
        CATHEDRAL_FAKE_LLM: '1',
        CATHEDRAL_STATIC_DIR: 'packages/ui/dist',
        CATHEDRAL_WORKSPACE: workspace,
        SHELL: '/bin/sh',
      },
      stdio: ['ignore', 'pipe', 'pipe'],
    });
    let buf = '';
    const timer = setTimeout(() => {
      child.kill('SIGTERM');
      reject(new Error('daemon start timeout: ' + buf));
    }, 8000);
    child.stdout.on('data', (chunk) => {
      buf += chunk.toString();
      const match = buf.match(/^CATHEDRAL_LISTEN=(http:\/\/[^\s]+)/m);
      if (match) {
        clearTimeout(timer);
        resolve({ child, host: match[1] });
      }
    });
    child.stderr.on('data', (chunk) => {
      buf += chunk.toString();
    });
  });
}

function stop(child) {
  return new Promise((resolve) => {
    let done = false;
    const finish = () => {
      if (!done) {
        done = true;
        resolve();
      }
    };
    child.on('exit', finish);
    child.kill('SIGTERM');
    setTimeout(() => {
      try {
        child.kill('SIGKILL');
      } catch {}
      finish();
    }, 3000);
  });
}

function fail(message, extra) {
  console.error('PLUGINS FAIL:', message, extra === undefined ? '' : JSON.stringify(extra));
  process.exit(1);
}

(async () => {
  let daemon = null;
  try {
    daemon = await start();
    const host = daemon.host;
    const json = async (url, init) => {
      const res = await fetch(host + url, init);
      const body = await res.json().catch(() => ({}));
      return { status: res.status, body, headers: res.headers };
    };
    const put = (url, payload) =>
      json(url, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload),
      });

    const listed = await json('/api/plugins');
    const demo = (listed.body.plugins || []).find((plugin) => plugin.id === 'demo-ui');
    if (listed.status !== 200 || !demo) fail('demo-ui not discovered', listed);
    if (demo.enabled !== false) fail('new plugin must start disabled', demo);
    if (demo.source !== 'project') fail('project source not reported', demo);
    if (demo.entry_url !== '/api/plugins/demo-ui/ui/entry.js') fail('entry_url shape', demo);
    const bad = (listed.body.plugins || []).find((plugin) => plugin.id === 'bad-ui');
    if (!bad || !bad.error_text || bad.enabled !== false) fail('bad api_version not reported', bad);

    const badToggle = await put('/api/plugins/bad-ui', { enabled: true });
    if (badToggle.status !== 400) fail('invalid plugin accepted', badToggle);

    const enabled = await put('/api/plugins/demo-ui', { enabled: true });
    if (enabled.status !== 200 || enabled.body.enabled !== true) fail('enable failed', enabled);

    const asset = await fetch(host + '/api/plugins/demo-ui/ui/entry.js');
    const assetText = await asset.text();
    if (asset.status !== 200) fail('asset not served', asset.status);
    if ((asset.headers.get('content-type') || '') !== 'application/javascript; charset=utf-8') {
      fail('asset content-type', asset.headers.get('content-type'));
    }
    if ((asset.headers.get('cache-control') || '') !== 'no-store') {
      fail('asset cache-control', asset.headers.get('cache-control'));
    }
    if (!assetText.includes('export function activate')) fail('asset body', assetText);

    const openProject = async (root, label) => {
      const opened = await json('/api/projects/open', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ path: root }),
      });
      if (opened.status !== 200 || !opened.body.id) fail(label + ' open failed', opened);
      return opened.body.id;
    };
    const projectA = await openProject(workspace, 'project A');
    const projectB = await openProject(secondWorkspace, 'project B');
    const scoped = await json('/api/plugins?project_id=' + encodeURIComponent(projectA));
    const scopedDemo = (scoped.body.plugins || []).find((plugin) => plugin.id === 'demo-ui');
    const scopedEntry = `/api/projects/${projectA}/plugins/demo-ui/ui/entry.js`;
    if (!scopedDemo || scopedDemo.entry_url !== scopedEntry) {
      fail('project-scoped entry_url', scopedDemo);
    }
    const scopedAsset = await fetch(host + scopedEntry);
    if (scopedAsset.status !== 200 || !(await scopedAsset.text()).includes('export function activate')) {
      fail('project-scoped asset not served', scopedAsset.status);
    }
    const secondAssetUrl = `/api/projects/${projectB}/plugins/demo-ui/ui/entry.js`;
    const secondAsset = await fetch(host + secondAssetUrl);
    if (secondAsset.status !== 200 || !(await secondAsset.text()).includes('second')) {
      fail('second project asset not isolated', secondAsset.status);
    }

    for (const attack of [
      '/api/plugins/demo-ui/ui/%2e%2e%2f%2e%2e%2fetc%2fpasswd',
      '/api/plugins/demo-ui/ui/..%2f..%2fetc%2fpasswd',
      '/api/plugins/demo-ui/assets/..%2f..%2fplugin.json',
      `/api/projects/${projectA}/plugins/demo-ui/ui/%2e%2e%2f%2e%2e%2fetc%2fpasswd`,
    ]) {
      const res = await fetch(host + attack);
      if (![400, 403, 404].includes(res.status)) {
        fail('path traversal accepted', { attack, status: res.status, body: await res.text() });
      }
    }

    const prompts = await json('/api/plugins/cathedral-prompts/api/prompts');
    const review = (prompts.body.prompts || []).find((prompt) => prompt.name === 'review');
    if (prompts.status !== 200 || !review) fail('plugin prompt not discovered', prompts.body);
    if (review.source !== 'plugin:demo-ui') fail('plugin prompt source', review);

    const expanded = await json('/api/plugins/cathedral-prompts/api/prompts/review/expand', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ args: '"src/a.js" --all' }),
    });
    if (expanded.status !== 200 || expanded.body.name !== 'review') fail('expand failed', expanded);
    if (!expanded.body.text.includes('src/a.js') || !expanded.body.text.includes('--all')) {
      fail('expanded text', expanded.body);
    }

    const disabled = await put('/api/plugins/demo-ui', { enabled: false });
    if (disabled.status !== 200 || disabled.body.enabled !== false) fail('disable failed', disabled);
    const promptsAfter = await json('/api/plugins/cathedral-prompts/api/prompts');
    if ((promptsAfter.body.prompts || []).some((prompt) => prompt.name === 'review')) {
      fail('disabled plugin prompt still listed', promptsAfter.body);
    }

    console.log(
      'Plugins ok: project discovery (disabled by default), invalid api_version, enable/disable, project-scoped assets, MIME + no-store, traversal rejected, plugin prompt discovery + expansion',
    );
    await stop(daemon.child);
    daemon = null;
    process.exit(0);
  } catch (error) {
    if (daemon) await stop(daemon.child);
    console.error('PLUGINS FAIL:', error);
    process.exit(1);
  } finally {
    for (const dir of [workspace, secondWorkspace]) {
      try {
        fs.rmSync(dir, { recursive: true, force: true });
      } catch {}
    }
  }
})();
