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
import { insertMessageByParent } from '../chatTimeline';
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
  ContextRefPayload,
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
  const renamingId = ref('');
  const renameDraft = ref('');

  const contextRequests = new Map<string, symbol>();
  const syncRequests = new Map<string, symbol>();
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
    } finally {
      if (syncRequests.get(sessionId) === request) syncRequests.delete(sessionId);
    }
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
    const progressNext = { ...uploadProgress.value };
    const acpChildrenNext = { ...acpChildrenBySession.value };
    const acpCommandsNext = { ...acpCommandsBySession.value };
    const acpControlsNext = { ...acpControlsBySession.value };
    const acpPlanNext = { ...acpPlanBySession.value };
    const acpElicitationsNext = { ...acpElicitationsBySession.value };
    for (const draft of imagesNext[sessionId] || []) URL.revokeObjectURL(draft.previewUrl);
    delete messages[sessionId];
    delete streams[sessionId];
    delete contexts[sessionId];
    delete draftsNext[sessionId];
    delete imagesNext[sessionId];
    delete textsNext[sessionId];
    delete skillsNext[sessionId];
    delete referencesNext[sessionId];
    delete progressNext[sessionId];
    delete acpChildrenNext[sessionId];
    delete acpCommandsNext[sessionId];
    delete acpControlsNext[sessionId];
    delete acpPlanNext[sessionId];
    delete acpElicitationsNext[sessionId];
    messagesBySession.value = messages;
    streamingBySession.value = streams;
    contextBySession.value = contexts;
    drafts.value = draftsNext;
    imageDrafts.value = imagesNext;
    textDrafts.value = textsNext;
    skillDrafts.value = skillsNext;
    referenceDrafts.value = referencesNext;
    uploadProgress.value = progressNext;
    acpChildrenBySession.value = acpChildrenNext;
    acpCommandsBySession.value = acpCommandsNext;
    acpControlsBySession.value = acpControlsNext;
    acpPlanBySession.value = acpPlanNext;
    acpElicitationsBySession.value = acpElicitationsNext;
    contextRequests.delete(sessionId);
    syncRequests.delete(sessionId);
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
  }

  function setImageDrafts(sessionId: string, items: ImageDraft[]) {
    imageDrafts.value = { ...imageDrafts.value, [sessionId]: items };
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
      deps.showNotice('Модель недоступна: ' + errorMessage(err));
      await refreshSessionContext(sessionId);
    }
  }

  async function updateSessionThinking(sessionId: string, thinking: string) {
    try {
      const updated = normalizeSession(await api.updateSession(sessionId, { thinking }));
      patchSession(sessionId, updated);
    } catch (err) {
      deps.showNotice('Режим thinking недоступен: ' + errorMessage(err));
    }
  }

  async function sendMessage(
    sessionId: string,
    text: string,
    attachmentIds: readonly string[] = [],
    skills: readonly string[] = [],
    references: readonly ContextRefPayload[] = [],
  ): Promise<boolean> {
    const session = sessions.value.find((item) => item.id === sessionId);
    const provider = session?.provider || '';
    const model = session?.model || '';
    if (!model) {
      deps.showNotice('Сначала выберите модель для этого чата.');
      return false;
    }
    const seq = (turnSeqBySession[sessionId] || 0) + 1;
    turnSeqBySession[sessionId] = seq;

    const tmpId = 'tmp_' + Date.now() + '_' + seq;
    const optimisticUser: MessageNode = {
      id: tmpId,
      session_id: sessionId,
      parent_id: '',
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
      const res = await api.sendMessage(sessionId, text, model, provider, '', attachmentIds, skills, references);
      flushLiveDeltas();
      // A newer send (the user steered) owns the message list now: reloading it
      // here would drop the optimistic bubble of a message the server has not
      // persisted yet and hide the steer from the history.
      if (turnSeqBySession[sessionId] !== seq) {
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
      deps.showNotice('Не отправлено: ' + errorMessage(err));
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
        deps.showNotice('Часть вложений не загрузилась. Черновик сохранён — можно повторить отправку.');
        return false;
      }
      ids = [...imagesUpload.ids, ...textsUpload.ids];
    }
    const previousDraft = drafts.value[sessionId] || '';
    if (previousDraft.trim() === text.trim()) {
      const next = { ...drafts.value };
      delete next[sessionId];
      drafts.value = next;
    }
    const sent = await sendMessage(sessionId, text, ids, skills, references);
    if (sent) {
      clearImageDrafts(sessionId);
      clearTextDrafts(sessionId);
      clearSkillDrafts(sessionId);
      refreshSessionContext(sessionId).catch(() => {});
    } else if (!drafts.value[sessionId] && previousDraft) {
      drafts.value = { ...drafts.value, [sessionId]: previousDraft };
    }
    return sent;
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
    const session = await api.createSession(
      'Сессия #' + (sessions.value.length + 1),
      deps.activeProjectRoot(),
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

  async function removeSession(session: Session) {
    if (!window.confirm(`Удалить сессию «${session.title}»? Это действие необратимо.`)) return;
    await api.deleteSession(session.id);
    sessions.value = sessions.value.filter((item) => item.id !== session.id);
    subagentTasks.value = subagentTasks.value.filter((task) => task.session_id !== session.id);
    dropSessionData(session.id);
    deps.closeTabsForSession(session.id);
    if (sessions.value.length === 0) {
      const created = await api.createSession('Новая сессия', deps.activeProjectRoot());
      addSession(created);
    }
    if (!deps.hasChatTab()) await openChatTab(sessions.value[0]);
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
    deps.openTab({ id: 'ctx:' + sessionId, kind: 'context', title: 'Контекст', sessionId });
    await refreshSessionContext(sessionId);
  }

  async function compactSession(sessionId: string) {
    const { provider, model } = sessionModelOf(sessionId);
    try {
      await api.compactSession(sessionId, provider, model);
      deps.showNotice('Сжатие запущено — контекст обновится по завершении');
    } catch (err) {
      deps.showNotice('Сжатие не запустилось: ' + errorMessage(err));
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
        stale ? 'Запрос уже закрыт или истёк' : 'Не удалось отправить решение: ' + message,
      );
      if (stale) void refreshApprovals();
    }
  }

  async function openBranchesModal() {
    const sessionId = activeBranchSessionId.value || sessions.value[0]?.id;
    if (sessionId) {
      const res = await api.sessionBranches(sessionId);
      activeBranchSessionId.value = sessionId;
      activeBranchHead.value = res.active_head_id;
      branchNodes.value = res.nodes;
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
      deps.showNotice('Не удалось переключить режим ACP: ' + errorMessage(err));
    }
  }

  async function setAcpConfig(sessionId: string, configId: string, value: unknown) {
    try {
      const snap = await api.acpSetConfig(sessionId, configId, value);
      applyAcpControls(sessionId, snap);
    } catch (err) {
      deps.showNotice('Не удалось обновить опцию ACP: ' + errorMessage(err));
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
      deps.showNotice('Не удалось отправить ответ агенту: ' + errorMessage(err));
    }
  }

  async function cancelSubagentTask(id: string) {
    try {
      await api.cancelSubagent(id);
      deps.showNotice('Остановка сабагента запрошена');
    } catch (err) {
      deps.showNotice('Не удалось остановить сабагента: ' + errorMessage(err));
    }
  }

  function dispose() {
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
    updateSessionModel,
    updateSessionThinking,
    sendMessage,
    sendChatMessage,
    cancelTurn,
    openChatTab,
    createNewChat,
    removeSession,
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
