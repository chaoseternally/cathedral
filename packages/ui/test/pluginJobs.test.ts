import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { register } from 'node:module';
import test from 'node:test';
import { shallowRef } from 'vue';
import type { PluginAskRequest, PluginJob } from '../src/types.ts';

// The sources use bundler-style extensionless imports; register a resolve
// hook before importing them so plain `node --test` can load the sources.
register('./ts-extension-hooks.mjs', import.meta.url);
const {
  dequeuePluginAsk,
  enqueuePluginAsk,
  isPluginJobActive,
  pluginAskConfirmValue,
  pluginAskFromEvent,
  pluginJobDurationLabel,
  pluginJobProgress,
  pluginJobProgressLabel,
  sortPluginJobs,
  upsertPluginJob,
} = await import('../src/pluginJobs.ts');
const { usePluginJobs } = await import('../src/composables/usePluginJobs.ts');
const { useLiveFeed } = await import('../src/composables/useLiveFeed.ts');

const originalFetch = globalThis.fetch;

function job(patch: Partial<PluginJob> = {}): PluginJob {
  return {
    id: 'job_1',
    job_id: 'job_1',
    plugin_id: 'demo-plugin',
    project_id: 'proj_1',
    title: 'Index workspace',
    detail: '',
    status: 'running',
    progress: 10,
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z',
    started_at: '2026-01-01T00:00:00Z',
    duration_ms: 0,
    ...patch,
  };
}

function ask(patch: Partial<PluginAskRequest> = {}): PluginAskRequest {
  return {
    ask_id: 'ask_1',
    plugin_id: 'demo-plugin',
    title: 'Proceed?',
    message: 'Continue?',
    kind: 'confirm',
    options: [],
    default_value: '',
    ...patch,
  };
}

function jsonResponse(payload: unknown): Response {
  return {
    ok: true,
    status: 200,
    json: async () => payload,
    text: async () => JSON.stringify(payload),
  } as Response;
}

function mockFetch(handler: (url: string, init?: RequestInit) => unknown) {
  globalThis.fetch = (async (input: string | URL | Request, init?: RequestInit) => {
    const url = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url;
    return jsonResponse(handler(url, init));
  }) as typeof fetch;
}

test.afterEach(() => {
  globalThis.fetch = originalFetch;
});

test('plugin job helpers: activity, progress and duration', () => {
  assert.equal(isPluginJobActive('running'), true);
  assert.equal(isPluginJobActive('queued'), true);
  assert.equal(isPluginJobActive('done'), false);
  assert.equal(isPluginJobActive('failed'), false);
  assert.equal(isPluginJobActive('cancelled'), false);

  assert.equal(pluginJobProgress(job({ progress: 42 })), 42);
  assert.equal(pluginJobProgress(job({ progress: 0.5 })), 50, 'fraction scales to a percentage');
  assert.equal(pluginJobProgress(job({ progress: 150 })), 100, 'clamped at 100');
  assert.equal(pluginJobProgressLabel(job({ progress: 0.25 })), '25%');

  const done = job({ status: 'done', finished_at: '2026-01-01T00:00:06Z' });
  const now = Date.parse('2026-01-01T00:00:10Z');
  assert.equal(pluginJobDurationLabel(done, now), '6.0s');
  assert.equal(pluginJobDurationLabel(job(), now), '10s');
});

test('sortPluginJobs puts active runs first then newest finished', () => {
  const sorted = sortPluginJobs([
    job({ id: 'done-old', job_id: 'done-old', status: 'done', finished_at: '2026-01-01T00:01:00Z' }),
    job({ id: 'queued', job_id: 'queued', status: 'queued' }),
    job({ id: 'running', job_id: 'running', status: 'running' }),
    job({ id: 'done-new', job_id: 'done-new', status: 'failed', finished_at: '2026-01-01T00:02:00Z' }),
  ]);
  assert.deepEqual(
    sorted.map((entry) => entry.id),
    ['running', 'queued', 'done-new', 'done-old'],
  );
});

test('upsertPluginJob replaces by id and fills job_id', () => {
  const first = upsertPluginJob([], job());
  const settled = job({ status: 'done', progress: 100, finished_at: '2026-01-01T00:03:00Z' });
  const second = upsertPluginJob(first, settled);
  assert.equal(second.length, 1, 'settled frame replaces, not duplicates');
  assert.equal(second[0]?.status, 'done');

  const withoutJobId = { ...job({ id: 'job_2' }), job_id: '' };
  const third = upsertPluginJob(second, withoutJobId);
  assert.equal(third.find((entry) => entry.id === 'job_2')?.job_id, 'job_2');
  assert.deepEqual(upsertPluginJob(second, job({ id: '' })), second, 'id-less frames are ignored');
});

test('pluginAskFromEvent shapes confirm, text and select asks', () => {
  const confirm = pluginAskFromEvent({
    type: 'plugin_ask_requested',
    ask_id: 'ask_1',
    plugin_id: 'demo-plugin',
    title: 'Proceed?',
    message: 'Continue?',
  });
  assert.deepEqual(confirm, {
    ask_id: 'ask_1',
    plugin_id: 'demo-plugin',
    project_id: undefined,
    title: 'Proceed?',
    message: 'Continue?',
    kind: 'confirm',
    options: [],
    default_value: '',
    timeout_ms: undefined,
  });
  assert.equal(pluginAskConfirmValue(confirm!), 'true');
  assert.equal(pluginAskConfirmValue(ask({ default_value: 'yes' })), 'yes');

  const selected = pluginAskFromEvent({
    type: 'plugin_ask_requested',
    ask_id: 'ask_2',
    plugin_id: 'demo-plugin',
    title: 'Pick',
    kind: 'select',
    options: ['a', ' ', 'b'],
    default_value: 'missing',
  });
  assert.equal(selected?.kind, 'select');
  assert.deepEqual(selected?.options, ['a', 'b'], 'blank options are dropped');
  assert.equal(selected?.default_value, 'a', 'unknown default falls back to the first option');

  assert.equal(pluginAskFromEvent({ type: 'plugin_ask_requested' }), null, 'no ask id, no ask');
  assert.equal(
    pluginAskFromEvent({ type: 'plugin_ask_requested', ask_id: 'ask_3', kind: 'select', options: [] }),
    null,
    'select without options cannot be answered',
  );
});

test('ask queue is FIFO and deduplicates by ask_id', () => {
  const first = ask();
  const second = ask({ ask_id: 'ask_2', title: 'Second' });
  const queued = enqueuePluginAsk(enqueuePluginAsk([], first), second);
  assert.deepEqual(
    queued.map((entry) => entry.ask_id),
    ['ask_1', 'ask_2'],
  );
  assert.deepEqual(enqueuePluginAsk(queued, first), queued, 'duplicate ask is ignored');
  assert.deepEqual(
    dequeuePluginAsk(queued, 'ask_1').map((entry) => entry.ask_id),
    ['ask_2'],
  );
});

test('useLiveFeed routes plugin job and ask frames to their sinks', () => {
  const jobs: PluginJob[] = [];
  const requested: PluginAskRequest[] = [];
  const resolved: string[] = [];
  const feed = useLiveFeed({
    showNotice: () => {},
    streamingBySession: shallowRef({}),
    approvals: shallowRef([]),
    setApprovalEntries: () => {},
    refreshApprovals: () => {},
    applySubagentTask: () => {},
    applyAcpChild: () => {},
    applyAcpCommands: () => {},
    setMessages: () => {},
    applyServerMessage: () => {},
    refreshSessionContext: async () => {},
    onPluginJobUpdated: (next) => jobs.push(next),
    onPluginAskRequested: (next) => requested.push(next),
    onPluginAskResolved: (next) => resolved.push(next),
  });
  const live = job();
  feed.handle({ type: 'plugin_job_updated', plugin_job: live });
  feed.handle({ type: 'plugin_job_updated' });
  feed.handle({
    type: 'plugin_ask_requested',
    ask_id: 'ask_1',
    plugin_id: 'demo-plugin',
    title: 'Proceed?',
    kind: 'text',
  });
  feed.handle({ type: 'plugin_ask_resolved', ask_id: 'ask_1' });
  assert.deepEqual(jobs, [live]);
  assert.equal(requested.length, 1);
  assert.equal(requested[0]?.kind, 'text');
  assert.deepEqual(resolved, ['ask_1']);
});

test('usePluginJobs loads, cancels jobs and resolves asks over HTTP', async () => {
  const calls: Array<{ url: string; body?: unknown }> = [];
  mockFetch((url, init) => {
    calls.push({ url, body: init?.body ? JSON.parse(String(init.body)) : undefined });
    if (url === '/api/plugin-jobs') {
      return {
        jobs: [
          job({ id: 'job_done', job_id: 'job_done', status: 'done', finished_at: '2026-01-01T00:01:00Z' }),
          job(),
        ],
      };
    }
    if (url === '/api/plugin-jobs/job_1/cancel') {
      return { ok: true, job: job({ status: 'cancelled', progress: 10 }) };
    }
    if (url === '/api/plugin-asks/ask_1') return { answered: true, cancelled: false, value: 'Ada' };
    if (url === '/api/plugin-asks/ask_2') return { answered: false, cancelled: true, value: '' };
    throw new Error(`unexpected ${url}`);
  });

  const notices: string[] = [];
  const state = usePluginJobs({ showNotice: (text) => notices.push(text) });

  await state.loadPluginJobs();
  assert.deepEqual(
    state.pluginJobs.value.map((entry) => entry.id),
    ['job_1', 'job_done'],
    'running job sorts ahead of the finished one',
  );

  await state.cancelPluginJob('job_1');
  assert.equal(state.pluginJobs.value.find((entry) => entry.id === 'job_1')?.status, 'cancelled');

  state.applyPluginJob(job({ id: 'job_2', job_id: 'job_2', title: 'Live update' }));
  assert.equal(state.pluginJobs.value.some((entry) => entry.id === 'job_2'), true);

  state.applyPluginAskRequested(ask({ kind: 'text', title: 'Name?' }));
  state.applyPluginAskRequested(ask({ ask_id: 'ask_2', title: 'Sure?' }));
  assert.equal(state.pendingPluginAsk.value?.ask_id, 'ask_1', 'modal answers the queue head first');

  assert.equal(await state.resolvePluginAsk({ value: 'Ada' }), true);
  assert.equal(state.pendingPluginAsk.value?.ask_id, 'ask_2');

  // The daemon already settled the second ask (timeout): the failure is a
  // notice, and the local queue still advances.
  state.applyPluginAskResolved('ask_2');
  assert.equal(state.pendingPluginAsk.value, null);
  assert.equal(await state.resolvePluginAsk({ cancelled: true }), false, 'nothing pending to resolve');

  assert.deepEqual(notices, []);
  assert.deepEqual(
    calls.map((call) => call.url),
    ['/api/plugin-jobs', '/api/plugin-jobs/job_1/cancel', '/api/plugin-asks/ask_1'],
  );
  assert.deepEqual(calls[2]?.body, { value: 'Ada' });
});

test('PluginAskModal and the jobs surface wire the ask and job stores', () => {
  const modal = readFileSync(new URL('../src/components/PluginAskModal.vue', import.meta.url), 'utf8');
  assert.match(modal, /CatModal/);
  assert.match(modal, /pendingPluginAsk/);
  assert.match(modal, /resolvePluginAsk/);
  assert.match(modal, /kind === 'text'/);
  assert.match(modal, /kind === 'select'/);
  assert.match(modal, /pluginAskConfirmValue/);
  assert.match(modal, /t\('cancel'\)/);

  const app = readFileSync(new URL('../src/App.vue', import.meta.url), 'utf8');
  assert.match(app, /PluginAskModal/);

  const monitor = readFileSync(new URL('../src/components/SubagentMonitor.vue', import.meta.url), 'utf8');
  assert.match(monitor, /t\('pluginJobs'\)/);
  assert.match(monitor, /pluginJobProgressLabel/);
  assert.match(monitor, /pluginJobDurationLabel/);
  assert.match(monitor, /cancelPluginJob/);
  assert.match(monitor, /t\('stopTask'\)/);
});
