import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';

const root = path.resolve(import.meta.dirname, '..');

function walk(dir, extFilter) {
  const out = [];
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    if (entry.name === 'node_modules' || entry.name === 'dist' || entry.name === '.flick') continue;
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) {
      out.push(...walk(full, extFilter));
    } else if (!extFilter || extFilter(full)) {
      out.push(full);
    }
  }
  return out;
}

test('UI avoids backdrop-filter blur (ThinkPad T440 budget)', () => {
  const files = walk(path.join(root, 'packages/ui/src'), (f) => /\.(css|vue)$/.test(f));
  for (const file of files) {
    const text = fs.readFileSync(file, 'utf8');
    assert.equal(/backdrop-filter\s*:/i.test(text), false, `backdrop-filter found in ${path.relative(root, file)}`);
  }
});

test('UI package.json excludes heavy runtime dependencies (electron, monaco-editor)', () => {
  const pkg = JSON.parse(fs.readFileSync(path.join(root, 'packages/ui/package.json'), 'utf8'));
  const allDeps = { ...pkg.dependencies, ...pkg.devDependencies };
  for (const banned of ['electron', 'monaco-editor']) {
    assert.equal(banned in allDeps, false, `Banned dependency ${banned} in packages/ui/package.json`);
  }
});

test('tokens.css defines identical --ds-* token sets for blooming-dark and blooming-light', () => {
  const css = fs.readFileSync(path.join(root, 'packages/ui/src/ui/tokens.css'), 'utf8');
  const darkMatch = css.match(/\[data-theme="blooming-dark"\]\s*\{([\s\S]*?)\n\}/);
  const lightMatch = css.match(/\[data-theme="blooming-light"\]\s*\{([\s\S]*?)\n\}/);
  assert.ok(darkMatch, 'blooming-dark block missing in tokens.css');
  assert.ok(lightMatch, 'blooming-light block missing in tokens.css');
  const extract = (block) => [...new Set([...block.matchAll(/(--ds-[a-z0-9-]+)\s*:/g)].map((m) => m[1]))].sort();
  assert.deepEqual(extract(darkMatch[1]), extract(lightMatch[1]));
});

test('DesignSystemPage allIcons matches CatIconName union in CatIcon.vue', () => {
  const catIcon = fs.readFileSync(path.join(root, 'packages/ui/src/ui/CatIcon.vue'), 'utf8');
  const typeBlock = catIcon.match(/export type CatIconName =([\s\S]*?);/);
  assert.ok(typeBlock, 'CatIconName union not found');
  const definedIcons = [...typeBlock[1].matchAll(/'([a-z0-9-]+)'/g)].map((m) => m[1]).sort();

  const dsPage = fs.readFileSync(path.join(root, 'packages/ui/src/design-system/DesignSystemPage.vue'), 'utf8');
  const listBlock = dsPage.match(/const allIcons:\s*CatIconName\[\]\s*=\s*\[([\s\S]*?)\];/);
  assert.ok(listBlock, 'allIcons array not found in DesignSystemPage.vue');
  const listedIcons = [...listBlock[1].matchAll(/'([a-z0-9-]+)'/g)].map((m) => m[1]).sort();

  assert.deepEqual(listedIcons, definedIcons);
});

test('tests/ never run git config user.name or user.email', () => {
  const self = path.resolve(import.meta.filename);
  const files = walk(path.join(root, 'tests'), (f) => f !== self && /\.(sh|mjs|js|ts|hurl)$/.test(f));
  for (const file of files) {
    const text = fs.readFileSync(file, 'utf8');
    assert.equal(/git\s+config\s+user\.(name|email)/.test(text), false, `git config user.* in ${path.relative(root, file)}`);
  }
});

test('packages/ui/src/types.ts imports shared contract types instead of redeclaring them', () => {
  const typesTs = fs.readFileSync(path.join(root, 'packages/ui/src/types.ts'), 'utf8');
  assert.match(typesTs, /from '\.\.\/\.flick\/contract\/Cathedral\/Contract\.js'/);
  for (const shared of ['Approval', 'AttachmentKind', 'EffectKind', 'PermissionLevel', 'PolicyProfile']) {
    assert.equal(
      new RegExp(`export (type|interface) ${shared}\\b`).test(typesTs),
      false,
      `${shared} must be imported from Contract.js, not redeclared in types.ts`,
    );
  }
});

test('Core modules do not expand direct Ffi.<fn> calls outside Adapters', () => {
  const coreRoot = path.join(root, 'packages/core/src/Cathedral/Core');
  const exempt = new Set(['Ffi.fl', 'AppLayer.fl', 'Main.fl', 'Storage/Db.fl']);
  const ratchet = {
    'AgentRun.fl': 2,
    'Api/Attachments.fl': 2,
    'Api/Config.fl': 1,
    'Api/Crons.fl': 2,
    'Api/Health.fl': 1,
    'Api/Hooks.fl': 1,
    'Api/Mcp.fl': 1,
    'Api/Plugins.fl': 1,
    'Api/Roles.fl': 1,
    'Api/SessionBranches.fl': 2,
    'Api/SessionBtw.fl': 10,
    'Api/SessionCheckpoints.fl': 4,
    'Api/SessionContext.fl': 3,
    'Api/SessionFork.fl': 4,
    'Api/SessionQueue.fl': 1,
    'Api/SessionTurn.fl': 18,
    'Api/SessionWidgetRepair.fl': 5,
    'Api/SessionWorktree.fl': 3,
    'Api/Sessions.fl': 7,
    'Api/Settings.fl': 1,
    'Api/Subagents.fl': 3,
    'Api/TerminalConfig.fl': 1,
    'Api/Terminals.fl': 1,
    'ContextResolver.fl': 1,
    'CoreToolsPlugin.fl': 2,
    'HookEvaluate.fl': 2,
    'HooksPlugin.fl': 2,
    'HooksRuntime.fl': 1,
    'HttpTransport.fl': 1,
    'PluginSessionPorts.fl': 2,
    'Storage/Bundle.fl': 2,
    'Storage/Hooks.fl': 1,
    'Storage/Messages.fl': 1,
    'Storage/Projects.fl': 3,
    'Storage/SessionQueue.fl': 2,
    'Storage/Sessions.fl': 1,
    'Storage/Settings.fl': 1,
    'SubagentsPlugin.fl': 2,
  };
  for (const file of walk(coreRoot, (f) => f.endsWith('.fl'))) {
    const rel = path.relative(coreRoot, file).replaceAll('\\', '/');
    if (rel.startsWith('Adapters/') || exempt.has(rel)) continue;
    const text = fs.readFileSync(file, 'utf8');
    const calls = [...text.matchAll(/\bFfi\.([a-z][a-z0-9_]*)/g)].length;
    const maxAllowed = ratchet[rel] ?? 0;
    assert.ok(
      calls <= maxAllowed,
      `${rel} has ${calls} direct Ffi.<fn> calls (ratchet max ${maxAllowed}); route through Adapters/* service + Layer`,
    );
  }
});
