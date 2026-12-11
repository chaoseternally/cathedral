import assert from 'node:assert/strict';
import { register } from 'node:module';
import test from 'node:test';
import { ref } from 'vue';
import type { LayoutNode } from '../src/layout.ts';
import type { AcpChildSnapshot, MessageNode } from '../src/types.ts';

// The composables use bundler-style extensionless imports; register a resolve
// hook before importing them so plain `node --test` can load the sources.
register('./ts-extension-hooks.mjs', import.meta.url);
const { useProjects } = await import('../src/composables/useProjects.ts');
const { useSessions, upsertAcpChild } = await import('../src/composables/useSessions.ts');
const { useLiveFeed } = await import('../src/composables/useLiveFeed.ts');

const originalFetch = globalThis.fetch;

function jsonResponse(payload: unknown): Response {
  return {
    ok: true,
    status: 200,
    json: async () => payload,
    text: async () => JSON.stringify(payload),
  } as Response;
}

function message(patch: Partial<MessageNode>): MessageNode {
  return {
    id: 'msg_1',
    session_id: 'ses_1',
    parent_id: '',
    author: 'user',
    model: '',
    content: '',
    created_at: '2026-01-01T00:00:00Z',
    ...patch,
  };
}

function draft(content: string): MessageNode {
  return message({
    id: 'msg_asst',
    parent_id: 'msg_user',
    author: 'assistant',
    model: 'fake-default',
    thinking: 'thought',
    content,
    tool_calls: [{ call_id: 'call_1', tool: 'read', detail: 'a.txt', status: 'ok', output: 'done' }],
    parts: [
      { part_type: 'thinking', text: 'thought', tool_calls: [] },
      { part_type: 'tools', text: '', tool_calls: [{ call_id: 'call_1', tool: 'read', detail: 'a.txt', status: 'ok', output: 'done' }] },
      { part_type: 'text', text: content, tool_calls: [] },
    ],
    status: 'streaming',
  });
}

function makeSessions() {
  return useSessions({
    showNotice: () => {},
    openTab: () => {},
    closeTabsForSession: () => {},
    updateTabTitle: () => {},
    hasChatTab: () => true,
    activeProjectRoot: () => '',
  });
}

function chatLayout(): LayoutNode {
  return {
    type: 'leaf',
    id: 'p1',
    activeTabId: 'chat:ses_1',
    tabs: [{ id: 'chat:ses_1', kind: 'chat', title: 'Chat', sessionId: 'ses_1' }],
  };
}

test('restored layout load re-attaches the active turn, not just history', async () => {
  const sessions = makeSessions();
  const payload = {
    messages: [message({ id: 'msg_user', content: 'hello' })],
    active_turn: draft('step two'),
  };
  globalThis.fetch = (async (url: string | URL | Request) => {
    const href = String(url);
    return jsonResponse(href.includes('/messages') ? payload : { tasks: [] });
  }) as typeof fetch;
  try {
    const projects = useProjects({
      showNotice: () => {},
      layout: { layoutRoot: ref(chatLayout()), activePaneId: ref('p1'), restoreLayout: () => {}, resetLayout: () => {} },
      shell: { leftOpen: ref(false), leftWidth: ref(260), leftTab: ref('files') },
      sessions,
      files: {
        resetCaches: () => {},
        ensureTreeIcons: () => {},
        loadTreeDir: async () => {},
        fetchCode: async () => {},
        loadDiff: async () => {},
        loadFullDiff: async () => {},
      },
      git: { refreshGitStatus: async () => {}, reset: () => {} },
      terminals: { loadTerminalConfig: async () => {}, restoreRunningTerminals: async () => {} },
    });
    await projects.loadSessionsForLayout();
  } finally {
    globalThis.fetch = originalFetch;
  }

  assert.equal(sessions.messagesBySession.value['ses_1']?.length, 1);
  const stream = sessions.streamingBySession.value['ses_1'];
  assert.equal(stream?.active, true);
  assert.equal(stream?.content, 'step two');
  assert.equal(stream?.thinking, 'thought');
  assert.equal(stream?.tools.length, 1);
  assert.equal(stream?.parts.length, 3);
});

test('a stale sync resolving last does not rewind messages or the live bubble', async () => {
  const sessions = makeSessions();
  const resolvers: Array<(res: Response) => void> = [];
  globalThis.fetch = (async (url: string | URL | Request) => {
    const href = String(url);
    if (href.includes('/messages')) {
      return new Promise<Response>((resolve) => resolvers.push(resolve));
    }
    return jsonResponse({ tasks: [] });
  }) as typeof fetch;
  try {
    const first = sessions.syncSessionMessages('ses_1');
    const second = sessions.syncSessionMessages('ses_1');
    assert.equal(resolvers.length, 2);

    // The newer request settles first...
    resolvers[1]!(
      jsonResponse({
        messages: [message({ id: 'msg_new', content: 'newer history' })],
        active_turn: draft('newer'),
      }),
    );
    await second;

    // ...then the stale one lands and must be dropped.
    resolvers[0]!(
      jsonResponse({
        messages: [message({ id: 'msg_old', content: 'older history' })],
        active_turn: draft('older'),
      }),
    );
    await first;
  } finally {
    globalThis.fetch = originalFetch;
  }

  assert.equal(sessions.messagesBySession.value['ses_1']?.[0]?.id, 'msg_new');
  assert.equal(sessions.streamingBySession.value['ses_1']?.content, 'newer');
});

function acpChild(patch: Partial<AcpChildSnapshot>): AcpChildSnapshot {
  return {
    id: 'child_1',
    parent_session_id: 'ses_1',
    call_id: 'call_1',
    title: '',
    agent: 'opencode',
    prompt: 'do the thing',
    status: 'running',
    text: '',
    thinking: '',
    tools: [],
    used_tokens: 0,
    context_size: 0,
    started_at: '2026-01-01T00:00:00Z',
    ended_at: '',
    ...patch,
  };
}

test('upsertAcpChild appends new children and replaces existing ones in place', () => {
  const first = acpChild({ id: 'child_1' });
  const second = acpChild({ id: 'child_2' });
  const started = upsertAcpChild([], first);
  assert.deepEqual(started.map((child) => child.id), ['child_1']);

  const appended = upsertAcpChild(started, second);
  assert.deepEqual(appended.map((child) => child.id), ['child_1', 'child_2']);
  assert.deepEqual(started.map((child) => child.id), ['child_1'], 'input list is not mutated');

  const finished = acpChild({ id: 'child_1', status: 'completed', text: 'done' });
  const replaced = upsertAcpChild(appended, finished);
  assert.deepEqual(replaced.map((child) => child.id), ['child_1', 'child_2'], 'start order is preserved');
  assert.equal(replaced[0]?.status, 'completed');
  assert.equal(replaced[0]?.text, 'done');
  assert.equal(appended[0]?.status, 'running', 'input list is not mutated');
});

test('applyAcpChild and applyAcpCommands keep per-session ACP state', () => {
  const sessions = makeSessions();
  sessions.applyAcpChild('ses_1', acpChild({ id: 'child_1', text: 'step one' }));
  sessions.applyAcpChild('ses_1', acpChild({ id: 'child_2' }));
  sessions.applyAcpChild('ses_1', acpChild({ id: 'child_1', status: 'completed', text: 'step done' }));
  sessions.applyAcpChild('ses_2', acpChild({ id: 'child_9', parent_session_id: 'ses_2' }));
  sessions.applyAcpChild('', acpChild({ id: 'child_x' }));

  const ses1 = sessions.acpChildrenBySession.value['ses_1'] || [];
  assert.deepEqual(ses1.map((child) => child.id), ['child_1', 'child_2']);
  assert.equal(ses1[0]?.text, 'step done');
  assert.equal(sessions.acpChildrenBySession.value['ses_2']?.length, 1);
  assert.equal(sessions.acpChildrenBySession.value[''], undefined);

  sessions.applyAcpCommands('ses_1', [{ name: 'compact', description: 'Summarize', input_hint: 'topic' }]);
  assert.deepEqual(sessions.acpCommandsBySession.value['ses_1'], [
    { name: 'compact', description: 'Summarize', input_hint: 'topic' },
  ]);
  sessions.applyAcpCommands('ses_1', []);
  assert.deepEqual(sessions.acpCommandsBySession.value['ses_1'], [], 'commands are replaced wholesale');
  sessions.applyAcpCommands('', [{ name: 'nope', description: '' }]);
  assert.equal(sessions.acpCommandsBySession.value[''], undefined);
});

test('dropping a session also drops its ACP children and commands', () => {
  const sessions = makeSessions();
  sessions.applyAcpChild('ses_1', acpChild({ id: 'child_1' }));
  sessions.applyAcpCommands('ses_1', [{ name: 'compact', description: 'Summarize' }]);
  // dropSessionData uses window timers; node has the globals but no `window`.
  const globals = globalThis as { window?: unknown };
  if (!globals.window) globals.window = globalThis;
  sessions.dropSessionData('ses_1');
  assert.equal(sessions.acpChildrenBySession.value['ses_1'], undefined);
  assert.equal(sessions.acpCommandsBySession.value['ses_1'], undefined);
});

test('useLiveFeed attaches acp_child_* snapshots onto live stream tool_calls and preserves them on tool_finished', () => {
  const globals = globalThis as { window?: unknown };
  if (!globals.window) globals.window = globalThis;
  const sessions = makeSessions();
  const feed = useLiveFeed({
    activeProjectId: ref('proj_1'),
    selectedSessionId: ref('ses_1'),
    streamingBySession: sessions.streamingBySession,
    approvals: ref([]),
    setApprovalEntries: () => {},
    refreshApprovals: () => {},
    applySubagentTask: () => {},
    applyAcpChild: sessions.applyAcpChild,
    applyAcpCommands: sessions.applyAcpCommands,
    setMessages: sessions.setMessages,
    applyServerMessage: sessions.applyServerMessage,
    refreshSessionContext: async () => {},
    syncSession: async () => {},
    syncSessions: async () => {},
    showNotice: () => {},
  });

  feed.handle({
    type: 'tool_started',
    session_id: 'ses_1',
    call_id: 'call_1',
    tool: 'agent',
    detail: 'subagent',
    arguments: '{}',
  });
  const child = acpChild({ id: 'child_1', call_id: 'call_1', text: 'working' });
  feed.handle({
    type: 'acp_child_started',
    session_id: 'ses_1',
    child,
  });

  const liveTools = sessions.streamingBySession.value['ses_1']?.tools ?? [];
  assert.equal(liveTools[0]?.child?.id, 'child_1');
  const toolPart = sessions.streamingBySession.value['ses_1']?.parts.find((p) => p.part_type === 'tools');
  assert.equal(toolPart?.tool_calls[0]?.child?.text, 'working');

  feed.handle({
    type: 'tool_finished',
    session_id: 'ses_1',
    call_id: 'call_1',
    tool: 'agent',
    status: 'ok',
    output: 'done',
  });
  const finishedTools = sessions.streamingBySession.value['ses_1']?.tools ?? [];
  assert.equal(finishedTools[0]?.child?.id, 'child_1');
  const finishedPart = sessions.streamingBySession.value['ses_1']?.parts.find((p) => p.part_type === 'tools');
  assert.equal(finishedPart?.tool_calls[0]?.child?.id, 'child_1');
});
