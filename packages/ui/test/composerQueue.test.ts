import assert from 'node:assert/strict';
import { register } from 'node:module';
import test from 'node:test';

// The composables use bundler-style extensionless imports; register a resolve
// hook before importing them so plain `node --test` can load the sources.
register('./ts-extension-hooks.mjs', import.meta.url);
const { useSessions, shouldSubmitOnEnter, isSteerShortcut, COMPOSER_DRAFT_STORAGE_PREFIX } =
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
  references?: Array<{ kind?: string; ref_kind?: string; target: string }>;
}

interface FakeQueueItem {
  id: string;
  session_id: string;
  position: number;
  content: string;
  attachment_ids: string[];
  skills: string[];
  references: Array<{ ref_kind: string; target: string }>;
  created_at: string;
}

/**
 * An in-memory stand-in for the daemon's persistent queue + steer routes.
 * Queue items are stored exactly like the server stores them (references
 * with the `ref_kind` spelling) and shared across `useSessions` instances,
 * which is what makes the reload test meaningful.
 */
class FakeQueueServer {
  items: FakeQueueItem[] = [];
  posted: SentBody[] = [];
  promoted: string[] = [];
  steered: SentBody[] = [];
  deleted: string[] = [];
  patched: string[] = [];
  private seq = 0;
  private uploads = 0;

  itemForWire(item: FakeQueueItem) {
    return { ...item, references: item.references.map((ref) => ({ ...ref })) };
  }

  handle(url: string, init?: RequestInit): unknown | null {
    const method = init?.method || 'GET';
    const body = (() => {
      try {
        return JSON.parse(String(init?.body || '{}')) as SentBody;
      } catch {
        return {} as SentBody;
      }
    })();
    const queueMatch = url.match(/\/queue(?:\/([^/?]+))?(?:\/promote)?(?:\?|$)/);
    if (url.includes('/attachments') && method === 'POST') {
      this.uploads += 1;
      return { id: 'att_uploaded_' + this.uploads, name: 'upload', mime: 'text/plain', size: 1 };
    }
    if (url.includes('/queue/') && url.endsWith('/promote') && method === 'POST') {
      const id = queueMatch?.[1];
      if (!id) return null;
      this.items = this.items.filter((item) => item.id !== id);
      this.promoted.push(id);
      return { session_id: 'ses_1', status: 'steering', assistant_id: 'msg_asst_current' };
    }
    if (url.includes('/queue/') && method === 'PATCH') {
      const id = queueMatch?.[1];
      const item = this.items.find((entry) => entry.id === id);
      if (!item || !id) return null;
      if (body.content !== undefined) item.content = body.content;
      if (body.attachment_ids) item.attachment_ids = [...body.attachment_ids];
      if (body.skills) item.skills = [...body.skills];
      if (body.references) {
        item.references = body.references.map((ref) => ({
          ref_kind: ref.kind || ref.ref_kind || 'file',
          target: ref.target,
        }));
      }
      this.patched.push(id);
      return { item: this.itemForWire(item) };
    }
    if (url.includes('/queue/') && method === 'DELETE') {
      const id = queueMatch?.[1];
      if (!id) return null;
      this.items = this.items.filter((item) => item.id !== id);
      this.deleted.push(id);
      return { deleted: id };
    }
    if (url.includes('/queue') && method === 'POST') {
      this.posted.push(body);
      this.seq += 1;
      const item: FakeQueueItem = {
        id: 'queue_' + this.seq,
        session_id: 'ses_1',
        position: this.seq,
        content: body.content,
        attachment_ids: [...(body.attachment_ids || [])],
        skills: [...(body.skills || [])],
        references: (body.references || []).map((ref) => ({
          ref_kind: ref.kind || ref.ref_kind || 'file',
          target: ref.target,
        })),
        created_at: '2026-01-01T00:00:00Z',
      };
      this.items.push(item);
      return { item: this.itemForWire(item) };
    }
    if (url.includes('/queue') && method === 'GET') {
      return { session_id: 'ses_1', items: this.items.map((item) => this.itemForWire(item)) };
    }
    if (url.includes('/steer') && method === 'POST') {
      this.steered.push(body);
      return { session_id: 'ses_1', status: 'steering', assistant_id: 'msg_asst_current' };
    }
    void queueMatch;
    return null;
  }
}

function installFetch(sent: SentBody[], detach = true) {
  const server = new FakeQueueServer();
  globalThis.fetch = (async (url: string | URL | Request, init?: RequestInit) => {
    const href = String(url);
    const respond = (payload: unknown, status = 200) =>
      ({
        ok: status >= 200 && status < 300,
        status,
        json: async () => payload,
        text: async () => JSON.stringify(payload),
      }) as Response;
    const queued = server.handle(href, init);
    if (queued !== null) return respond(queued);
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
    if (href.includes('/messages') && href.includes('GET') === false && !init?.method) {
      return respond({ messages: [] });
    }
    if (href.includes('/messages')) return respond({ messages: [] });
    return respond({});
  }) as typeof fetch;
  return server;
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

test('Cmd/Ctrl+Enter is the steer shortcut, plain Enter is not', () => {
  assert.equal(isSteerShortcut({ key: 'Enter', metaKey: true }), true);
  assert.equal(isSteerShortcut({ key: 'Enter', ctrlKey: true }), true);
  assert.equal(isSteerShortcut({ key: 'Enter', ctrlKey: true, shiftKey: true }), true);
  assert.equal(isSteerShortcut({ key: 'Enter' }), false);
  assert.equal(isSteerShortcut({ key: 'Enter', shiftKey: true }), false);
  assert.equal(isSteerShortcut({ key: 'Enter', metaKey: true, isComposing: true }), false);
  assert.equal(isSteerShortcut({ key: 'Enter', metaKey: true, keyCode: 229 }), false);
  assert.equal(isSteerShortcut({ key: 'a', metaKey: true }), false);
});

test('multi-item queue keeps every item on the server with its text, payloads, attachments and skills', async () => {
  const storage = installGlobals();
  const sent: SentBody[] = [];
  const server = installFetch(sent);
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
        // Pre-uploaded: the node test env has no image decoding for prepareUpload.
        attachmentId: 'att_img_preset',
      } as never,
    ]);
    const ok = await sessions.enqueueCurrentSend('ses_1', 'first @file.txt', [
      { kind: 'file', target: 'file.txt' } as never,
    ]);
    assert.equal(ok, true);

    // The composer is cleared for the next message; the server item carries
    // uploaded attachment ids, skills and references.
    assert.equal(sessions.drafts.value['ses_1'], '');
    assert.deepEqual(sessions.textDrafts.value['ses_1'], []);
    assert.deepEqual(sessions.skillDrafts.value['ses_1'], []);
    assert.deepEqual(sessions.imageDrafts.value['ses_1'], []);
    assert.equal(server.posted.length, 1);
    assert.equal(server.posted[0]?.content, 'first @file.txt');
    assert.deepEqual(server.posted[0]?.skills, ['review']);
    assert.deepEqual(server.posted[0]?.references, [{ kind: 'file', target: 'file.txt' }]);
    assert.equal(server.posted[0]?.attachment_ids?.length, 2, 'text + image uploads precede the queue POST');
    const first = sessions.queuedBySession.value['ses_1']?.[0];
    assert.equal(first?.text, 'first @file.txt');
    assert.deepEqual(first?.payloads, [{ kind: 'file', target: 'file.txt' }]);
    assert.equal(first?.texts[0]?.content, 'pasted body');
    assert.deepEqual(first?.skills, ['review']);
    assert.equal(first?.images[0]?.name, 'shot.png');

    sessions.updateDraft('ses_1', 'second');
    sessions.setSkillDrafts('ses_1', ['ship']);
    assert.equal(await sessions.enqueueCurrentSend('ses_1', 'second'), true);
    await waitFor(() => (sessions.queuedBySession.value['ses_1'] || []).length === 2, 'second item mirrored');

    const queue = sessions.queuedBySession.value['ses_1'] || [];
    assert.equal(queue.length, 2, 'second submit must not overwrite the first');
    assert.deepEqual(
      queue.map((item) => item.id),
      [first?.id, queue[1]?.id],
    );
    assert.equal(queue[0]?.text, 'first @file.txt');
    assert.deepEqual(queue[0]?.skills, ['review']);
    assert.equal(queue[1]?.text, 'second');
    assert.deepEqual(queue[1]?.skills, ['ship']);
    assert.equal(sent.length, 0, 'queueing never starts a turn by itself');
  } finally {
    sessions.dispose();
    globalThis.fetch = originalFetch;
    storage.clear();
  }
});

test('attachment-only messages can be queued and promoted to a steer', async () => {
  const storage = installGlobals();
  const sent: SentBody[] = [];
  const server = installFetch(sent);
  const sessions = makeSessions();
  seedSession(sessions);
  try {
    sessions.setTextDrafts('ses_1', [textDraft() as never]);
    sessions.setSkillDrafts('ses_1', ['review']);
    assert.equal(await sessions.enqueueCurrentSend('ses_1', ''), true);
    const item = sessions.queuedBySession.value['ses_1']?.[0];
    assert.equal(item?.text, '');
    assert.equal(server.items.length, 1);
    assert.deepEqual(server.items[0]?.attachment_ids, ['att_uploaded_1']);
    assert.deepEqual(server.items[0]?.skills, ['review']);

    // Promote hits the server promote route instead of sending locally.
    const ok = await sessions.sendQueuedNow('ses_1', item!.id);
    assert.equal(ok, true);
    assert.deepEqual(server.promoted, [item!.id]);
    assert.equal(server.items.length, 0);
    assert.equal(sent.length, 0, 'promote is a steer, not a client-side send');
    await waitFor(() => sessions.queuedBySession.value['ses_1'] === undefined, 'queue mirror cleared');
  } finally {
    sessions.dispose();
    globalThis.fetch = originalFetch;
    storage.clear();
  }
});

test('editing a queued item restores drafts and deletes the server item', async () => {
  const storage = installGlobals();
  const sent: SentBody[] = [];
  const server = installFetch(sent);
  const sessions = makeSessions();
  seedSession(sessions);
  try {
    sessions.setTextDrafts('ses_1', [textDraft() as never]);
    sessions.setSkillDrafts('ses_1', ['review']);
    assert.equal(await sessions.enqueueCurrentSend('ses_1', 'queued words'), true);
    const item = sessions.queuedBySession.value['ses_1']?.[0];
    assert.ok(item);
    const restored = sessions.editQueuedSend('ses_1', item!.id);
    assert.equal(restored?.id, item!.id);
    assert.equal(sessions.queuedBySession.value['ses_1'], undefined);
    assert.equal(sessions.drafts.value['ses_1'], 'queued words');
    assert.equal(sessions.textDrafts.value['ses_1']?.[0]?.content, 'pasted body');
    assert.deepEqual(sessions.skillDrafts.value['ses_1'], ['review']);
    await waitFor(() => server.items.length === 0, 'server item deleted on edit');
    assert.deepEqual(server.deleted, [item!.id]);
  } finally {
    sessions.dispose();
    globalThis.fetch = originalFetch;
    storage.clear();
  }
});

test('queued items can be patched and removed on the server', async () => {
  const storage = installGlobals();
  const sent: SentBody[] = [];
  const server = installFetch(sent);
  const sessions = makeSessions();
  seedSession(sessions);
  try {
    assert.equal(
      await sessions.enqueueQueuedSend('ses_1', { text: 'one', payloads: [], images: [], texts: [], skills: [] }) !== null,
      true,
    );
    const item = sessions.queuedBySession.value['ses_1']?.[0];
    assert.ok(item);
    assert.equal(await sessions.updateQueuedSend('ses_1', item!.id, { text: 'one (edited)' }), true);
    await waitFor(() => server.items[0]?.content === 'one (edited)', 'patch reached the server');
    assert.deepEqual(server.patched, [item!.id]);

    assert.equal(await sessions.removeQueuedSend('ses_1', item!.id), true);
    await waitFor(() => server.items.length === 0, 'delete reached the server');
    assert.deepEqual(server.deleted, [item!.id]);
  } finally {
    sessions.dispose();
    globalThis.fetch = originalFetch;
    storage.clear();
  }
});

test('steerCurrentSend posts /steer with uploads and clears the composer', async () => {
  const storage = installGlobals();
  const sent: SentBody[] = [];
  const server = installFetch(sent);
  const sessions = makeSessions();
  seedSession(sessions);
  try {
    sessions.updateDraft('ses_1', 'steer now');
    sessions.setTextDrafts('ses_1', [textDraft() as never]);
    sessions.setSkillDrafts('ses_1', ['review']);
    sessions.setStream('ses_1', {
      active: true,
      model: 'fake-default',
      thinking: '',
      content: '',
      tools: [],
      parts: [],
    });
    const ok = await sessions.steerCurrentSend('ses_1', 'steer now', [{ kind: 'file', target: 'a.txt' } as never]);
    assert.equal(ok, true);
    assert.equal(server.steered.length, 1);
    assert.equal(server.steered[0]?.content, 'steer now');
    assert.deepEqual(server.steered[0]?.attachment_ids, ['att_uploaded_1']);
    assert.deepEqual(server.steered[0]?.skills, ['review']);
    assert.deepEqual(server.steered[0]?.references, [{ kind: 'file', target: 'a.txt' }]);
    assert.equal(server.items.length, 0, 'a steer never enqueues');
    assert.equal(sessions.drafts.value['ses_1'], '');
    assert.deepEqual(sessions.textDrafts.value['ses_1'], []);
    assert.equal(sessions.streamingBySession.value['ses_1']?.active, true, 'the stream keeps running into the steer');
  } finally {
    sessions.dispose();
    globalThis.fetch = originalFetch;
    storage.clear();
  }
});

test('queue_updated pushes apply directly and refetch when they carry no items', async () => {
  const storage = installGlobals();
  const sent: SentBody[] = [];
  const server = installFetch(sent);
  const sessions = makeSessions();
  seedSession(sessions);
  try {
    sessions.applyQueueUpdated('ses_1', [
      {
        id: 'queue_9',
        session_id: 'ses_1',
        position: 1,
        content: 'from another client',
        attachment_ids: ['att_9'],
        skills: ['ship'],
        references: [{ ref_kind: 'file', target: 'b.txt' }],
        created_at: '2026-01-01T00:00:00Z',
      },
    ]);
    const pushed = sessions.queuedBySession.value['ses_1']?.[0];
    assert.equal(pushed?.text, 'from another client');
    assert.deepEqual(pushed?.payloads, [{ kind: 'file', target: 'b.txt' }]);
    assert.deepEqual(pushed?.attachmentIds, ['att_9']);
    assert.deepEqual(pushed?.skills, ['ship']);

    // A bare notification refetches the authoritative server list.
    server.items = [
      {
        id: 'queue_10',
        session_id: 'ses_1',
        position: 1,
        content: 'server truth',
        attachment_ids: [],
        skills: [],
        references: [],
        created_at: '2026-01-01T00:00:00Z',
      },
    ];
    sessions.applyQueueUpdated('ses_1');
    await waitFor(() => sessions.queuedBySession.value['ses_1']?.[0]?.text === 'server truth', 'queue refetched');
  } finally {
    sessions.dispose();
    globalThis.fetch = originalFetch;
    storage.clear();
  }
});

test('drafts stay in localStorage while the queue survives a reload on the server', async () => {
  const storage = installGlobals();
  const sent: SentBody[] = [];
  installFetch(sent);
  const first = makeSessions();
  seedSession(first);
  first.updateDraft('ses_1', 'draft that survives');
  first.setTextDrafts('ses_1', [textDraft() as never]);
  first.setSkillDrafts('ses_1', ['review']);
  const queued = await first.enqueueQueuedSend('ses_1', {
    text: 'queued @a.txt',
    payloads: [{ kind: 'file', target: 'a.txt' } as never],
    images: [],
    texts: [textDraft({ key: 'txt_q', content: 'queued body' }) as never],
    skills: ['ship'],
  });
  assert.ok(queued);
  first.flushPersistedDrafts('ses_1');
  const persistedRaw = storage.getItem(COMPOSER_DRAFT_STORAGE_PREFIX + 'ses_1') || '';
  assert.ok(!persistedRaw.includes('queued @a.txt'), 'the queue is not written to localStorage anymore');
  first.dispose();

  const restored = makeSessions();
  try {
    assert.equal(restored.drafts.value['ses_1'], 'draft that survives');
    assert.equal(restored.textDrafts.value['ses_1']?.[0]?.content, 'pasted body');
    assert.deepEqual(restored.skillDrafts.value['ses_1'], ['review']);
    assert.equal(restored.queuedBySession.value['ses_1'], undefined, 'queue loads from the server, not storage');
    await restored.refreshQueue('ses_1');
    const queue = restored.queuedBySession.value['ses_1'] || [];
    assert.equal(queue.length, 1);
    assert.equal(queue[0]?.text, 'queued @a.txt');
    assert.deepEqual(queue[0]?.payloads, [{ kind: 'file', target: 'a.txt' }]);
    assert.deepEqual(queue[0]?.skills, ['ship']);
    assert.equal(queue[0]?.attachmentIds?.length, 1, 'the uploaded attachment id survives the reload');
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
    await sessions.enqueueQueuedSend('ses_1', { text: 'gone', payloads: [], images: [], texts: [], skills: [] });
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
