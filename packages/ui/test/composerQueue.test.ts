import assert from 'node:assert/strict';
import { register } from 'node:module';
import test from 'node:test';

// The composables use bundler-style extensionless imports; register a resolve
// hook before importing them so plain `node --test` can load the sources.
register('./ts-extension-hooks.mjs', import.meta.url);
const { useSessions, shouldSubmitOnEnter, COMPOSER_DRAFT_STORAGE_PREFIX } =
  await import('../src/composables/useSessions.ts');
type Sessions = ReturnType<typeof useSessions>;

const originalFetch = globalThis.fetch;

class FakeStorage {
  private map = new Map<string, string>();
  failSet = false;
  get length() {
    return this.map.size;
  }
  key(index: number) {
    return [...this.map.keys()][index] ?? null;
  }
  getItem(key: string) {
    return this.map.get(key) ?? null;
  }
  setItem(key: string, value: string) {
    if (this.failSet) throw new Error('QuotaExceededError');
    this.map.set(key, String(value));
  }
  removeItem(key: string) {
    this.map.delete(key);
  }
  clear() {
    this.map.clear();
    this.failSet = false;
  }
}

function installGlobals() {
  const storage = new FakeStorage();
  (globalThis as { localStorage?: unknown }).localStorage = storage;
  const globals = globalThis as { window?: unknown };
  if (!globals.window) globals.window = globalThis;
  try {
    (URL as unknown as { revokeObjectURL?: unknown }).revokeObjectURL ??= () => {};
  } catch {
    // node exposes revokeObjectURL already in recent versions
  }
  return storage;
}

function makeSessions(): Sessions {
  return useSessions({
    showNotice: () => {},
    openTab: () => {},
    closeTabsForSession: () => {},
    updateTabTitle: () => {},
    hasChatTab: () => true,
    activeProjectRoot: () => '',
  });
}

function seedSession(sessions: Sessions, id = 'ses_1') {
  sessions.setSessions([
    {
      id,
      workspace: '',
      title: 'Chat',
      provider: 'fake',
      model: 'fake-default',
      thinking_by_model: [],
      active_head_id: '',
      created_at: '2026-01-01T00:00:00Z',
    },
  ]);
}

interface SentBody {
  content: string;
  attachment_ids?: string[];
  skills?: string[];
  references?: Array<{ kind: string; target: string }>;
}

function installFetch(sent: SentBody[], detach = true) {
  globalThis.fetch = (async (url: string | URL | Request, init?: RequestInit) => {
    const href = String(url);
    const respond = (payload: unknown) =>
      ({
        ok: true,
        status: 200,
        json: async () => payload,
        text: async () => JSON.stringify(payload),
      }) as Response;
    if (href.includes('/attachments')) {
      return respond({ id: 'att_uploaded_1', name: 'upload', mime: 'text/plain', size: 1 });
    }
    if (href.includes('/messages') && init?.method === 'POST') {
      const body = JSON.parse(String(init.body || '{}')) as SentBody;
      sent.push(body);
      if (detach) {
        return respond({
          user_message: {
            id: 'msg_user_' + sent.length,
            session_id: 'ses_1',
            parent_id: '',
            author: 'user',
            model: '',
            content: body.content,
            created_at: '2026-01-01T00:00:00Z',
          },
          assistant_id: 'msg_asst_' + sent.length,
          status: 'streaming',
        });
      }
      return respond({
        user_message: {
          id: 'msg_user_' + sent.length,
          session_id: 'ses_1',
          parent_id: '',
          author: 'user',
          model: '',
          content: body.content,
          created_at: '2026-01-01T00:00:00Z',
        },
        assistant_message: {
          id: 'msg_asst_' + sent.length,
          session_id: 'ses_1',
          parent_id: 'msg_user_' + sent.length,
          author: 'assistant',
          model: 'fake-default',
          content: 'done',
          created_at: '2026-01-01T00:00:00Z',
        },
      });
    }
    if (href.includes('/messages')) return respond({ messages: [] });
    return respond({});
  }) as typeof fetch;
}

async function waitFor(predicate: () => boolean, label: string) {
  for (let attempt = 0; attempt < 200; attempt += 1) {
    if (predicate()) return;
    await new Promise((resolve) => setTimeout(resolve, 5));
  }
  assert.fail('timed out waiting for: ' + label);
}

function textDraft(patch: Record<string, unknown> = {}) {
  return {
    key: 'txt_1',
    name: 'paste.txt',
    mime: 'text/plain',
    content: 'pasted body',
    bytes: 11,
    lines: 1,
    ...patch,
  };
}

test('Enter submits only outside IME composition and without Shift', () => {
  assert.equal(shouldSubmitOnEnter({ key: 'Enter' }), true);
  assert.equal(shouldSubmitOnEnter({ key: 'Enter', shiftKey: true }), false);
  assert.equal(shouldSubmitOnEnter({ key: 'Enter', isComposing: true }), false);
  assert.equal(shouldSubmitOnEnter({ key: 'Enter', keyCode: 229 }), false);
  assert.equal(shouldSubmitOnEnter({ key: 'a' }), false);
});

test('multi-item queue keeps every item with its text, payloads, attachments and skills', () => {
  const storage = installGlobals();
  const sessions = makeSessions();
  seedSession(sessions);
  try {
    sessions.updateDraft('ses_1', 'first @file.txt');
    sessions.setTextDrafts('ses_1', [textDraft() as never]);
    sessions.setSkillDrafts('ses_1', ['review']);
    sessions.setImageDrafts('ses_1', [
      {
        key: 'img_1',
        file: new File(['x'], 'shot.png', { type: 'image/png' }),
        previewUrl: 'blob:shot',
        name: 'shot.png',
        mime: 'image/png',
        size: 1,
        width: 10,
        height: 10,
      } as never,
    ]);
    const first = sessions.enqueueCurrentSend('ses_1', 'first @file.txt', [
      { kind: 'file', target: 'file.txt' } as never,
    ]);

    // The composer is cleared for the next message; the queued item is intact.
    assert.equal(sessions.drafts.value['ses_1'], '');
    assert.deepEqual(sessions.textDrafts.value['ses_1'], []);
    assert.deepEqual(sessions.skillDrafts.value['ses_1'], []);
    assert.deepEqual(sessions.imageDrafts.value['ses_1'], []);
    assert.equal(first.text, 'first @file.txt');
    assert.deepEqual(first.payloads, [{ kind: 'file', target: 'file.txt' }]);
    assert.equal(first.texts[0]?.content, 'pasted body');
    assert.deepEqual(first.skills, ['review']);
    assert.equal(first.images[0]?.name, 'shot.png');

    sessions.updateDraft('ses_1', 'second');
    sessions.setSkillDrafts('ses_1', ['ship']);
    const second = sessions.enqueueCurrentSend('ses_1', 'second');

    const queue = sessions.queuedBySession.value['ses_1'] || [];
    assert.equal(queue.length, 2, 'second submit must not overwrite the first');
    assert.deepEqual(
      queue.map((item) => item.id),
      [first.id, second.id],
    );
    assert.equal(queue[0]?.text, 'first @file.txt');
    assert.deepEqual(queue[0]?.skills, ['review']);
    assert.equal(queue[1]?.text, 'second');
    assert.deepEqual(queue[1]?.skills, ['ship']);
  } finally {
    sessions.dispose();
    globalThis.fetch = originalFetch;
    storage.clear();
  }
});

test('attachment-only messages can be queued and are sent with their attachments', async () => {
  const storage = installGlobals();
  const sent: SentBody[] = [];
  installFetch(sent);
  const sessions = makeSessions();
  seedSession(sessions);
  try {
    sessions.setTextDrafts('ses_1', [textDraft() as never]);
    sessions.setSkillDrafts('ses_1', ['review']);
    const item = sessions.enqueueCurrentSend('ses_1', '');
    assert.equal(item.text, '');
    assert.equal(sessions.queuedBySession.value['ses_1']?.length, 1);

    // Draining an attachment-only item uploads its text draft and sends by id.
    const ok = await sessions.sendQueuedNow('ses_1', item.id);
    assert.equal(ok, true);
    assert.equal(sent.length, 1);
    assert.equal(sent[0]?.content, '');
    assert.deepEqual(sent[0]?.attachment_ids, ['att_uploaded_1']);
    assert.deepEqual(sent[0]?.skills, ['review']);
    assert.equal(sessions.queuedBySession.value['ses_1'], undefined);
  } finally {
    sessions.dispose();
    globalThis.fetch = originalFetch;
    storage.clear();
  }
});

test('editing a queued item restores text, text attachments and skills into the composer', () => {
  const storage = installGlobals();
  const sessions = makeSessions();
  seedSession(sessions);
  try {
    sessions.setTextDrafts('ses_1', [textDraft() as never]);
    sessions.setSkillDrafts('ses_1', ['review']);
    const item = sessions.enqueueCurrentSend('ses_1', 'queued words');
    const restored = sessions.editQueuedSend('ses_1', item.id);
    assert.equal(restored?.id, item.id);
    assert.equal(sessions.queuedBySession.value['ses_1'], undefined);
    assert.equal(sessions.drafts.value['ses_1'], 'queued words');
    assert.equal(sessions.textDrafts.value['ses_1']?.[0]?.content, 'pasted body');
    assert.deepEqual(sessions.skillDrafts.value['ses_1'], ['review']);
  } finally {
    sessions.dispose();
    globalThis.fetch = originalFetch;
    storage.clear();
  }
});

test('queued items drain sequentially, one per finished turn', async () => {
  const storage = installGlobals();
  const sent: SentBody[] = [];
  installFetch(sent, true);
  const sessions = makeSessions();
  seedSession(sessions);
  try {
    sessions.enqueueQueuedSend('ses_1', { text: 'one', payloads: [], images: [], texts: [], skills: [] });
    sessions.enqueueQueuedSend('ses_1', { text: 'two', payloads: [], images: [], texts: [], skills: [] });

    sessions.setStream('ses_1', {
      active: true,
      model: 'fake-default',
      thinking: '',
      content: '',
      tools: [],
      parts: [],
    });
    // A real turn streams for seconds; let the watcher observe the active
    // state before it finishes (back-to-back sets in one tick coalesce).
    await new Promise((resolve) => setTimeout(resolve, 0));
    sessions.setStream('ses_1', { active: false, model: '', thinking: '', content: '', tools: [], parts: [] });
    await waitFor(() => sent.length === 1, 'first queued item sent');
    assert.equal(sent[0]?.content, 'one');
    // The detached turn is streaming again, so the second item must wait.
    assert.equal(sessions.streamingBySession.value['ses_1']?.active, true);
    assert.equal(sessions.queuedBySession.value['ses_1']?.length, 1);

    sessions.setStream('ses_1', { active: false, model: '', thinking: '', content: '', tools: [], parts: [] });
    await waitFor(() => sent.length === 2, 'second queued item sent');
    assert.equal(sent[1]?.content, 'two');
    assert.equal(sessions.queuedBySession.value['ses_1'], undefined);
  } finally {
    sessions.dispose();
    globalThis.fetch = originalFetch;
    storage.clear();
  }
});

test('drafts, skills, text attachments and the queue survive a reload via localStorage', () => {
  const storage = installGlobals();
  const first = makeSessions();
  seedSession(first);
  first.updateDraft('ses_1', 'draft that survives');
  first.setTextDrafts('ses_1', [textDraft() as never]);
  first.setSkillDrafts('ses_1', ['review']);
  first.enqueueQueuedSend('ses_1', {
    text: 'queued @a.txt',
    payloads: [{ kind: 'file', target: 'a.txt' } as never],
    images: [],
    texts: [textDraft({ key: 'txt_q', content: 'queued body' }) as never],
    skills: ['ship'],
  });
  first.flushPersistedDrafts('ses_1');
  first.dispose();

  const restored = makeSessions();
  try {
    assert.equal(restored.drafts.value['ses_1'], 'draft that survives');
    assert.equal(restored.textDrafts.value['ses_1']?.[0]?.content, 'pasted body');
    assert.deepEqual(restored.skillDrafts.value['ses_1'], ['review']);
    const queue = restored.queuedBySession.value['ses_1'] || [];
    assert.equal(queue.length, 1);
    assert.equal(queue[0]?.text, 'queued @a.txt');
    assert.deepEqual(queue[0]?.payloads, [{ kind: 'file', target: 'a.txt' }]);
    assert.equal(queue[0]?.texts[0]?.content, 'queued body');
    assert.deepEqual(queue[0]?.skills, ['ship']);
  } finally {
    restored.dispose();
    storage.clear();
  }
});

test('persisted drafts are cleaned up on send and on session delete', async () => {
  const storage = installGlobals();
  const sent: SentBody[] = [];
  installFetch(sent);
  const sessions = makeSessions();
  seedSession(sessions);
  try {
    sessions.updateDraft('ses_1', 'send me');
    sessions.flushPersistedDrafts('ses_1');
    assert.ok(storage.getItem(COMPOSER_DRAFT_STORAGE_PREFIX + 'ses_1'), 'draft persisted');

    const ok = await sessions.sendChatMessage('ses_1', 'send me');
    assert.equal(ok, true);
    sessions.flushPersistedDrafts('ses_1');
    assert.equal(
      storage.getItem(COMPOSER_DRAFT_STORAGE_PREFIX + 'ses_1'),
      null,
      'successful send removes the persisted draft',
    );

    sessions.updateDraft('ses_1', 'delete me');
    sessions.enqueueQueuedSend('ses_1', { text: 'gone', payloads: [], images: [], texts: [], skills: [] });
    sessions.flushPersistedDrafts('ses_1');
    sessions.dropSessionData('ses_1');
    assert.equal(storage.getItem(COMPOSER_DRAFT_STORAGE_PREFIX + 'ses_1'), null);
    const restored = makeSessions();
    try {
      assert.equal(restored.drafts.value['ses_1'], undefined);
      assert.equal(restored.queuedBySession.value['ses_1'], undefined);
    } finally {
      restored.dispose();
    }
  } finally {
    sessions.dispose();
    globalThis.fetch = originalFetch;
    storage.clear();
  }
});

test('storage quota failures are swallowed and oversized text drafts are not persisted', () => {
  const storage = installGlobals();
  const sessions = makeSessions();
  seedSession(sessions);
  try {
    storage.failSet = true;
    sessions.updateDraft('ses_1', 'still in memory');
    sessions.flushPersistedDrafts('ses_1');
    assert.equal(sessions.drafts.value['ses_1'], 'still in memory', 'quota error must not break the draft');

    storage.failSet = false;
    sessions.setTextDrafts('ses_1', [
      textDraft({ key: 'txt_huge', name: 'huge.txt', content: 'x'.repeat(600 * 1024), bytes: 600 * 1024 }) as never,
    ]);
    sessions.flushPersistedDrafts('ses_1');
    const raw = storage.getItem(COMPOSER_DRAFT_STORAGE_PREFIX + 'ses_1') || '';
    assert.ok(!raw.includes('txt_huge'), 'oversized text draft stays out of localStorage');
    const restored = makeSessions();
    try {
      assert.equal(restored.textDrafts.value['ses_1'], undefined);
    } finally {
      restored.dispose();
    }
  } finally {
    sessions.dispose();
    storage.clear();
  }
});
