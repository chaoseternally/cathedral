import { localizeSessionTitle, t } from '../i18n/index.ts';
import { computed, ref, shallowRef } from 'vue';
import { emptyStream, hydratedStream } from '../activeTurn';
import { prepareUpload } from '../attachments';
import {
  failApprovalSubmission,
  markApprovalSubmitting,
  pendingApprovals as activeApprovals,
  pruneApprovals,
  reconcileApprovals,
  resolveApproval as applyResolution,
  upsertApproval,
} from '../approvals';
import type { ApprovalEntry } from '../approvals';
import { api } from '../api';
import {
  editResendPayload,
  rememberHead,
  resolveSiblingHead,
  siblingByOffset,
} from '../branches';
import { insertMessageByParent } from '../chatTimeline';
import { checkpointForMessage } from '../checkpoints';
import { attachSkill, detachSkill } from '../composerSkills';
import { buildContextEstimate, sameReferencePayloads } from '../contextForecast';
import { errorMessage } from '../lib/errors';
import type { TabItem } from '../layout';
import { TEXT_ATTACHMENT_KIND } from '../textAttachments';
import type {
  AcpAvailableCommand,
  AcpChildSnapshot,
  AcpConfigOption,
  AcpControlsSnapshot,
  AcpElicitation,
  AcpModeInfo,
  AcpPlanEntry,
  ContextInfo,
  CheckpointPreview,
  ContextRefPayload,
  QueueItem,
  RewindMode,
  SessionCheckpoint,
  ImageDraft,
  MessageNode,
  PendingApproval,
  Session,
  StreamState,
  SubagentTask,
  TextDraft,
  UploadProgress,
} from '../types';

export interface SessionsDeps {
  showNotice(text: string): void;
  openTab(tab: TabItem): void;
  closeTabsForSession(sessionId: string): void;
  updateTabTitle(sessionId: string, title: string): void;
  hasChatTab(): boolean;
  activeProjectRoot(): string;
}

/** Immutable stream/turn state keyed by session; replaced wholesale on change. */
export { emptyStream };

/**
 * Upserts one ACP child snapshot by id: an existing child keeps its position
 * (start order), a new one is appended. Pure — the input list is not mutated.
 */
export function upsertAcpChild(
  list: readonly AcpChildSnapshot[],
  child: AcpChildSnapshot,
): AcpChildSnapshot[] {
  const index = list.findIndex((item) => item.id === child.id);
  if (index === -1) return [...list, child];
  const next = [...list];
  next[index] = child;
  return next;
}

/** One message queued while a turn streams, with everything it carried. */
export interface QueuedSend {
  id: string;
  text: string;
  payloads: ContextRefPayload[];
  images: ImageDraft[];
  texts: TextDraft[];
  skills: string[];
  /** Server-persisted attachment ids of this item (empty until uploaded). */
  attachmentIds?: string[];
  /** Server queue position, when known. */
  position?: number;
}

export type QueuedSendInput = Omit<QueuedSend, 'id'> & { id?: string };

/**
 * Enter submits unless Shift is held or an IME composition is in progress:
 * the keyCode 229 sentinel covers browsers that report the composing key
 * that way, where `isComposing` alone is not reliable.
 */
export function shouldSubmitOnEnter(event: {
  key: string;
  shiftKey?: boolean;
  isComposing?: boolean;
  keyCode?: number;
}): boolean {
  return event.key === 'Enter' && !event.shiftKey && !event.isComposing && event.keyCode !== 229;
}

/**
 * Cmd/Ctrl+Enter while a turn streams steers it immediately instead of
 * queueing: the native loop stops softly between steps, ACP turns cancel
 * with their partial work preserved, and this message launches next.
 */
export function isSteerShortcut(event: {
  key: string;
  metaKey?: boolean;
  ctrlKey?: boolean;
  isComposing?: boolean;
  keyCode?: number;
}): boolean {
  return event.key === 'Enter' && Boolean(event.metaKey || event.ctrlKey) && !event.isComposing && event.keyCode !== 229;
}

export const COMPOSER_DRAFT_STORAGE_PREFIX = 'cathedral:composer-drafts:v1:';
/** Text attachments larger than this are kept in memory only, never persisted. */
export const MAX_PERSISTED_TEXT_CONTENT_BYTES = 512 * 1024;


export interface PersistedSessionDraft {
  v: 1;
  text: string;
  skills: string[];
  texts: TextDraft[];
}

/** Returns the persistable copy of a text draft, or null when it is too large to store safely. */
export function serializePersistedTextDraft(draft: TextDraft): TextDraft | null {
  const content = typeof draft.content === 'string' ? draft.content : '';
  const approxBytes = typeof draft.bytes === 'number' ? draft.bytes : content.length;
  if (approxBytes > MAX_PERSISTED_TEXT_CONTENT_BYTES || content.length > MAX_PERSISTED_TEXT_CONTENT_BYTES) {
    // An already-uploaded attachment can be re-sent by id after a reload, so
    // its metadata is worth keeping even when the body is not.
    if (!draft.attachmentId) return null;
    return {
      key: draft.key,
      name: draft.name,
      mime: draft.mime,
      content: '',
      bytes: draft.bytes,
      lines: draft.lines,
      attachmentId: draft.attachmentId,
    };
  }
  const copy: TextDraft = {
    key: draft.key,
    name: draft.name,
    mime: draft.mime,
    content,
    bytes: draft.bytes,
    lines: draft.lines,
  };
  if (draft.attachmentId) copy.attachmentId = draft.attachmentId;
  return copy;
}

function asRecord(value: unknown): Record<string, unknown> | null {
  return value && typeof value === 'object' && !Array.isArray(value) ? (value as Record<string, unknown>) : null;
}

function parsePersistedTextDraft(value: unknown): TextDraft | null {
  const record = asRecord(value);
  if (!record || typeof record.key !== 'string' || typeof record.name !== 'string') return null;
  const content = typeof record.content === 'string' ? record.content : '';
  return {
    key: record.key,
    name: record.name,
    mime: typeof record.mime === 'string' ? record.mime : 'text/plain',
    content,
    bytes: typeof record.bytes === 'number' ? record.bytes : content.length,
    lines: typeof record.lines === 'number' ? record.lines : content.split('\n').length,
    ...(typeof record.attachmentId === 'string' ? { attachmentId: record.attachmentId } : {}),
  };
}

export function useSessions(deps: SessionsDeps) {
  const sessions = shallowRef<Session[]>([]);
  const messagesBySession = shallowRef<Record<string, MessageNode[]>>({});
  const drafts = ref<Record<string, string>>({});
  const imageDrafts = shallowRef<Record<string, ImageDraft[]>>({});
  const textDrafts = shallowRef<Record<string, TextDraft[]>>({});
  /** Skill names attached to the next turn of each session, in pick order. */
  const skillDrafts = shallowRef<Record<string, string[]>>({});
  /**
   * `@` reference payloads of the next turn, mirrored from the composer
   * (which derives them from the draft text). The forecast reads them here;
   * the composer owns the text they were extracted from.
   */
  const referenceDrafts = shallowRef<Record<string, ContextRefPayload[]>>({});
  /** Messages queued while a turn streams, per session, in submit order. */
  const queuedBySession = shallowRef<Record<string, QueuedSend[]>>({});
  const uploadProgress = ref<Record<string, UploadProgress>>({});
  const streamingBySession = shallowRef<Record<string, StreamState>>({});
  const contextBySession = shallowRef<Record<string, ContextInfo>>({});
  const approvals = shallowRef<ApprovalEntry[]>([]);
  /**
   * Chats are workspace-scoped, so requests made by chats of another
   * workspace stay out of the current sidebar. Subagent requests carry the
   * task id and belong to the parent chat that spawned them.
   */
  const pendingApprovals = computed(() => {
    const known = new Set(sessions.value.map((session) => session.id));
    for (const task of subagentTasks.value) {
      if (known.has(task.session_id)) known.add(task.id);
    }
    return activeApprovals(approvals.value).filter((entry) => known.has(entry.session_id));
  });
  const subagentTasks = shallowRef<SubagentTask[]>([]);
  /** Live-only ACP child snapshots per parent session, in start order. */
  const acpChildrenBySession = shallowRef<Record<string, AcpChildSnapshot[]>>({});
  /** Slash commands the ACP agent advertised per session (`acp_commands_updated`). */
  const acpCommandsBySession = shallowRef<Record<string, AcpAvailableCommand[]>>({});
  /** Live ACP modes & config options per session. */
  const acpControlsBySession = shallowRef<
    Record<string, { modes: AcpModeInfo[]; current_mode_id: string; config_options: AcpConfigOption[] }>
  >({});
  /** Live ACP plan entries per session (`acp_plan_updated`). */
  const acpPlanBySession = shallowRef<Record<string, AcpPlanEntry[]>>({});
  /** Pending interactive ACP elicitations per session (`elicitation/create`). */
  const acpElicitationsBySession = shallowRef<Record<string, AcpElicitation[]>>({});
  const branchesOpen = ref(false);
  const branchNodes = shallowRef<MessageNode[]>([]);
  const activeBranchHead = ref('');
  const activeBranchSessionId = ref('');
  /** Full message tree per session (`GET .../branches`), feeding the variant switchers. */
  const branchNodesBySession = shallowRef<Record<string, MessageNode[]>>({});
  /** Last visited leaf per tree node, per session: sibling switches restore it. */
  const branchHeadMemoryBySession = shallowRef<Record<string, Record<string, string>>>({});
  /** File checkpoints per session (`GET .../checkpoints`), feeding Rewind. */
  const checkpointsBySession = shallowRef<Record<string, SessionCheckpoint[]>>({});
  /** Safety checkpoint of the latest file rewind per session: the undo target. */
  const rewindUndoBySession = shallowRef<Record<string, string>>({});
  const renamingId = ref('');
  const renameDraft = ref('');

  const contextRequests = new Map<string, symbol>();
  const syncRequests = new Map<string, symbol>();
  const branchRequests = new Map<string, Promise<MessageNode[]>>();
  const persistTimers = new Map<string, ReturnType<typeof setTimeout>>();

  function draftStorage(): Storage | null {
    try {
      return (globalThis as { localStorage?: Storage }).localStorage ?? null;
    } catch {
      return null;
    }
  }

  function setTimer(callback: () => void, delay: number): ReturnType<typeof setTimeout> {
    const host = typeof window !== 'undefined' ? window : globalThis;
    return host.setTimeout(callback, delay) as ReturnType<typeof setTimeout>;
  }

  function clearTimer(timer: ReturnType<typeof setTimeout> | undefined) {
    const host = typeof window !== 'undefined' ? window : globalThis;
    host.clearTimeout(timer as never);
  }

  function buildPersistedDraft(sessionId: string): PersistedSessionDraft | null {
    const text = drafts.value[sessionId] || '';
    const skills = [...(skillDrafts.value[sessionId] || [])];
    const texts = (textDrafts.value[sessionId] || [])
      .map(serializePersistedTextDraft)
      .filter((draft): draft is TextDraft => Boolean(draft));
    // The queue itself is server state (session_queue); localStorage keeps
    // only the composer drafts, exactly as before for text/skills/texts.
    if (!text && skills.length === 0 && texts.length === 0) return null;
    return { v: 1, text, skills, texts };
  }

  function persistDraftsForSession(sessionId: string) {
    const storage = draftStorage();
    if (!storage) return;
    const key = COMPOSER_DRAFT_STORAGE_PREFIX + sessionId;
    const payload = buildPersistedDraft(sessionId);
    try {
      if (!payload) storage.removeItem(key);
      else storage.setItem(key, JSON.stringify(payload));
    } catch {
      // Quota or private-mode failures must never break typing: drop the
      // persisted copy and keep the in-memory draft.
      try {
        storage.removeItem(key);
      } catch {
        // storage is unavailable; drafts simply stay in memory
      }
    }
  }

  function schedulePersistedDraft(sessionId: string) {
    if (!sessionId) return;
    clearTimer(persistTimers.get(sessionId));
    persistTimers.set(
      sessionId,
      setTimer(() => {
        persistTimers.delete(sessionId);
        persistDraftsForSession(sessionId);
      }, 300),
    );
  }

  function flushPersistedDrafts(sessionId?: string) {
    if (sessionId) {
      clearTimer(persistTimers.get(sessionId));
      persistTimers.delete(sessionId);
      persistDraftsForSession(sessionId);
      return;
    }
    for (const pending of [...persistTimers.keys()]) {
      clearTimer(persistTimers.get(pending));
      persistTimers.delete(pending);
      persistDraftsForSession(pending);
    }
  }

  function hydratePersistedDrafts() {
    const storage = draftStorage();
    if (!storage) return;
    const nextDrafts: Record<string, string> = {};
    const nextTexts: Record<string, TextDraft[]> = {};
    const nextSkills: Record<string, string[]> = {};
    for (let index = 0; index < storage.length; index += 1) {
      const key = storage.key(index);
      if (!key || !key.startsWith(COMPOSER_DRAFT_STORAGE_PREFIX)) continue;
      const sessionId = key.slice(COMPOSER_DRAFT_STORAGE_PREFIX.length);
      if (!sessionId) continue;
      let parsed: { v: 1; text: string; skills: string[]; texts: TextDraft[] } | null = null;
      try {
        const raw = storage.getItem(key);
        const record = raw ? asRecord(JSON.parse(raw)) : null;
        if (record && record.v === 1) {
          parsed = {
            v: 1,
            text: typeof record.text === 'string' ? record.text : '',
            skills: Array.isArray(record.skills)
              ? record.skills.filter((name): name is string => typeof name === 'string')
              : [],
            texts: Array.isArray(record.texts)
              ? record.texts.map(parsePersistedTextDraft).filter((draft): draft is TextDraft => Boolean(draft))
              : [],
          };
        }
      } catch {
        parsed = null;
      }
      if (!parsed) continue;
      if (parsed.text) nextDrafts[sessionId] = parsed.text;
      if (parsed.texts.length) nextTexts[sessionId] = parsed.texts;
      if (parsed.skills.length) nextSkills[sessionId] = parsed.skills;
    }
    if (Object.keys(nextDrafts).length) drafts.value = { ...drafts.value, ...nextDrafts };
    if (Object.keys(nextTexts).length) textDrafts.value = { ...textDrafts.value, ...nextTexts };
    if (Object.keys(nextSkills).length) skillDrafts.value = { ...skillDrafts.value, ...nextSkills };
  }

  hydratePersistedDrafts();
  const forecastTimers = new Map<string, number>();
  const turnSeqBySession: Record<string, number> = {};
  let flushLiveDeltas = () => {};

  function bindFlushDeltas(flush: () => void) {
    flushLiveDeltas = flush;
  }

  // Live-feed stream controls, wired by createWorkspace once the feed
  // exists: hydration drops the feed's buffered deltas and binds the
  // bubble to the detached turn id it resumes.
  let bindStreamTurn: (sessionId: string, messageId: string) => void = () => {};
  let clearStreamBuffer: (sessionId: string) => void = () => {};

  function bindStreamControls(
    bind: (sessionId: string, messageId: string) => void,
    clear: (sessionId: string) => void,
  ) {
    bindStreamTurn = bind;
    clearStreamBuffer = clear;
  }

  function setMessages(sessionId: string, messages: MessageNode[]) {
    messagesBySession.value = { ...messagesBySession.value, [sessionId]: messages };
  }

  /**
   * Applies one message pushed over the socket. The optimistic bubble of a
   * user message the server has now persisted is replaced instead of appended,
   * so steering shows the message once, not twice.
   */
  function applyServerMessage(sessionId: string, message: MessageNode) {
    const current = messagesBySession.value[sessionId];
    if (!current) {
      setMessages(sessionId, [message]);
      return;
    }
    const next = current.filter((item) => item.id !== message.id);
    const optimistic =
      message.author === 'user'
        ? next.findIndex((item) => item.id.startsWith('tmp_') && item.content === message.content)
        : -1;
    if (optimistic >= 0) {
      next.splice(optimistic, 1, message);
      setMessages(sessionId, next);
      return;
    }
    setMessages(sessionId, insertMessageByParent(next, message));
  }

  function setStream(sessionId: string, state: StreamState) {
    streamingBySession.value = { ...streamingBySession.value, [sessionId]: state };
  }

  /**
   * Re-attaches the live bubble to the daemon's active turn (or clears it
   * when the turn settled while this client was away). Buffered deltas are
   * dropped rather than flushed: the persisted draft already contains
   * everything checkpointed, and replaying the buffer on top of it would
   * duplicate text and tool calls.
   */
  function applyActiveTurn(sessionId: string, activeTurn: MessageNode | null | undefined) {
    const current = streamingBySession.value[sessionId];
    const next = hydratedStream(current, activeTurn ?? null, current?.started_at);
    if (activeTurn) {
      if (next !== current) clearStreamBuffer(sessionId);
      bindStreamTurn(sessionId, activeTurn.id);
    } else if (current?.active && !next.active) {
      clearStreamBuffer(sessionId);
    }
    setStream(sessionId, next);
  }

  /**
   * Reloads one chat from the daemon and re-attaches any detached turn.
   * Concurrent syncs (WS reconnect racing layout restore after an F5) are
   * sequenced: only the latest request applies its snapshot, so a stale
   * response resolving last cannot rewind the live bubble.
   */
  async function syncSessionMessages(sessionId: string) {
    const request = Symbol();
    syncRequests.set(sessionId, request);
    try {
      const res = await api.listMessages(sessionId);
      if (syncRequests.get(sessionId) !== request) return;
      setMessages(sessionId, res.messages);
      applyActiveTurn(sessionId, res.active_turn ?? null);
      void refreshQueue(sessionId);
    } finally {
      if (syncRequests.get(sessionId) === request) syncRequests.delete(sessionId);
    }
    await refreshBranchNodes(sessionId);
    await refreshSessionContext(sessionId);
  }

  function dropSessionData(sessionId: string) {
    const messages = { ...messagesBySession.value };
    const streams = { ...streamingBySession.value };
    const contexts = { ...contextBySession.value };
    const draftsNext = { ...drafts.value };
    const imagesNext = { ...imageDrafts.value };
    const textsNext = { ...textDrafts.value };
    const skillsNext = { ...skillDrafts.value };
    const referencesNext = { ...referenceDrafts.value };
    const queuedNext = { ...queuedBySession.value };
    const progressNext = { ...uploadProgress.value };
    const acpChildrenNext = { ...acpChildrenBySession.value };
    const acpCommandsNext = { ...acpCommandsBySession.value };
    const acpControlsNext = { ...acpControlsBySession.value };
    const acpPlanNext = { ...acpPlanBySession.value };
    const acpElicitationsNext = { ...acpElicitationsBySession.value };
    const branchNodesNext = { ...branchNodesBySession.value };
    const branchMemoryNext = { ...branchHeadMemoryBySession.value };
    const checkpointsNext = { ...checkpointsBySession.value };
    const rewindUndoNext = { ...rewindUndoBySession.value };
    for (const draft of imagesNext[sessionId] || []) URL.revokeObjectURL(draft.previewUrl);
    delete messages[sessionId];
    delete streams[sessionId];
    delete contexts[sessionId];
    delete draftsNext[sessionId];
    delete imagesNext[sessionId];
    delete textsNext[sessionId];
    delete skillsNext[sessionId];
    delete referencesNext[sessionId];
    delete queuedNext[sessionId];
    delete progressNext[sessionId];
    delete acpChildrenNext[sessionId];
    delete acpCommandsNext[sessionId];
    delete acpControlsNext[sessionId];
    delete acpPlanNext[sessionId];
    delete acpElicitationsNext[sessionId];
    delete branchNodesNext[sessionId];
    delete branchMemoryNext[sessionId];
    delete checkpointsNext[sessionId];
    delete rewindUndoNext[sessionId];
    messagesBySession.value = messages;
    streamingBySession.value = streams;
    contextBySession.value = contexts;
    drafts.value = draftsNext;
    imageDrafts.value = imagesNext;
    textDrafts.value = textsNext;
    skillDrafts.value = skillsNext;
    referenceDrafts.value = referencesNext;
    queuedBySession.value = queuedNext;
    uploadProgress.value = progressNext;
    acpChildrenBySession.value = acpChildrenNext;
    acpCommandsBySession.value = acpCommandsNext;
    acpControlsBySession.value = acpControlsNext;
    acpPlanBySession.value = acpPlanNext;
    acpElicitationsBySession.value = acpElicitationsNext;
    branchNodesBySession.value = branchNodesNext;
    branchHeadMemoryBySession.value = branchMemoryNext;
    checkpointsBySession.value = checkpointsNext;
    rewindUndoBySession.value = rewindUndoNext;
    branchRequests.delete(sessionId);
    contextRequests.delete(sessionId);
    syncRequests.delete(sessionId);
    clearTimer(persistTimers.get(sessionId));
    persistTimers.delete(sessionId);
    try {
      draftStorage()?.removeItem(COMPOSER_DRAFT_STORAGE_PREFIX + sessionId);
    } catch {
      // best-effort cleanup; a stale entry is pruned on the next persist
    }
    window.clearTimeout(forecastTimers.get(sessionId));
    forecastTimers.delete(sessionId);
  }

  function normalizeSession(session: Session): Session {
    return {
      ...session,
      thinking_by_model: Array.isArray(session.thinking_by_model) ? session.thinking_by_model : [],
    };
  }

  function setSessions(list: Session[]) {
    sessions.value = list.map(normalizeSession);
  }

  /**
   * Loads the chats of one workspace. The project id is part of the request so
   * the daemon returns only chats created in that workspace; without an active
   * project the unfiltered list is used.
   */
  async function loadSessions(projectId = ''): Promise<Session[]> {
    const res = await api.listSessions(projectId);
    setSessions(res.sessions);
    return sessions.value;
  }

  function addSession(session: Session, position: 'start' | 'end' = 'start') {
    const normalized = normalizeSession(session);
    sessions.value = position === 'start' ? [normalized, ...sessions.value] : [...sessions.value, normalized];
  }

  function patchSession(sessionId: string, updated: Session) {
    sessions.value = sessions.value.map((session) => (session.id === sessionId ? updated : session));
  }

  function sessionModelOf(sessionId: string): { provider: string; model: string } {
    const session = sessions.value.find((item) => item.id === sessionId);
    return { provider: session?.provider || '', model: session?.model || '' };
  }

  async function refreshSessionContext(sessionId: string) {
    if (!sessions.value.some((item) => item.id === sessionId)) return;
    const { provider, model } = sessionModelOf(sessionId);
    const draft = drafts.value[sessionId] || '';
    const request = Symbol();
    contextRequests.set(sessionId, request);
    try {
      // The forecast must price the whole pending turn, not just the typed
      // text: attached skills, resolved `@` references and text attachments
      // (uploaded ids and not-yet-uploaded draft bytes) all travel with the
      // send, so all of them are sent to the estimate endpoint here.
      const ctx = await api.sessionContextEstimate(
        sessionId,
        buildContextEstimate({
          provider,
          model,
          draft,
          skills: skillDrafts.value[sessionId] || [],
          references: referenceDrafts.value[sessionId] || [],
          textDrafts: textDrafts.value[sessionId] || [],
        }),
      );
      if (contextRequests.get(sessionId) === request) {
        contextBySession.value = { ...contextBySession.value, [sessionId]: ctx };
      }
    } finally {
      if (contextRequests.get(sessionId) === request) contextRequests.delete(sessionId);
    }
  }

  function scheduleForecast(sessionId: string) {
    window.clearTimeout(forecastTimers.get(sessionId));
    forecastTimers.set(
      sessionId,
      window.setTimeout(() => {
        forecastTimers.delete(sessionId);
        refreshSessionContext(sessionId).catch(() => {});
      }, 300),
    );
  }

  function updateDraft(sessionId: string, text: string) {
    drafts.value = { ...drafts.value, [sessionId]: text };
    // Only the edited session's forecast is stale; no deep watcher needed.
    scheduleForecast(sessionId);
    schedulePersistedDraft(sessionId);
  }

  function setImageDrafts(sessionId: string, items: ImageDraft[]) {
    imageDrafts.value = { ...imageDrafts.value, [sessionId]: items };
    schedulePersistedDraft(sessionId);
  }

  function addImageDrafts(sessionId: string, items: ImageDraft[]) {
    setImageDrafts(sessionId, [...(imageDrafts.value[sessionId] || []), ...items]);
  }

  function patchImageDraft(sessionId: string, key: string, patch: Partial<ImageDraft>) {
    const next = (imageDrafts.value[sessionId] || []).map((draft) =>
      draft.key === key ? { ...draft, ...patch } : draft,
    );
    setImageDrafts(sessionId, next);
  }

  function removeImageDraft(sessionId: string, key: string) {
    const items = imageDrafts.value[sessionId] || [];
    const removed = items.find((draft) => draft.key === key);
    if (removed) {
      URL.revokeObjectURL(removed.previewUrl);
      if (removed.attachmentId) api.deleteAttachment(sessionId, removed.attachmentId).catch(() => {});
    }
    setImageDrafts(sessionId, items.filter((draft) => draft.key !== key));
  }

  function clearImageDrafts(sessionId: string) {
    for (const draft of imageDrafts.value[sessionId] || []) URL.revokeObjectURL(draft.previewUrl);
    setImageDrafts(sessionId, []);
    const next = { ...uploadProgress.value };
    delete next[sessionId];
    uploadProgress.value = next;
  }

  function setTextDrafts(sessionId: string, items: TextDraft[]) {
    textDrafts.value = { ...textDrafts.value, [sessionId]: items };
    scheduleForecast(sessionId);
    schedulePersistedDraft(sessionId);
  }

  function addTextDraft(sessionId: string, item: TextDraft) {
    setTextDrafts(sessionId, [...(textDrafts.value[sessionId] || []), item]);
  }

  function patchTextDraft(sessionId: string, key: string, patch: Partial<TextDraft>) {
    setTextDrafts(
      sessionId,
      (textDrafts.value[sessionId] || []).map((draft) => (draft.key === key ? { ...draft, ...patch } : draft)),
    );
  }

  /**
   * Removes one text attachment. An already-uploaded file is deleted on the
   * server too, so a removed chip never leaves orphaned bytes behind.
   */
  function removeTextDraft(sessionId: string, key: string) {
    const items = textDrafts.value[sessionId] || [];
    const removed = items.find((draft) => draft.key === key);
    if (removed?.attachmentId) api.deleteAttachment(sessionId, removed.attachmentId).catch(() => {});
    setTextDrafts(sessionId, items.filter((draft) => draft.key !== key));
  }

  /**
   * Drops the drafts after a successful send. Uploaded files stay: the message
   * that was just persisted references them.
   */
  function clearTextDrafts(sessionId: string) {
    setTextDrafts(sessionId, []);
  }

  function setSkillDrafts(sessionId: string, names: string[]) {
    skillDrafts.value = { ...skillDrafts.value, [sessionId]: names };
    scheduleForecast(sessionId);
    schedulePersistedDraft(sessionId);
  }

  /**
   * Mirrors the composer's `@` payloads for the forecast. The composer
   * pushes on every change of the extracted mentions (including the first
   * catalog load that makes a draft token resolvable); an unchanged list is
   * a no-op so ordinary typing does not re-price the same references.
   */
  function setReferenceDrafts(sessionId: string, references: readonly ContextRefPayload[]) {
    const current = referenceDrafts.value[sessionId] || [];
    if (sameReferencePayloads(current, references)) return;
    referenceDrafts.value = {
      ...referenceDrafts.value,
      [sessionId]: references.map((ref) => ({ kind: ref.kind, target: ref.target })),
    };
    scheduleForecast(sessionId);
  }

  /** Attaches one skill to the next turn; a repeated pick is a no-op. */
  function addSkillDraft(sessionId: string, name: string) {
    setSkillDrafts(sessionId, attachSkill(skillDrafts.value[sessionId] || [], name));
  }

  function removeSkillDraft(sessionId: string, name: string) {
    setSkillDrafts(sessionId, detachSkill(skillDrafts.value[sessionId] || [], name));
  }

  /**
   * Skills are turn-scoped: a failed send keeps them so the retry still carries
   * the same instructions, so only a successful send clears them.
   */
  function clearSkillDrafts(sessionId: string) {
    setSkillDrafts(sessionId, []);
  }

  async function uploadPendingTexts(sessionId: string): Promise<{ ok: boolean; ids: string[] }> {
    const current = () => textDrafts.value[sessionId] || [];
    const uploadIds = () =>
      current().map((draft) => draft.attachmentId).filter((id): id is string => Boolean(id));
    const pending = current().filter((draft) => !draft.attachmentId);
    if (pending.length === 0) return { ok: true, ids: uploadIds() };
    let failed = false;
    for (const draft of pending) {
      try {
        patchTextDraft(sessionId, draft.key, { error: undefined });
        const uploaded = await api.uploadAttachment(sessionId, {
          kind: TEXT_ATTACHMENT_KIND,
          name: draft.name,
          mime: draft.mime,
          content: draft.content,
        });
        patchTextDraft(sessionId, draft.key, { attachmentId: uploaded.id, error: undefined });
      } catch (error) {
        failed = true;
        patchTextDraft(sessionId, draft.key, { error: errorMessage(error) });
      }
    }
    return { ok: !failed, ids: uploadIds() };
  }

  async function uploadPendingImages(sessionId: string): Promise<{ ok: boolean; ids: string[] }> {
    const current = () => imageDrafts.value[sessionId] || [];
    const pending = current().filter((draft) => !draft.attachmentId);
    if (pending.length === 0) {
      return { ok: true, ids: current().map((draft) => draft.attachmentId).filter((id): id is string => Boolean(id)) };
    }
    const progress: UploadProgress = { done: 0, total: pending.length, failed: 0 };
    uploadProgress.value = { ...uploadProgress.value, [sessionId]: { ...progress } };
    const queue = [...pending];
    let failed = false;

    const worker = async () => {
      for (;;) {
        const draft = queue.shift();
        if (!draft) return;
        try {
          patchImageDraft(sessionId, draft.key, { error: undefined });
          const payload = await prepareUpload(draft);
          const uploaded = await api.uploadAttachment(sessionId, payload);
          patchImageDraft(sessionId, draft.key, { attachmentId: uploaded.id, error: undefined });
        } catch (error) {
          failed = true;
          progress.failed += 1;
          patchImageDraft(sessionId, draft.key, { error: errorMessage(error) });
        } finally {
          progress.done += 1;
          uploadProgress.value = { ...uploadProgress.value, [sessionId]: { ...progress } };
        }
      }
    };

    await Promise.all([worker(), worker()]);
    return {
      ok: !failed,
      ids: current().map((draft) => draft.attachmentId).filter((id): id is string => Boolean(id)),
    };
  }

  async function refreshContextsForLoaded() {
    await Promise.all(Object.keys(contextBySession.value).map((id) => refreshSessionContext(id).catch(() => {})));
  }

  async function updateSessionModel(sessionId: string, provider: string, model: string) {
    try {
      const updated = normalizeSession(await api.updateSession(sessionId, { provider, model }));
      patchSession(sessionId, updated);
      await refreshSessionContext(sessionId);
    } catch (err) {
      deps.showNotice(t('modelUnavailable') + ' ' + errorMessage(err));
      await refreshSessionContext(sessionId);
    }
  }

  async function updateSessionThinking(sessionId: string, thinking: string) {
    try {
      const updated = normalizeSession(await api.updateSession(sessionId, { thinking }));
      patchSession(sessionId, updated);
    } catch (err) {
      deps.showNotice(t('thinkingModeUnavailable') + ' ' + errorMessage(err));
    }
  }

  async function sendMessage(
    sessionId: string,
    text: string,
    attachmentIds: readonly string[] = [],
    skills: readonly string[] = [],
    references: readonly ContextRefPayload[] = [],
    parentId = '',
  ): Promise<boolean> {
    const session = sessions.value.find((item) => item.id === sessionId);
    const provider = session?.provider || '';
    const model = session?.model || '';
    if (!model) {
      deps.showNotice(t('selectAModelForThisChat'));
      return false;
    }
    const seq = (turnSeqBySession[sessionId] || 0) + 1;
    turnSeqBySession[sessionId] = seq;

    const tmpId = 'tmp_' + Date.now() + '_' + seq;
    const optimisticUser: MessageNode = {
      id: tmpId,
      session_id: sessionId,
      parent_id: parentId,
      author: 'user',
      model: '',
      content: text,
      created_at: new Date().toISOString(),
    };
    flushLiveDeltas();
    setMessages(sessionId, [...(messagesBySession.value[sessionId] || []), optimisticUser]);
    setStream(sessionId, {
      active: true,
      model,
      thinking: '',
      content: '',
      tools: [],
      parts: [],
      started_at: Date.now(),
    });

    try {
      const res = await api.sendMessage(sessionId, text, model, provider, parentId, attachmentIds, skills, references);
      flushLiveDeltas();
      // A newer send (the user steered) owns the message list now: reloading it
      // here would drop the optimistic bubble of a message the server has not
      // persisted yet and hide the steer from the history.
      if (turnSeqBySession[sessionId] !== seq) {
        void refreshBranchNodes(sessionId);
        await refreshSessionContext(sessionId);
        return true;
      }
      if (res.assistant_message) {
        // Synchronous fallback (a daemon that ran the turn inline): the
        // reply is already settled, so reload and clear the bubble.
        setStream(sessionId, emptyStream());
        const listed = await api.listMessages(sessionId);
        setMessages(sessionId, listed.messages);
        applyActiveTurn(sessionId, listed.active_turn ?? null);
        void refreshBranchNodes(sessionId);
        await refreshSessionContext(sessionId);
        return true;
      }
      // 202 Accepted: the turn keeps running detached on the daemon and the
      // WebSocket `turn_done` finalizes the live bubble. Keep the stream
      // active — resetting it here is what used to blank a running turn.
      if (res.user_message) {
        const current = messagesBySession.value[sessionId] || [];
        if (!current.some((message) => message.id === res.user_message.id)) {
          const userMessage = res.user_message;
          setMessages(
            sessionId,
            current.map((message) => (message.id === tmpId ? userMessage : message)),
          );
        }
      }
      if (res.assistant_id) bindStreamTurn(sessionId, res.assistant_id);
      if (!streamingBySession.value[sessionId]?.active) {
        setStream(sessionId, {
          active: true,
          model,
          thinking: '',
          content: '',
          tools: [],
          parts: [],
          started_at: Date.now(),
        });
      }
      void refreshBranchNodes(sessionId);
      return true;
    } catch (err) {
      flushLiveDeltas();
      if (turnSeqBySession[sessionId] === seq) {
        // The request may have failed after the daemon started the turn
        // (connection lost mid-send): the detached turn is still running
        // there, so re-read the authoritative state and re-attach instead
        // of dropping the optimistic bubble and the live stream.
        try {
          const listed = await api.listMessages(sessionId);
          const persisted = (listed.messages || []).some(
            (message) => message.author === 'user' && message.content === text,
          );
          if (persisted) {
            setMessages(sessionId, listed.messages);
            applyActiveTurn(sessionId, listed.active_turn ?? null);
            void refreshBranchNodes(sessionId);
            return true;
          }
        } catch {
          // fall through to the refusal path below
        }
        setStream(sessionId, emptyStream());
      }
      // Sending was refused before the backend persisted anything: drop the
      // optimistic bubble and keep the draft so the user can retry.
      setMessages(
        sessionId,
        (messagesBySession.value[sessionId] || []).filter((message) => message.id !== tmpId),
      );
      deps.showNotice(t('notSent') + ' ' + errorMessage(err));
      refreshSessionContext(sessionId).catch(() => {});
      return false;
    }
  }

  async function sendChatMessage(
    sessionId: string,
    text: string,
    references: readonly ContextRefPayload[] = [],
  ): Promise<boolean> {
    const images = imageDrafts.value[sessionId] || [];
    const texts = textDrafts.value[sessionId] || [];
    const skills = skillDrafts.value[sessionId] || [];
    if (text.trim().length === 0 && images.length === 0 && texts.length === 0) return false;
    let ids: string[] = [];
    if (images.length > 0 || texts.length > 0) {
      // Both kinds are uploaded before the turn; ids already obtained on a
      // previous attempt are reused, so a retry never duplicates a file.
      const imagesUpload = images.length > 0 ? await uploadPendingImages(sessionId) : { ok: true, ids: [] };
      const textsUpload = texts.length > 0 ? await uploadPendingTexts(sessionId) : { ok: true, ids: [] };
      if (!imagesUpload.ok || !textsUpload.ok) {
        deps.showNotice(t('someAttachmentsFailedToUploadDraft'));
        return false;
      }
      ids = [...imagesUpload.ids, ...textsUpload.ids];
    }
    const previousDraft = drafts.value[sessionId] || '';
    if (previousDraft.trim() === text.trim()) {
      const next = { ...drafts.value };
      delete next[sessionId];
      drafts.value = next;
      schedulePersistedDraft(sessionId);
    }
    const sent = await sendMessage(sessionId, text, ids, skills, references);
    if (sent) {
      clearImageDrafts(sessionId);
      clearTextDrafts(sessionId);
      clearSkillDrafts(sessionId);
      refreshSessionContext(sessionId).catch(() => {});
    } else if (!drafts.value[sessionId] && previousDraft) {
      drafts.value = { ...drafts.value, [sessionId]: previousDraft };
      schedulePersistedDraft(sessionId);
    }
    return sent;
  }

  // ---------------------------------------------------------------------
  // Persistent server queue (session_queue on the daemon). The client only
  // mirrors it: mutations go through /api/sessions/:id/queue, attachments
  // are uploaded first so only ids travel, `queue_updated` pushes every
  // change to all clients, and the daemon itself drains the head item
  // after a completed turn — no browser needs to be open for that.
  // ---------------------------------------------------------------------

  /** Local File/preview cache per server item id, for edit-restore only. */
  const queueDraftCache = new Map<string, { images: ImageDraft[]; texts: TextDraft[] }>();

  function queueCacheKey(sessionId: string, id: string): string {
    return sessionId + '\0' + id;
  }

  function queueItemToSend(sessionId: string, item: QueueItem): QueuedSend {
    const cached = queueDraftCache.get(queueCacheKey(sessionId, item.id));
    return {
      id: item.id,
      text: item.content,
      payloads: (item.references || []).map((ref) => ({
        kind: (ref.kind || ref.ref_kind || 'file') as ContextRefPayload['kind'],
        target: ref.target,
      })),
      images: cached?.images || [],
      texts: cached?.texts || [],
      skills: [...(item.skills || [])],
      attachmentIds: [...(item.attachment_ids || [])],
      position: item.position,
    };
  }

  function setQueuedFromServer(sessionId: string, items: readonly QueueItem[]) {
    const next = { ...queuedBySession.value };
    if (items.length) next[sessionId] = items.map((item) => queueItemToSend(sessionId, item));
    else delete next[sessionId];
    queuedBySession.value = next;
  }

  /** Re-reads the daemon queue into local state; failures keep the mirror. */
  async function refreshQueue(sessionId: string): Promise<QueueItem[]> {
    if (!sessionId) return [];
    try {
      const res = await api.listQueue(sessionId);
      const items = res.items || [];
      setQueuedFromServer(sessionId, items);
      return items;
    } catch {
      return [];
    }
  }

  /** Applies a `queue_updated` push: items when carried, else a refetch. */
  function applyQueueUpdated(sessionId: string, items?: readonly QueueItem[]) {
    if (!sessionId) return;
    if (Array.isArray(items)) setQueuedFromServer(sessionId, items);
    else void refreshQueue(sessionId);
  }

  function removeQueuedLocal(sessionId: string, id: string) {
    const current = queuedBySession.value[sessionId] || [];
    const nextItems = current.filter((item) => item.id !== id);
    const next = { ...queuedBySession.value };
    if (nextItems.length) next[sessionId] = nextItems;
    else delete next[sessionId];
    queuedBySession.value = next;
  }

  function copyQueuedInput(input: QueuedSendInput): QueuedSend {
    return {
      id: input.id || '',
      text: input.text,
      payloads: input.payloads.map((ref) => ({ kind: ref.kind, target: ref.target })),
      images: [...input.images],
      texts: [...input.texts],
      skills: [...input.skills],
      attachmentIds: [...(input.attachmentIds || [])],
    };
  }

  /**
   * Uploads one item's own not-yet-uploaded attachments (ids already
   * obtained are reused) and returns every attachment id, or null when an
   * upload failed — the caller then keeps the composer drafts untouched.
   */
  async function uploadQueuedItemAttachments(
    sessionId: string,
    item: QueuedSend,
  ): Promise<string[] | null> {
    for (const draft of item.texts) {
      if (draft.attachmentId) continue;
      try {
        draft.error = undefined;
        const uploaded = await api.uploadAttachment(sessionId, {
          kind: TEXT_ATTACHMENT_KIND,
          name: draft.name,
          mime: draft.mime,
          content: draft.content,
        });
        draft.attachmentId = uploaded.id;
      } catch (error) {
        draft.error = errorMessage(error);
        deps.showNotice(t('someAttachmentsFailedToUploadDraft'));
        return null;
      }
    }
    for (const draft of item.images) {
      if (draft.attachmentId) continue;
      try {
        draft.error = undefined;
        const payload = await prepareUpload(draft);
        const uploaded = await api.uploadAttachment(sessionId, payload);
        draft.attachmentId = uploaded.id;
      } catch (error) {
        draft.error = errorMessage(error);
        deps.showNotice(t('someAttachmentsFailedToUploadDraft'));
        return null;
      }
    }
    return [
      ...(item.attachmentIds || []),
      ...item.images.map((draft) => draft.attachmentId).filter((id): id is string => Boolean(id)),
      ...item.texts.map((draft) => draft.attachmentId).filter((id): id is string => Boolean(id)),
    ].filter((id, index, all) => all.indexOf(id) === index);
  }

  /**
   * Appends one send to the session's server queue. Attachments upload
   * first, so the stored item references durable attachment ids only.
   */
  async function enqueueQueuedSend(
    sessionId: string,
    input: QueuedSendInput,
  ): Promise<QueuedSend | null> {
    const item = copyQueuedInput(input);
    if (
      !item.text.trim() &&
      item.images.length === 0 &&
      item.texts.length === 0 &&
      (item.attachmentIds || []).length === 0
    ) {
      return null;
    }
    const ids = await uploadQueuedItemAttachments(sessionId, item);
    if (ids === null) return null;
    try {
      const res = await api.enqueueQueue(sessionId, {
        content: item.text,
        attachment_ids: ids,
        skills: item.skills,
        references: item.payloads,
      });
      queueDraftCache.set(queueCacheKey(sessionId, res.item.id), {
        images: item.images,
        texts: item.texts,
      });
      const queued = queueItemToSend(sessionId, res.item);
      queuedBySession.value = {
        ...queuedBySession.value,
        [sessionId]: [...(queuedBySession.value[sessionId] || []), queued],
      };
      void refreshQueue(sessionId);
      return queued;
    } catch (error) {
      deps.showNotice(t('couldNotEnqueue') + ' ' + errorMessage(error));
      return null;
    }
  }

  /**
   * Snapshots the composer's current drafts into the server queue and
   * clears the composer for the next message. Clearing goes through the
   * plain setters, not `clearImageDrafts`: the cached copies keep their
   * preview URLs for a later edit-restore.
   */
  async function enqueueCurrentSend(
    sessionId: string,
    text: string,
    payloads: readonly ContextRefPayload[] = [],
  ): Promise<boolean> {
    const queued = await enqueueQueuedSend(sessionId, {
      text,
      payloads: [...payloads],
      images: imageDrafts.value[sessionId] || [],
      texts: textDrafts.value[sessionId] || [],
      skills: skillDrafts.value[sessionId] || [],
    });
    if (!queued) return false;
    updateDraft(sessionId, '');
    setImageDrafts(sessionId, []);
    setTextDrafts(sessionId, []);
    setSkillDrafts(sessionId, []);
    return true;
  }

  /** Deletes one queued item on the server; the mirror follows. */
  async function removeQueuedSend(sessionId: string, id: string): Promise<boolean> {
    removeQueuedLocal(sessionId, id);
    try {
      await api.deleteQueueItem(sessionId, id);
      queueDraftCache.delete(queueCacheKey(sessionId, id));
      void refreshQueue(sessionId);
      return true;
    } catch (error) {
      deps.showNotice(t('couldNotDequeue') + ' ' + errorMessage(error));
      void refreshQueue(sessionId);
      return false;
    }
  }

  /** Deletes every queued item of the session on the server. */
  async function clearQueuedSends(sessionId: string): Promise<boolean> {
    const current = queuedBySession.value[sessionId] || [];
    let ok = true;
    for (const item of current) {
      try {
        await api.deleteQueueItem(sessionId, item.id);
        queueDraftCache.delete(queueCacheKey(sessionId, item.id));
      } catch {
        ok = false;
      }
    }
    const next = { ...queuedBySession.value };
    delete next[sessionId];
    queuedBySession.value = next;
    void refreshQueue(sessionId);
    return ok;
  }

  /** Patches one queued item (text/metadata) on the server. */
  async function updateQueuedSend(
    sessionId: string,
    id: string,
    patch: { text?: string; skills?: readonly string[]; payloads?: readonly ContextRefPayload[] },
  ): Promise<boolean> {
    try {
      await api.updateQueueItem(sessionId, id, {
        ...(patch.text !== undefined ? { content: patch.text } : {}),
        ...(patch.skills ? { skills: [...patch.skills] } : {}),
        ...(patch.payloads ? { references: [...patch.payloads] } : {}),
      });
      void refreshQueue(sessionId);
      return true;
    } catch (error) {
      deps.showNotice(t('couldNotUpdateQueuedMessage') + ' ' + errorMessage(error));
      void refreshQueue(sessionId);
      return false;
    }
  }

  /**
   * Folds a steer/promote answer into the live stream: an idle start swaps
   * the optimistic bubble for the persisted user message and binds the new
   * assistant turn; a mid-turn steer keeps streaming (the steered turn's
   * deltas simply stop, the new turn's bind when they arrive).
   */
  function applySteerResponse(
    sessionId: string,
    res: { status?: string; assistant_id?: string; user_message?: MessageNode },
  ) {
    const { model } = sessionModelOf(sessionId);
    if (res.user_message) {
      const current = messagesBySession.value[sessionId] || [];
      const tmpIndex = current.findIndex(
        (message) => message.id.startsWith('tmp_') && message.content === res.user_message!.content,
      );
      if (tmpIndex >= 0) {
        const next = [...current];
        next[tmpIndex] = res.user_message;
        setMessages(sessionId, next);
      } else {
        applyServerMessage(sessionId, res.user_message);
      }
      if (res.assistant_id) bindStreamTurn(sessionId, res.assistant_id);
    }
    if (!streamingBySession.value[sessionId]?.active && model) {
      setStream(sessionId, {
        active: true,
        model,
        thinking: '',
        content: '',
        tools: [],
        parts: [],
        started_at: Date.now(),
      });
      if (res.assistant_id && res.status === 'streaming') bindStreamTurn(sessionId, res.assistant_id);
    }
  }

  /**
   * Steers the running turn with the composer's current drafts: uploads
   * attachments, posts /steer, and clears the composer on success. Native
   * turns stop softly between steps, ACP turns cancel at once — either way
   * the steered reply (thinking/tools included) persists first and this
   * message launches right after it.
   */
  async function steerCurrentSend(
    sessionId: string,
    text: string,
    payloads: readonly ContextRefPayload[] = [],
  ): Promise<boolean> {
    const { model } = sessionModelOf(sessionId);
    if (!model) {
      deps.showNotice(t('selectAModelForThisChat'));
      return false;
    }
    const item = copyQueuedInput({
      text,
      payloads: [...payloads],
      images: imageDrafts.value[sessionId] || [],
      texts: textDrafts.value[sessionId] || [],
      skills: skillDrafts.value[sessionId] || [],
    });
    const ids = await uploadQueuedItemAttachments(sessionId, item);
    if (ids === null) return false;
    const tmpId = 'tmp_' + Date.now() + '_steer';
    flushLiveDeltas();
    setMessages(sessionId, [
      ...(messagesBySession.value[sessionId] || []),
      {
        id: tmpId,
        session_id: sessionId,
        parent_id: '',
        author: 'user',
        model: '',
        content: text,
        created_at: new Date().toISOString(),
      },
    ]);
    if (!streamingBySession.value[sessionId]?.active) {
      setStream(sessionId, {
        active: true,
        model,
        thinking: '',
        content: '',
        tools: [],
        parts: [],
        started_at: Date.now(),
      });
    }
    try {
      const res = await api.steerSession(sessionId, {
        content: text,
        attachment_ids: ids,
        skills: item.skills,
        references: item.payloads,
      });
      applySteerResponse(sessionId, res);
      updateDraft(sessionId, '');
      setImageDrafts(sessionId, []);
      setTextDrafts(sessionId, []);
      setSkillDrafts(sessionId, []);
      refreshSessionContext(sessionId).catch(() => {});
      return true;
    } catch (error) {
      setMessages(
        sessionId,
        (messagesBySession.value[sessionId] || []).filter((message) => message.id !== tmpId),
      );
      deps.showNotice(t('couldNotSteerNow') + ' ' + errorMessage(error));
      return false;
    }
  }

  /** Promotes one queued item to an immediate steer (server-side). */
  async function sendQueuedNow(sessionId: string, id?: string): Promise<boolean> {
    const current = queuedBySession.value[sessionId] || [];
    const item = id ? current.find((entry) => entry.id === id) : current[0];
    if (!item) return false;
    removeQueuedLocal(sessionId, item.id);
    try {
      const res = await api.promoteQueueItem(sessionId, item.id);
      applySteerResponse(sessionId, res);
      queueDraftCache.delete(queueCacheKey(sessionId, item.id));
      void refreshQueue(sessionId);
      refreshSessionContext(sessionId).catch(() => {});
      return true;
    } catch (error) {
      deps.showNotice(t('couldNotSteerNow') + ' ' + errorMessage(error));
      void refreshQueue(sessionId);
      return false;
    }
  }

  /**
   * Restores one queued item into the composer and deletes it from the
   * server queue: its text (ahead of anything typed since), cached
   * attachments and skills become the live drafts again, ready to re-send
   * edited.
   */
  function editQueuedSend(sessionId: string, id: string): QueuedSend | null {
    const current = queuedBySession.value[sessionId] || [];
    const item = current.find((entry) => entry.id === id);
    if (!item) return null;
    removeQueuedLocal(sessionId, item.id);
    setImageDrafts(sessionId, [...(imageDrafts.value[sessionId] || []), ...item.images]);
    setTextDrafts(sessionId, [...(textDrafts.value[sessionId] || []), ...item.texts]);
    const skills = [...(skillDrafts.value[sessionId] || [])];
    for (const name of item.skills) if (!skills.includes(name)) skills.push(name);
    setSkillDrafts(sessionId, skills);
    const draft = drafts.value[sessionId] || '';
    const merged = !draft.trim() ? item.text : item.text ? `${item.text}\n${draft}` : draft;
    updateDraft(sessionId, merged);
    void api
      .deleteQueueItem(sessionId, item.id)
      .then(() => {
        queueDraftCache.delete(queueCacheKey(sessionId, item.id));
        void refreshQueue(sessionId);
      })
      .catch(() => {
        deps.showNotice(t('couldNotRemoveMessageFromQueue'));
        void refreshQueue(sessionId);
      });
    return item;
  }

  /**
   * The daemon drains the queue itself after a completed turn; the client
   * only re-reads its mirror here. Kept as the public drain entry point so
   * callers that probe after `turn_done` still converge on server state.
   */
  async function drainQueuedSends(sessionId: string): Promise<void> {
    await refreshQueue(sessionId);
  }

  async function cancelTurn(sessionId: string) {
    try {
      await api.cancelSession(sessionId);
    } catch {
      // ignore if already finished
    }
  }

  async function openChatTab(session: Session) {
    deps.openTab({ id: 'chat:' + session.id, kind: 'chat', title: session.title, sessionId: session.id });
    activeBranchSessionId.value = session.id;
    void refreshSubagentTasks(session.id);
    await syncSessionMessages(session.id);
  }

  async function createNewChat() {
    const root = deps.activeProjectRoot();
    if (!root) return;
    const session = await api.createSession(
      t('sessionNumber') + (sessions.value.length + 1),
      root,
    );
    addSession(session);
    await openChatTab(session);
    // Without a configured default model a new chat starts model-less, which
    // disables the composer. Inherit the model of the most recent chat that
    // has one so a second session is immediately sendable.
    if (!session.model) {
      const source = sessions.value.find((item) => item.id !== session.id && item.model);
      if (source) await updateSessionModel(session.id, source.provider, source.model);
    }
  }

  const pendingDeleteSession = ref<Session | null>(null);
  const deleteSessionBusy = ref(false);

  function removeSession(session: Session) {
    pendingDeleteSession.value = session;
  }

  function cancelDeleteSession() {
    if (deleteSessionBusy.value) return;
    pendingDeleteSession.value = null;
  }

  async function confirmDeleteSession() {
    const session = pendingDeleteSession.value;
    if (!session || deleteSessionBusy.value) return;
    deleteSessionBusy.value = true;
    try {
      await api.deleteSession(session.id);
      sessions.value = sessions.value.filter((item) => item.id !== session.id);
      subagentTasks.value = subagentTasks.value.filter((task) => task.session_id !== session.id);
      dropSessionData(session.id);
      deps.closeTabsForSession(session.id);
      if (sessions.value.length === 0 && deps.activeProjectRoot()) {
        const created = await api.createSession(t('newSession'), deps.activeProjectRoot());
        addSession(created);
      }
      if (sessions.value.length > 0 && !deps.hasChatTab()) await openChatTab(sessions.value[0]);
      pendingDeleteSession.value = null;
    } finally {
      deleteSessionBusy.value = false;
    }
  }

  async function forkMessage(sessionId: string, messageId: string) {
    const res = await api.forkSession(sessionId, messageId);
    addSession(res.session);
    await openChatTab(res.session);
    activeBranchHead.value = res.session.active_head_id;
  }

  function startRename(session: Session) {
    renamingId.value = session.id;
    renameDraft.value = session.title;
  }

  function cancelRename() {
    renamingId.value = '';
    renameDraft.value = '';
  }

  async function commitRename(session: Session) {
    const title = renameDraft.value.trim();
    if (!title) {
      cancelRename();
      return;
    }
    try {
      const updated = await api.renameSession(session.id, title);
      patchSession(session.id, updated);
      deps.updateTabTitle(session.id, updated.title);
    } finally {
      cancelRename();
    }
  }

  async function openContextTab(sessionId: string) {
    deps.openTab({ id: 'ctx:' + sessionId, kind: 'context', title: t('context'), sessionId });
    await refreshSessionContext(sessionId);
  }

  async function compactSession(sessionId: string) {
    const { provider, model } = sessionModelOf(sessionId);
    try {
      await api.compactSession(sessionId, provider, model);
      deps.showNotice(t('compactionStartedContextWillUpdateWhen'));
    } catch (err) {
      deps.showNotice(t('couldNotStartCompaction') + ' ' + errorMessage(err));
    }
  }

  function setApprovals(list: readonly PendingApproval[]) {
    approvals.value = pruneApprovals(list.reduce(upsertApproval, [] as ApprovalEntry[]));
  }

  function setApprovalEntries(list: ApprovalEntry[]) {
    approvals.value = pruneApprovals(list);
  }

  /** Re-reads the daemon queue after a reconnect or a stale local card. */
  async function refreshApprovals() {
    try {
      const res = await api.listApprovals();
      approvals.value = pruneApprovals(reconcileApprovals(approvals.value, res.approvals));
    } catch {
      // The WS feed stays authoritative when the daemon is briefly unreachable.
    }
  }

  async function resolveApproval(id: string, allow: boolean) {
    const entry = approvals.value.find((approval) => approval.id === id);
    if (!entry || entry.phase !== 'pending') return;
    approvals.value = markApprovalSubmitting(approvals.value, id, allow);
    try {
      const res = await api.resolveApproval(id, allow);
      // A 200 is the daemon's decision; the WS event is the same fact. Apply it
      // locally only if the socket has not delivered it yet.
      if (approvals.value.some((approval) => approval.id === id && approval.phase === 'submitting')) {
        approvals.value = applyResolution(approvals.value, id, res.allow);
      }
    } catch (err) {
      const message = errorMessage(err);
      const stale = /approval not found|\b404\b/i.test(message);
      approvals.value = failApprovalSubmission(approvals.value, id, message, stale);
      deps.showNotice(
        stale ? t('requestAlreadyClosedOrExpired') : t('couldNotSendDecision') + ' ' + message,
      );
      if (stale) void refreshApprovals();
    }
  }

  /**
   * Reloads the full message tree of one session for the variant switchers,
   * remembering the active head as the last visited leaf of its ancestors.
   * Concurrent calls share one request; failures keep the previous tree.
   */
  async function refreshBranchNodes(sessionId: string): Promise<MessageNode[]> {
    if (!sessionId) return [];
    const pending = branchRequests.get(sessionId);
    if (pending) return pending;
    const request = (async (): Promise<MessageNode[]> => {
      try {
        const res = await api.sessionBranches(sessionId);
        const nodes = res.nodes ?? [];
        branchNodesBySession.value = { ...branchNodesBySession.value, [sessionId]: nodes };
        branchHeadMemoryBySession.value = {
          ...branchHeadMemoryBySession.value,
          [sessionId]: rememberHead(
            branchHeadMemoryBySession.value[sessionId] || {},
            nodes,
            res.active_head_id,
          ),
        };
        if (activeBranchSessionId.value === sessionId) {
          branchNodes.value = nodes;
          activeBranchHead.value = res.active_head_id;
        }
        if (
          sessions.value.some(
            (session) => session.id === sessionId && session.active_head_id !== res.active_head_id,
          )
        ) {
          sessions.value = sessions.value.map((session) =>
            session.id === sessionId ? { ...session, active_head_id: res.active_head_id } : session,
          );
        }
        return nodes;
      } catch {
        return branchNodesBySession.value[sessionId] ?? [];
      } finally {
        branchRequests.delete(sessionId);
      }
    })();
    branchRequests.set(sessionId, request);
    return request;
  }

  /**
   * Switches to the sibling `offset` steps from `messageId` (`< k / N >`):
   * the remembered leaf of that sibling's subtree becomes the head.
   */
  async function switchVariant(sessionId: string, messageId: string, offset: number): Promise<boolean> {
    if (streamingBySession.value[sessionId]?.active) return false;
    let nodes = branchNodesBySession.value[sessionId] ?? [];
    if (!nodes.length) nodes = await refreshBranchNodes(sessionId);
    const sibling = siblingByOffset(nodes, messageId, offset);
    if (!sibling) return false;
    const headId = resolveSiblingHead(nodes, sibling.id, branchHeadMemoryBySession.value[sessionId]);
    if (!headId) return false;
    try {
      await api.switchBranch(sessionId, headId);
      if (activeBranchSessionId.value === sessionId) activeBranchHead.value = headId;
      await syncSessionMessages(sessionId);
      await refreshBranchNodes(sessionId);
      return true;
    } catch (err) {
      deps.showNotice(t('couldNotSwitchVariant') + ' ' + errorMessage(err));
      return false;
    }
  }

  /**
   * Replays an existing user message through the regenerate endpoint: no
   * duplicate user row is created, the new reply becomes its sibling.
   */
  async function regenerateMessage(
    sessionId: string,
    messageId: string,
    opts: { rewindFiles?: boolean } = {},
  ): Promise<boolean> {
    if (streamingBySession.value[sessionId]?.active) return false;
    if (opts.rewindFiles) {
      const rewound = await rewindFilesToMessage(sessionId, messageId);
      if (!rewound) return false;
    }
    const session = sessions.value.find((item) => item.id === sessionId);
    const model = session?.model || '';
    if (!model) {
      deps.showNotice(t('selectAModelForThisChat'));
      return false;
    }
    const seq = (turnSeqBySession[sessionId] || 0) + 1;
    turnSeqBySession[sessionId] = seq;
    try {
      const res = await api.regenerateMessage(sessionId, messageId);
      flushLiveDeltas();
      if (turnSeqBySession[sessionId] !== seq) return true;
      if (res.assistant_message) {
        setStream(sessionId, emptyStream());
        await syncSessionMessages(sessionId);
        return true;
      }
      if (res.assistant_id) bindStreamTurn(sessionId, res.assistant_id);
      if (!streamingBySession.value[sessionId]?.active) {
        setStream(sessionId, {
          active: true,
          model,
          thinking: '',
          content: '',
          tools: [],
          parts: [],
          started_at: Date.now(),
        });
      }
      // The head moved onto the replayed user message: reload so the old
      // reply leaves the active branch and the live draft re-attaches.
      await syncSessionMessages(sessionId).catch(() => {});
      await refreshBranchNodes(sessionId);
      return true;
    } catch (err) {
      flushLiveDeltas();
      deps.showNotice(t('couldNotRegenerate') + ' ' + errorMessage(err));
      await syncSessionMessages(sessionId).catch(() => {});
      return false;
    }
  }

  async function refreshCheckpoints(sessionId: string): Promise<SessionCheckpoint[]> {
    try {
      const res = await api.listCheckpoints(sessionId);
      const checkpoints = res.checkpoints ?? [];
      checkpointsBySession.value = { ...checkpointsBySession.value, [sessionId]: checkpoints };
      return checkpoints;
    } catch {
      return checkpointsBySession.value[sessionId] ?? [];
    }
  }

  async function previewRewind(
    sessionId: string,
    target: { target_message_id?: string; checkpoint_id?: string },
  ): Promise<CheckpointPreview | null> {
    try {
      return await api.rewindPreview(sessionId, target);
    } catch (err) {
      deps.showNotice(t('couldNotPreviewRewind') + ' ' + errorMessage(err));
      return null;
    }
  }

  /**
   * Runs one rewind: on a file restore the safety checkpoint becomes the
   * session's undo target; a restored prompt lands back in the composer
   * draft; the branch reloads so the moved head shows immediately.
   */
  async function rewindMessage(
    sessionId: string,
    payload: {
      target_message_id?: string;
      checkpoint_id?: string;
      mode: RewindMode;
      restore_prompt?: boolean;
    },
  ): Promise<boolean> {
    if (streamingBySession.value[sessionId]?.active) return false;
    try {
      const res = await api.rewind(sessionId, payload);
      if (res.safety_checkpoint_id) {
        rewindUndoBySession.value = { ...rewindUndoBySession.value, [sessionId]: res.safety_checkpoint_id };
      }
      if (res.restored_prompt) updateDraft(sessionId, res.restored_prompt);
      await syncSessionMessages(sessionId).catch(() => {});
      await refreshBranchNodes(sessionId);
      await refreshCheckpoints(sessionId);
      return true;
    } catch (err) {
      deps.showNotice(t('couldNotRewind') + ' ' + errorMessage(err));
      return false;
    }
  }

  /** Undoes the latest file rewind from its safety checkpoint. */
  async function undoRewind(sessionId: string): Promise<boolean> {
    const safetyId = rewindUndoBySession.value[sessionId];
    if (!safetyId) return false;
    return rewindMessage(sessionId, { checkpoint_id: safetyId, mode: 'files' });
  }

  function dismissRewindUndo(sessionId: string) {
    const next = { ...rewindUndoBySession.value };
    delete next[sessionId];
    rewindUndoBySession.value = next;
  }

  async function rewindFilesToCheckpoint(sessionId: string, messageId: string): Promise<boolean> {
    const checkpoints = await refreshCheckpoints(sessionId);
    const checkpoint = checkpointForMessage(checkpoints, messageId);
    if (!checkpoint?.git_available) {
      deps.showNotice(t('fileCheckpointUnavailableForThisTurn'));
      return false;
    }
    return rewindMessage(sessionId, { checkpoint_id: checkpoint.id, mode: 'files' });
  }

  async function rewindFilesToMessage(sessionId: string, messageId: string): Promise<boolean> {
    const messages = messagesBySession.value[sessionId] ?? [];
    const target = messages.find((item) => item.id === messageId);
    const userId =
      target?.author === 'user'
        ? target.id
        : (messages.find((item) => item.id === target?.parent_id)?.author === 'user' ? target?.parent_id : '');
    if (!userId) {
      deps.showNotice(t('fileCheckpointUnavailableForThisTurn'));
      return false;
    }
    return rewindFilesToCheckpoint(sessionId, userId);
  }

  /**
   * Edit & Resend: sends the edited text as a new sibling of `source` (same
   * parent), replaying its attachments, skills and `@` references.
   */
  async function editAndResendMessage(
    sessionId: string,
    source: MessageNode,
    text: string,
    opts: { rewindFiles?: boolean } = {},
  ): Promise<boolean> {
    if (streamingBySession.value[sessionId]?.active) return false;
    if (opts.rewindFiles) {
      const rewound = await rewindFilesToCheckpoint(sessionId, source.id);
      if (!rewound) return false;
    }
    const payload = editResendPayload(source);
    if (!text.trim() && payload.attachmentIds.length === 0) return false;
    const sent = await sendMessage(
      sessionId,
      text,
      payload.attachmentIds,
      payload.skills,
      payload.references,
      source.parent_id ?? '',
    );
    if (sent) {
      // The resend switched the branch under the edited message: reload the
      // authoritative chain (old downstream replies drop off the branch).
      await syncSessionMessages(sessionId).catch(() => {});
      await refreshBranchNodes(sessionId);
    }
    return sent;
  }

  async function openBranchesModal() {
    const sessionId = activeBranchSessionId.value || sessions.value[0]?.id;
    if (sessionId) {
      activeBranchSessionId.value = sessionId;
      await refreshBranchNodes(sessionId);
    }
    branchesOpen.value = true;
  }

  async function pickBranch(headId: string) {
    if (!activeBranchSessionId.value) return;
    const sessionId = activeBranchSessionId.value;
    await api.switchBranch(sessionId, headId);
    activeBranchHead.value = headId;
    await syncSessionMessages(sessionId);
  }

  async function refreshSubagentTasks(sessionId = '') {
    try {
      const res = await api.listSubagents(sessionId);
      subagentTasks.value = sessionId
        ? [...res.tasks, ...subagentTasks.value.filter((task) => task.session_id !== sessionId)]
        : res.tasks;
    } catch {
      // task list is best-effort; WS events keep it fresh
    }
  }

  function applySubagentTask(task: SubagentTask) {
    const index = subagentTasks.value.findIndex((item) => item.id === task.id);
    if (index === -1) subagentTasks.value = [task, ...subagentTasks.value];
    else {
      const next = [...subagentTasks.value];
      next[index] = task;
      subagentTasks.value = next;
    }
  }

  /** Upserts one ACP child snapshot within its parent session (new record for reactivity). */
  function applyAcpChild(sessionId: string, child: AcpChildSnapshot) {
    if (!sessionId || !child?.id) return;
    acpChildrenBySession.value = {
      ...acpChildrenBySession.value,
      [sessionId]: upsertAcpChild(acpChildrenBySession.value[sessionId] || [], child),
    };
  }

  /** Replaces the agent-advertised slash commands of one session wholesale. */
  function applyAcpCommands(sessionId: string, commands: readonly AcpAvailableCommand[]) {
    if (!sessionId) return;
    acpCommandsBySession.value = {
      ...acpCommandsBySession.value,
      [sessionId]: commands.map((command) => ({ ...command })),
    };
  }

  function applyAcpControls(
    sessionId: string,
    payload: {
      modes?: AcpModeInfo[];
      current_mode_id?: string;
      config_options?: AcpConfigOption[];
      commands?: AcpAvailableCommand[];
      plan?: AcpPlanEntry[];
      elicitations?: AcpElicitation[];
    },
  ) {
    if (!sessionId) return;
    const prev = acpControlsBySession.value[sessionId] || {
      modes: [],
      current_mode_id: '',
      config_options: [],
    };
    acpControlsBySession.value = {
      ...acpControlsBySession.value,
      [sessionId]: {
        modes: payload.modes ?? prev.modes,
        current_mode_id: payload.current_mode_id ?? prev.current_mode_id,
        config_options: payload.config_options ?? prev.config_options,
      },
    };
    if (payload.commands) {
      applyAcpCommands(sessionId, payload.commands);
    }
    if (payload.plan) {
      applyAcpPlan(sessionId, payload.plan);
    }
    if (payload.elicitations) {
      acpElicitationsBySession.value = {
        ...acpElicitationsBySession.value,
        [sessionId]: payload.elicitations.map((item) => ({ ...item })),
      };
    }
  }

  function applyAcpMode(sessionId: string, modeId: string) {
    if (!sessionId || !modeId) return;
    const prev = acpControlsBySession.value[sessionId] || {
      modes: [],
      current_mode_id: '',
      config_options: [],
    };
    acpControlsBySession.value = {
      ...acpControlsBySession.value,
      [sessionId]: { ...prev, current_mode_id: modeId },
    };
  }

  function applyAcpPlan(sessionId: string, entries: readonly AcpPlanEntry[]) {
    if (!sessionId) return;
    acpPlanBySession.value = {
      ...acpPlanBySession.value,
      [sessionId]: entries.map((entry) => ({ ...entry })),
    };
  }

  function applyAcpElicitationCreated(sessionId: string, elicitation: AcpElicitation) {
    if (!sessionId || !elicitation?.id) return;
    const current = acpElicitationsBySession.value[sessionId] || [];
    const next = current.filter((item) => item.id !== elicitation.id);
    next.push(elicitation);
    acpElicitationsBySession.value = {
      ...acpElicitationsBySession.value,
      [sessionId]: next,
    };
  }

  function applyAcpElicitationResolved(sessionId: string, id: string) {
    if (!id) return;
    if (sessionId && acpElicitationsBySession.value[sessionId]) {
      acpElicitationsBySession.value = {
        ...acpElicitationsBySession.value,
        [sessionId]: acpElicitationsBySession.value[sessionId].filter((item) => item.id !== id),
      };
      return;
    }
    const next: Record<string, AcpElicitation[]> = {};
    for (const [sid, list] of Object.entries(acpElicitationsBySession.value)) {
      next[sid] = list.filter((item) => item.id !== id);
    }
    acpElicitationsBySession.value = next;
  }

  async function refreshAcpControls(sessionId: string): Promise<AcpControlsSnapshot | null> {
    if (!sessionId) return null;
    try {
      const snap = await api.acpSessionControls(sessionId);
      applyAcpControls(sessionId, snap);
      return snap;
    } catch {
      return null;
    }
  }

  async function setAcpMode(sessionId: string, modeId: string) {
    try {
      const snap = await api.acpSetMode(sessionId, modeId);
      applyAcpControls(sessionId, snap);
    } catch (err) {
      deps.showNotice(t('couldNotChangeACPMode') + ' ' + errorMessage(err));
    }
  }

  async function setAcpConfig(sessionId: string, configId: string, value: unknown) {
    try {
      const snap = await api.acpSetConfig(sessionId, configId, value);
      applyAcpControls(sessionId, snap);
    } catch (err) {
      deps.showNotice(t('couldNotUpdateACPOption') + ' ' + errorMessage(err));
    }
  }

  async function resolveAcpElicitation(
    sessionId: string,
    id: string,
    action: 'accept' | 'decline' | 'cancel',
    content?: Record<string, unknown>,
  ) {
    try {
      await api.acpResolveElicitation(id, action, content);
      applyAcpElicitationResolved(sessionId, id);
    } catch (err) {
      deps.showNotice(t('couldNotSendReplyToAgent') + ' ' + errorMessage(err));
    }
  }

  async function cancelSubagentTask(id: string) {
    try {
      await api.cancelSubagent(id);
      deps.showNotice(t('requestedSubagentStop'));
    } catch (err) {
      deps.showNotice(t('couldNotStopSubagent') + ' ' + errorMessage(err));
    }
  }

  function dispose() {
    flushPersistedDrafts();
    for (const timer of persistTimers.values()) clearTimer(timer);
    persistTimers.clear();
    for (const timer of forecastTimers.values()) window.clearTimeout(timer);
    forecastTimers.clear();
    for (const items of Object.values(imageDrafts.value)) {
      for (const draft of items) URL.revokeObjectURL(draft.previewUrl);
    }
  }

  return {
    sessions,
    messagesBySession,
    drafts,
    imageDrafts,
    textDrafts,
    skillDrafts,
    addSkillDraft,
    removeSkillDraft,
    clearSkillDrafts,
    referenceDrafts,
    setReferenceDrafts,
    uploadProgress,
    streamingBySession,
    contextBySession,
    pendingApprovals,
    approvals,
    subagentTasks,
    acpChildrenBySession,
    acpCommandsBySession,
    acpControlsBySession,
    acpPlanBySession,
    acpElicitationsBySession,
    branchesOpen,
    branchNodes,
    activeBranchHead,
    activeBranchSessionId,
    branchNodesBySession,
    branchHeadMemoryBySession,
    refreshBranchNodes,
    switchVariant,
    regenerateMessage,
    editAndResendMessage,
    checkpointsBySession,
    rewindUndoBySession,
    refreshCheckpoints,
    previewRewind,
    rewindMessage,
    undoRewind,
    dismissRewindUndo,
    renamingId,
    renameDraft,
    setSessions,
    loadSessions,
    addSession,
    patchSession,
    normalizeSession,
    sessionModelOf,
    setMessages,
    applyServerMessage,
    setStream,
    applyActiveTurn,
    syncSessionMessages,
    bindStreamControls,
    dropSessionData,
    refreshSessionContext,
    scheduleForecast,
    refreshContextsForLoaded,
    updateDraft,
    setImageDrafts,
    addImageDrafts,
    patchImageDraft,
    removeImageDraft,
    clearImageDrafts,
    uploadPendingImages,
    setTextDrafts,
    addTextDraft,
    patchTextDraft,
    removeTextDraft,
    clearTextDrafts,
    uploadPendingTexts,
    setSkillDrafts,
    queuedBySession,
    enqueueQueuedSend,
    enqueueCurrentSend,
    removeQueuedSend,
    clearQueuedSends,
    updateQueuedSend,
    refreshQueue,
    applyQueueUpdated,
    sendQueuedNow,
    editQueuedSend,
    steerCurrentSend,
    drainQueuedSends,
    flushPersistedDrafts,
    updateSessionModel,
    updateSessionThinking,
    sendMessage,
    sendChatMessage,
    cancelTurn,
    openChatTab,
    createNewChat,
    removeSession,
    pendingDeleteSession,
    deleteSessionBusy,
    confirmDeleteSession,
    cancelDeleteSession,
    forkMessage,
    startRename,
    cancelRename,
    commitRename,
    openContextTab,
    compactSession,
    resolveApproval,
    setApprovals,
    setApprovalEntries,
    refreshApprovals,
    openBranchesModal,
    pickBranch,
    refreshSubagentTasks,
    applySubagentTask,
    applyAcpChild,
    applyAcpCommands,
    applyAcpControls,
    applyAcpMode,
    applyAcpPlan,
    applyAcpElicitationCreated,
    applyAcpElicitationResolved,
    refreshAcpControls,
    setAcpMode,
    setAcpConfig,
    resolveAcpElicitation,
    cancelSubagentTask,
    bindFlushDeltas,
    dispose,
  };
}
