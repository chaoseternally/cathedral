import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { register } from 'node:module';
import test from 'node:test';
import { ref, shallowRef } from 'vue';
import type { CronJob, CronRun } from '../src/types.ts';

// The sources use bundler-style extensionless imports; register a resolve
// hook before importing them so plain `node --test` can load the sources.
register('./ts-extension-hooks.mjs', import.meta.url);
const { applyCronRunUpdated, cronStatusTone, relativeTime, resolveCronRunParts, workspaceBasename } =
  await import('../src/crons.ts');
const { useCrons } = await import('../src/composables/useCrons.ts');
const { useLiveFeed } = await import('../src/composables/useLiveFeed.ts');
const { parseWorkspaceLayout } = await import('../src/projectLayout.ts');

const originalFetch = globalThis.fetch;

function cron(patch: Partial<CronJob> = {}): CronJob {
  return {
    id: 'cron_1',
    name: 'Утренний обзор',
    schedule: '0 9 * * 1-5',
    prompt: 'Собери обзор',
    role_id: '',
    workspace: '/home/user/projects/cathedral',
    provider: 'opencode-go',
    model: 'm1',
    thinking: '',
    permission_mode: 'read_only',
    enabled: true,
    last_run_at: '',
    created_at: '2026-01-01T00:00:00Z',
    next_run_at: '2026-01-02T09:00:00Z',
    last_run_status: '',
    running_run_id: '',
    ...patch,
  };
}

function run(patch: Partial<CronRun> = {}): CronRun {
  return {
    id: 'run_1',
    cron_id: 'cron_1',
    status: 'running',
    trigger: 'manual',
    workspace: '/home/user/projects/cathedral',
    provider: 'opencode-go',
    model: 'm1',
    thinking: '',
    permission_mode: 'read_only',
    prompt: 'Собери обзор',
    thinking_text: '',
    content: '',
    tool_calls: [],
    parts: [],
    error_text: '',
    duration_ms: 0,
    input_tokens: 0,
    output_tokens: 0,
    started_at: '2026-01-02T09:00:00Z',
    finished_at: '',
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

test('applyCronRunUpdated upserts the run newest-first and syncs the parent cron', () => {
  const base = cron({ last_run_status: '', running_run_id: '' });
  const older = run({ id: 'run_old', status: 'done', started_at: '2026-01-01T09:00:00Z' });
  const first = applyCronRunUpdated([base], {}, older);
  assert.equal(first.crons[0]?.last_run_status, 'done');
  assert.equal(first.crons[0]?.last_run_at, '2026-01-01T09:00:00Z');
  assert.equal(first.crons[0]?.running_run_id, '');

  const live = run({ id: 'run_new', status: 'running', started_at: '2026-01-02T09:00:00Z' });
  const second = applyCronRunUpdated(first.crons, first.runsByCronId, live);
  assert.deepEqual(
    second.runsByCronId['cron_1']?.map((entry) => entry.id),
    ['run_new', 'run_old'],
  );
  assert.equal(second.crons[0]?.running_run_id, 'run_new');
  assert.equal(second.crons[0]?.last_run_status, 'running');

  const settled = run({ id: 'run_new', status: 'done', content: 'готово' });
  const third = applyCronRunUpdated(second.crons, second.runsByCronId, settled);
  assert.equal(third.runsByCronId['cron_1']?.length, 2, 'settled frame replaces, not duplicates');
  assert.equal(third.runsByCronId['cron_1']?.[0]?.content, 'готово');
  assert.equal(third.crons[0]?.running_run_id, '', 'running pointer clears on settle');
  assert.equal(third.crons[0]?.last_run_status, 'done');

  // Foreign cron runs do not touch cron rows but are still recorded.
  const foreign = applyCronRunUpdated(third.crons, third.runsByCronId, run({ id: 'run_x', cron_id: 'cron_2' }));
  assert.equal(foreign.crons, third.crons);
  assert.equal(foreign.runsByCronId['cron_2']?.[0]?.id, 'run_x');
});

test('useLiveFeed routes cron_run_updated to the cron sink', () => {
  const seen: CronRun[] = [];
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
    onCronRunUpdated: (next) => seen.push(next),
  });
  const live = run({ status: 'running' });
  feed.handle({ type: 'cron_run_updated', run: live });
  feed.handle({ type: 'cron_run_updated' });
  assert.deepEqual(seen, [live]);
});

test('useCrons modal defaults, live sync, run/cancel/toggle lifecycle', async () => {
  const notices: string[] = [];
  const state = useCrons({ showNotice: (text) => notices.push(text) });
  const saved = cron({ name: 'Созданный' });
  const liveRun = run({ id: 'run_live', status: 'running' });
  mockFetch((url, init) => {
    const method = init?.method || 'GET';
    if (url === '/api/crons' && method === 'GET') return { crons: [cron(), cron({ id: 'cron_2', name: 'Второй', last_run_at: '2026-01-01T09:00:00Z', last_run_status: 'done' })] };
    if (url === '/api/crons' && method === 'POST') return saved;
    if (url === '/api/crons/cron_1' && method === 'PATCH') {
      const body = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>;
      return cron({ enabled: typeof body.enabled === 'boolean' ? body.enabled : true });
    }
    if (url === '/api/crons/cron_1/run') return { run: liveRun };
    if (url.endsWith('/runs') && method === 'GET') return { runs: [run({ id: 'run_old', status: 'done', started_at: '2026-01-01T09:00:00Z' })] };
    if (url === '/api/crons/cron_1/runs/run_live/cancel') return { cancelled: 'run_live' };
    if (url === '/api/crons/cron_2' && method === 'DELETE') return { deleted: 'cron_2' };
    throw new Error(`unexpected ${method} ${url}`);
  });

  await state.loadCrons();
  assert.equal(state.crons.value.length, 2);

  // Fresh cron opens on settings; a cron with history opens on runs.
  state.openCronModal('cron_1');
  assert.equal(state.cronModalTab.value, 'settings');
  state.openCronModal('cron_2');
  assert.equal(state.cronModalTab.value, 'runs');
  state.openCronModal(null, 'settings');
  assert.equal(state.cronModalCronId.value, null);
  assert.equal(state.cronModalTab.value, 'settings');

  // WS sync through the composable keeps cron + runs consistent.
  state.applyCronRun(run({ id: 'run_ws', status: 'running', started_at: '2026-01-03T09:00:00Z' }));
  assert.equal(state.crons.value.find((entry) => entry.id === 'cron_1')?.running_run_id, 'run_ws');
  assert.equal(state.cronRunsByCronId.value['cron_1']?.[0]?.id, 'run_ws');

  // Manual run switches the modal to the live run.
  state.closeCronModal();
  const started = await state.runCronNow('cron_1');
  assert.equal(started?.id, 'run_live');
  assert.equal(state.cronModalOpen.value, true);
  assert.equal(state.cronModalTab.value, 'runs');
  assert.equal(state.selectedCronRunId.value, 'run_live');
  assert.equal(state.crons.value.find((entry) => entry.id === 'cron_1')?.running_run_id, 'run_live');

  await state.cancelCronRun('cron_1', 'run_live');
  assert.equal(state.cronRunsByCronId.value['cron_1']?.find((entry) => entry.id === 'run_live')?.status, 'cancelled');
  assert.equal(state.crons.value.find((entry) => entry.id === 'cron_1')?.running_run_id, '');

  const cron1 = state.crons.value.find((entry) => entry.id === 'cron_1')!;
  await state.toggleCronEnabled(cron1);
  assert.equal(state.crons.value.find((entry) => entry.id === 'cron_1')?.enabled, false);

  const created = await state.saveCron({
    name: 'Созданный',
    schedule: '0 9 * * *',
    prompt: 'привет',
    permission_mode: 'workspace_auto',
  });
  assert.equal(created.id, 'cron_1');
  assert.equal(state.cronModalCronId.value, 'cron_1');

  await state.removeCron('cron_2');
  assert.equal(state.crons.value.some((entry) => entry.id === 'cron_2'), false);
  assert.deepEqual(notices, []);
});

test('applyCronRun does not hijack the selected run on live WS steps', () => {
  const state = useCrons({ showNotice: () => {} });
  state.cronModalCronId.value = 'cron_1';
  state.selectCronRun('run_old');
  state.applyCronRun(run({ id: 'run_live', status: 'running' }));
  assert.equal(state.selectedCronRunId.value, 'run_old', 'viewing another run must not be hijacked');
  assert.equal(state.cronRunsByCronId.value['cron_1']?.[0]?.id, 'run_live', 'live run is still recorded');

  // Auto-selects only when no run is selected yet for the open cron.
  const fresh = useCrons({ showNotice: () => {} });
  fresh.cronModalCronId.value = 'cron_1';
  assert.equal(fresh.selectedCronRunId.value, '');
  fresh.applyCronRun(run({ id: 'run_live', status: 'running' }));
  assert.equal(fresh.selectedCronRunId.value, 'run_live');
  fresh.selectCronRun('run_old');
  fresh.applyCronRun(run({ id: 'run_live', status: 'running', content: 'next step' }));
  assert.equal(fresh.selectedCronRunId.value, 'run_old');

  // A run for a different cron never auto-selects.
  const other = useCrons({ showNotice: () => {} });
  other.cronModalCronId.value = 'cron_2';
  other.applyCronRun(run({ id: 'run_live', cron_id: 'cron_1', status: 'running' }));
  assert.equal(other.selectedCronRunId.value, '');
});

test('loadCronRuns prefers a running run for the initial selection', async () => {
  const state = useCrons({ showNotice: () => {} });
  mockFetch(() => ({
    runs: [
      run({ id: 'run_done', status: 'done', started_at: '2026-01-02T09:00:00Z' }),
      run({ id: 'run_running', status: 'running', started_at: '2026-01-01T09:00:00Z' }),
    ],
  }));
  await state.loadCronRuns('cron_1');
  assert.deepEqual(
    state.cronRunsByCronId.value['cron_1']?.map((entry) => entry.id),
    ['run_done', 'run_running'],
    'runs are sorted newest first',
  );
  assert.equal(state.selectedCronRunId.value, 'run_running');
});

test('resolveCronRunParts prefers persisted parts and falls back to flat fields', () => {
  const withParts = run({
    parts: [{ part_type: 'text', text: 'из parts', tool_calls: [] }],
    content: 'плоский текст',
    thinking_text: 'мысль',
  });
  assert.deepEqual(
    resolveCronRunParts(withParts).map((part) => part.text),
    ['из parts'],
  );

  const flat = run({
    thinking_text: 'думает',
    tool_calls: [{ call_id: 'c1', tool: 'read', detail: 'a.txt', status: 'ok' }],
    content: 'итог',
  });
  const parts = resolveCronRunParts(flat);
  assert.deepEqual(
    parts.map((part) => part.part_type),
    ['thinking', 'tools', 'text'],
  );
  assert.equal(parts[1]?.tool_calls[0]?.tool, 'read');

  assert.deepEqual(resolveCronRunParts(run()).map((part) => part.part_type), []);
});

test('cron display helpers: tone, relative time, workspace basename', () => {
  assert.equal(cronStatusTone(cron({ running_run_id: 'r1' })), 'running');
  assert.equal(cronStatusTone(cron({ last_run_status: 'done' })), 'ok');
  assert.equal(cronStatusTone(cron({ last_run_status: 'failed' })), 'err');
  assert.equal(cronStatusTone(cron({ enabled: false, last_run_status: 'done' })), 'muted');
  assert.equal(cronStatusTone(cron({ last_run_status: 'cancelled' })), 'muted');

  const now = Date.parse('2026-01-02T12:00:00Z');
  assert.equal(relativeTime('2026-01-02T11:59:30Z', now), 'только что');
  assert.equal(relativeTime('2026-01-02T11:55:00Z', now), '5 минут назад');
  assert.equal(relativeTime('2026-01-02T11:00:00Z', now), '1 час назад');
  assert.equal(relativeTime('2026-01-01T12:00:00Z', now), '1 день назад');
  assert.equal(relativeTime('', now), '');
  assert.equal(relativeTime('не дата', now), '');

  assert.equal(workspaceBasename('/home/user/projects/cathedral/'), 'cathedral');
  assert.equal(workspaceBasename('relative/proj'), 'proj');
  assert.equal(workspaceBasename(''), '');
});

test('persisted jobs leftTab normalizes to crons', () => {
  const raw = JSON.stringify({
    version: 1,
    activePaneId: 'p1',
    leftOpen: true,
    leftWidth: 245,
    leftTab: 'jobs',
    layout: { type: 'leaf', id: 'p1', activeTabId: null, tabs: [] },
  });
  assert.equal(parseWorkspaceLayout(raw)?.leftTab, 'crons');
});

test('SidebarCrons is a pure crons tab: no subagents, quick run and toggle', () => {
  const source = readFileSync(new URL('../src/components/SidebarCrons.vue', import.meta.url), 'utf8');
  assert.equal(source.includes('subagent'), false, 'ordinary subagents must not render here');
  assert.equal(source.includes('Сабагенты'), false);
  assert.match(source, /t\('runNowAction'\)/);
  assert.match(source, /finish|running_run_id/);
  assert.match(source, /CatSwitch/);
  assert.match(source, /openCronModal/);
  assert.match(source, /@keydown\.enter="openCron\(cron\)"/);
  assert.match(source, /@keydown\.space\.prevent="openCron\(cron\)"/);

  const sidebar = readFileSync(new URL('../src/components/AppSidebar.vue', import.meta.url), 'utf8');
  assert.match(sidebar, /leftTab === 'crons'/);
  assert.match(sidebar, /t\('new'\)/);
  assert.match(sidebar, /openCronModal\(null, 'settings'\)/);
  assert.equal(sidebar.includes('SidebarJobs'), false);

  const bar = readFileSync(new URL('../src/components/ActivityBar.vue', import.meta.url), 'utf8');
  assert.match(bar, /t\('scheduledTasks'\)/);
  assert.equal(bar.includes("'jobs'"), false);
});

test('CronModal wires runs, settings, presets and TurnParts live rendering', () => {
  const source = readFileSync(new URL('../src/components/CronModal.vue', import.meta.url), 'utf8');
  assert.match(source, /t\('runHistory'\)/);
  assert.match(source, /t\('settings'\)/);
  assert.match(source, /CRON_SCHEDULE_PRESETS/);
  const helpers = readFileSync(new URL('../src/crons.ts', import.meta.url), 'utf8');
  assert.match(helpers, /t\('hourly'\)/);
  assert.match(helpers, /t\('daily0900'\)/);
  assert.match(helpers, /t\('weekdays0900'\)/);
  assert.match(helpers, /t\('mon1000'\)/);
  assert.match(source, /workspace_auto/);
  assert.match(source, /t\('readOnly'\)/);
  assert.match(source, /t\('autoApproveInProject'\)/);
  assert.match(source, /t\('role'\)/);
  assert.match(source, /t\('model'\)/);
  assert.match(source, /TurnParts/);
  assert.match(source, /:live="selectedRun\.status === 'running'"/);
  assert.match(source, /split|next_run_at/);
  assert.match(source, /t\('nextRun'\)/);
  // Async roles auto-select, strict role canSave, and toolbar label sync.
  assert.match(source, /watch\(roles,/);
  assert.match(source, /executorKind\.value === 'role'\) return Boolean\(roleId\.value\)/);
  assert.equal(source.includes("if (cron && cronModalTab.value === 'runs')"), false, 'no duplicate loadCronRuns on modal open');
  assert.match(source, /editingCron\.enabled \? t\('scheduleEnabled'\)/);
  assert.match(source, /editingCron\.enabled \? t\('enabled'\)/);
});
