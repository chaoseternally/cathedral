import assert from 'node:assert/strict';
import { register } from 'node:module';
import test from 'node:test';
import { ref } from 'vue';
import type { LayoutNode } from '../src/layout.ts';
import type { MessageNode } from '../src/types.ts';

// The composables use bundler-style extensionless imports; register a resolve
// hook before importing them so plain `node --test` can load the sources.
register('./ts-extension-hooks.mjs', import.meta.url);
const { useProjects } = await import('../src/composables/useProjects.ts');
const { useSessions } = await import('../src/composables/useSessions.ts');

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
