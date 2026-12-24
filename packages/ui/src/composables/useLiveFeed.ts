import { t } from '../i18n/index.ts';
import { shallowRef, type ShallowRef } from 'vue';
import { api, connectWS, type WsConnection } from '../api';
import {
  markToolFinished,
  markToolStarted,
  resolveApproval,
  upsertApproval,
  type ApprovalEntry,
} from '../approvals';
import type {
  AcpAvailableCommand,
  AcpChildSnapshot,
  AcpConfigOption,
  AcpElicitation,
  AcpModeInfo,
  AcpPlanEntry,
  BackgroundJob,
  ContextInfo,
  CronRun,
  MessageNode,
  PluginAskRequest,
  PluginJob,
  ScopeGrantRequest,
  StreamState,
  SubagentTask,
  WsEvent,
} from '../types';
import { pluginAskFromEvent } from '../pluginJobs';
import { scopeGrantFromEvent } from '../pluginScopes';
import { appendTextPart, upsertToolPart } from '../turnParts';
import { emptyStream } from './useSessions';

export interface LiveFeedDeps {
  showNotice(text: string): void;
  streamingBySession: ShallowRef<Record<string, StreamState>>;
  approvals: ShallowRef<ApprovalEntry[]>;
  setApprovalEntries(list: ApprovalEntry[]): void;
  refreshApprovals(): void;
  applySubagentTask(task: SubagentTask): void;
  applyAcpChild(sessionId: string, child: AcpChildSnapshot): void;
  applyAcpCommands(sessionId: string, commands: readonly AcpAvailableCommand[]): void;
  applyAcpControls?(
    sessionId: string,
    payload: {
      modes?: AcpModeInfo[];
      current_mode_id?: string;
      config_options?: AcpConfigOption[];
      commands?: AcpAvailableCommand[];
    },
  ): void;
  applyAcpMode?(sessionId: string, modeId: string): void;
  applyAcpPlan?(sessionId: string, entries: readonly AcpPlanEntry[]): void;
  applyAcpRetry?(
    sessionId: string,
    payload: { attempt?: number; delay_ms?: number; message?: string; cleared?: boolean },
  ): void;
  applyAcpContext?(
    sessionId: string,
    payload: {
      used_tokens?: number;
      context_size?: number;
      cost_amount?: number;
      cost_currency?: string;
      provider?: string;
      model?: string;
    },
  ): void;
  applyAcpElicitationCreated?(sessionId: string, elicitation: AcpElicitation): void;
  applyAcpElicitationResolved?(sessionId: string, id: string): void;
  setMessages(sessionId: string, messages: MessageNode[]): void;
  /** Upserts one message the daemon persisted and pushed over the socket. */
  applyServerMessage(sessionId: string, message: MessageNode): void;
  refreshSessionContext(sessionId: string): Promise<void>;
  /** Live context snapshot, updated optimistically from usage frames. */
  contextBySession?: ShallowRef<Record<string, ContextInfo>>;
  /** Cached ACP children per session so tool_started can link pre-arrived children. */
  acpChildrenBySession?: ShallowRef<Record<string, AcpChildSnapshot[]>>;
  /** Sequenced session sync for context_compacted reloads. */
  syncSessionMessages?(sessionId: string): Promise<void>;
  /** Plugin WS frames are namespaced and routed outside the chat feed. */
  onPluginEvent?(event: WsEvent): void;
  /** Side-chat (`btw_*`) frames feed the overlay store, never the main turn. */
  onBtwEvent?(event: WsEvent): void;
  onConnected?(): void;
  onWorkspaceChanged?(event: WsEvent): void;
  onTurnDone?(event: WsEvent): void;
  /** The persistent session queue changed on the daemon. */
  onQueueUpdated?(event: WsEvent): void;
  /** A cron run snapshot arrived (running updates and the settled run). */
  onCronRunUpdated?(run: CronRun): void;
  /** A plugin background job snapshot arrived (`jobs/*` lifecycle). */
  onPluginJobUpdated?(job: PluginJob): void;
  /** A plugin is blocked in `ui/ask` waiting for the user. */
  onPluginAskRequested?(ask: PluginAskRequest): void;
  /** A pending `ui/ask` settled (answered, cancelled, timeout, plugin stop). */
  onPluginAskResolved?(askId: string): void;
  /** A plugin is blocked in `scopes/request_grant` waiting for user consent. */
  onScopeGrantRequested?(req: ScopeGrantRequest): void;
  /** A pending `scopes/request_grant` settled. */
  onScopeGrantResolved?(reqId: string): void;
}

interface DeltaBuffer {
  model: string;
  thinking: string;
  content: string;
  chunks: Array<{ kind: 'thinking' | 'text'; delta: string }>;
  /** Epoch ms the first delta of this batch was enqueued. */
  firstAt: number;
  /** Provider TTFT stamp carried by the deltas (0 until one arrives). */
  ttftMs: number;
  /** Tool-call argument characters in this batch (counted for TPS, never rendered). */
  toolArgsChars: number;
}

/**
 * WebSocket event pump. Token/thinking deltas are coalesced into one reactive
 * update per animation frame so a fast stream cannot trigger dozens of
 * Markdown reparses per second.
 */
export function useLiveFeed(deps: LiveFeedDeps) {
  const jobs = shallowRef<BackgroundJob[]>([]);
  const pending = new Map<string, DeltaBuffer>();
  /** The assistant message id of the turn each session is currently streaming. */
  const streamTurnIds = new Map<string, string>();
  /**
   * Output chunks that arrived before their tool_started (reordered or
   * coalesced frames): keyed by `${sessionId}\0${callId}`, flushed into the
   * tool the moment it starts instead of being silently dropped.
   */
  const pendingToolOutput = new Map<string, string[]>();
  /** Last hub sequence seen; a jump means the hub evicted frames for us. */
  let lastSeq = 0;
  const resyncInFlight = new Set<string>();
  const contextInFlight = new Set<string>();
  const contextQueued = new Set<string>();
  let raf = 0;
  let wsConn: WsConnection | null = null;

  function scheduleContextRefresh(sessionId: string) {
    if (!sessionId) return;
    if (contextInFlight.has(sessionId)) {
      contextQueued.add(sessionId);
      return;
    }
    contextInFlight.add(sessionId);
    deps
      .refreshSessionContext(sessionId)
      .catch(() => {})
      .finally(() => {
        contextInFlight.delete(sessionId);
        if (contextQueued.delete(sessionId)) {
          scheduleContextRefresh(sessionId);
        }
      });
  }

  function flushStreams() {
    raf = 0;
    if (!pending.size) return;
    const next = { ...deps.streamingBySession.value };
    for (const [sessionId, buffer] of pending) {
      const current = next[sessionId] || emptyStream();
      let parts = current.parts || [];
      for (const chunk of buffer.chunks) {
        parts = appendTextPart(parts, chunk.kind, chunk.delta);
      }
      next[sessionId] = {
        ...current,
        active: true,
        model: buffer.model || current.model,
        thinking: current.thinking + buffer.thinking,
        content: current.content + buffer.content,
        parts,
        first_token_at: current.first_token_at || buffer.firstAt,
        ttft_ms: current.ttft_ms || buffer.ttftMs || undefined,
        tool_args_chars: (current.tool_args_chars || 0) + buffer.toolArgsChars,
      };
    }
    pending.clear();
    deps.streamingBySession.value = next;
  }

  function scheduleFlush() {
    if (!raf) raf = requestAnimationFrame(flushStreams);
  }

  function enqueue(
    sessionId: string,
    delta: string,
    model: string,
    kind: 'thinking' | 'content',
    ttftMs = 0,
  ) {
    const buffer =
      pending.get(sessionId) ||
      { model: '', thinking: '', content: '', chunks: [], firstAt: Date.now(), ttftMs: 0, toolArgsChars: 0 };
    buffer.model = model || buffer.model;
    if (!buffer.ttftMs && ttftMs > 0) buffer.ttftMs = ttftMs;
    buffer[kind] += delta;
    const partKind = kind === 'thinking' ? 'thinking' : 'text';
    const last = buffer.chunks[buffer.chunks.length - 1];
    if (last && last.kind === partKind) last.delta += delta;
    else buffer.chunks.push({ kind: partKind, delta });
    pending.set(sessionId, buffer);
    scheduleFlush();
  }

  /** Tool-call argument deltas: counted for TPS and TTFT, never appended to parts. */
  function enqueueToolArgs(sessionId: string, delta: string, model: string, ttftMs = 0) {
    const buffer =
      pending.get(sessionId) ||
      { model: '', thinking: '', content: '', chunks: [], firstAt: Date.now(), ttftMs: 0, toolArgsChars: 0 };
    buffer.model = model || buffer.model;
    if (!buffer.ttftMs && ttftMs > 0) buffer.ttftMs = ttftMs;
    buffer.toolArgsChars += delta.length;
    pending.set(sessionId, buffer);
    scheduleFlush();
  }

  function updateStream(sessionId: string, update: (current: StreamState) => StreamState) {
    const current = deps.streamingBySession.value[sessionId] || emptyStream();
    deps.streamingBySession.value = {
      ...deps.streamingBySession.value,
      [sessionId]: update(current),
    };
  }

  function isStaleTurnEvent(ev: WsEvent): boolean {
    if (!ev.session_id || !ev.message_id) return false;
    const activeId = streamTurnIds.get(ev.session_id);
    return Boolean(activeId && activeId !== ev.message_id);
  }

  function onToolStarted(ev: WsEvent) {
    if (!ev.session_id || !ev.tool || isStaleTurnEvent(ev)) return;
    if (ev.message_id) streamTurnIds.set(ev.session_id, ev.message_id);
    if (pending.has(ev.session_id)) flushStreams();
    const preArrivedChild = ev.call_id
      ? deps.acpChildrenBySession?.value[ev.session_id]?.find((c) => c.call_id === ev.call_id)
      : undefined;
    updateStream(ev.session_id, (current) => {
      const tools = [...(current.tools || [])];
      const matchIdx = ev.call_id ? tools.findIndex((t) => t.call_id === ev.call_id) : -1;
      const previous = matchIdx >= 0 ? tools[matchIdx] : undefined;
      const started = {
        ...previous,
        call_id: ev.call_id,
        tool: ev.tool!,
        detail: ev.detail || previous?.detail || '',
        arguments: ev.arguments ?? previous?.arguments,
        status: previous?.status && previous.status !== 'running' ? previous.status : 'running',
        ...(previous?.child !== undefined
          ? { child: previous.child }
          : preArrivedChild !== undefined
            ? { child: preArrivedChild }
            : {}),
      };
      if (matchIdx >= 0) tools[matchIdx] = started;
      else tools.push(started);
      return {
        ...current,
        active: true,
        tools,
        parts: upsertToolPart(current.parts || [], started),
      };
    });
    if (ev.call_id) flushBufferedToolOutput(ev.session_id, ev.call_id, ev.tool);
  }

  const toolOutputKey = (sessionId: string, callId: string) => `${sessionId}\0${callId}`;

  function bufferToolOutput(sessionId: string, callId: string, chunk: string) {
    const key = toolOutputKey(sessionId, callId);
    let chunks = pendingToolOutput.get(key);
    if (!chunks) {
      if (pendingToolOutput.size >= 64) {
        const oldest = pendingToolOutput.keys().next().value;
        if (oldest !== undefined) pendingToolOutput.delete(oldest);
      }
      chunks = [];
      pendingToolOutput.set(key, chunks);
    }
    chunks.push(chunk);
    if (chunks.length > 128) chunks.shift();
  }

  function flushBufferedToolOutput(sessionId: string, callId: string, toolName: string) {
    const key = toolOutputKey(sessionId, callId);
    const chunks = pendingToolOutput.get(key);
    if (!chunks?.length) return;
    pendingToolOutput.delete(key);
    const buffered = chunks.join('');
    updateStream(sessionId, (current) => {
      const tools = [...(current.tools || [])];
      const matchIdx = tools.findIndex(
        (tool) => tool.call_id === callId || (tool.tool === toolName && tool.status === 'running'),
      );
      if (matchIdx < 0) return current;
      const previous = tools[matchIdx];
      const updated = {
        ...previous,
        output: ((previous.output || '') + buffered).slice(-256 * 1024),
      };
      tools[matchIdx] = updated;
      return { ...current, tools, parts: upsertToolPart(current.parts || [], updated) };
    });
  }

  function dropBufferedToolOutput(sessionId: string, callId?: string) {
    if (callId) {
      pendingToolOutput.delete(toolOutputKey(sessionId, callId));
      return;
    }
    const prefix = `${sessionId}\0`;
    for (const key of [...pendingToolOutput.keys()]) {
      if (key.startsWith(prefix)) pendingToolOutput.delete(key);
    }
  }

  function onToolOutput(ev: WsEvent) {
    if (!ev.session_id || !ev.chunk || isStaleTurnEvent(ev)) return;
    if (pending.has(ev.session_id)) flushStreams();
    const sessionId = ev.session_id;
    const current = deps.streamingBySession.value[sessionId];
    const known = current?.tools?.some(
      (tool) =>
        (ev.call_id && tool.call_id === ev.call_id) ||
        (!ev.call_id && tool.tool === ev.tool && tool.status === 'running'),
    );
    if (!known) {
      // tool_started has not landed yet (reordered frames): hold the chunk
      // for the start handler instead of losing the live output.
      if (ev.call_id) bufferToolOutput(sessionId, ev.call_id, ev.chunk);
      return;
    }
    updateStream(sessionId, (cur) => {
      const tools = [...(cur.tools || [])];
      const matchIdx = tools.findIndex(
        (tool) =>
          (ev.call_id && tool.call_id === ev.call_id) ||
          (!ev.call_id && tool.tool === ev.tool && tool.status === 'running'),
      );
      if (matchIdx < 0) return cur;
      const previous = tools[matchIdx];
      const updated = { ...previous, output: (previous.output || '') + ev.chunk };
      tools[matchIdx] = updated;
      return { ...cur, tools, parts: upsertToolPart(cur.parts || [], updated) };
    });
  }

  function onToolFinished(ev: WsEvent) {
    if (!ev.session_id || !ev.tool || isStaleTurnEvent(ev)) return;
    if (pending.has(ev.session_id)) flushStreams();
    // The finished frame carries the full output; buffered live chunks for
    // this call are superseded, not appended.
    if (ev.call_id) dropBufferedToolOutput(ev.session_id, ev.call_id);
    updateStream(ev.session_id, (current) => {
      const tools = [...(current.tools || [])];
      const matchIdx = tools.findIndex(
        (tool) =>
          (ev.call_id && tool.call_id === ev.call_id) ||
          (!ev.call_id && tool.tool === ev.tool && tool.status === 'running'),
      );
      const previous = matchIdx >= 0 ? tools[matchIdx] : undefined;
      const finished = {
        call_id: ev.call_id,
        tool: ev.tool!,
        detail: ev.detail || previous?.detail || '',
        arguments: ev.arguments ?? previous?.arguments,
        status: ev.status || 'ok',
        output: ev.output || previous?.output || '',
        duration_ms: ev.duration_ms,
        ...(previous?.child !== undefined ? { child: previous.child } : {}),
      };
      if (matchIdx >= 0) tools[matchIdx] = finished;
      else tools.push(finished);
      return { ...current, active: true, tools, parts: upsertToolPart(current.parts || [], finished) };
    });
  }

  function onAcpChild(sessionId: string, child: AcpChildSnapshot) {
    deps.applyAcpChild(sessionId, child);
    if (!child.call_id) return;
    updateStream(sessionId, (current) => {
      const tools = [...(current.tools || [])];
      const matchIdx = tools.findIndex((tool) => tool.call_id === child.call_id);
      if (matchIdx < 0) return current;
      const updated = { ...tools[matchIdx], child };
      tools[matchIdx] = updated;
      return { ...current, tools, parts: upsertToolPart(current.parts || [], updated) };
    });
  }

  /**
   * A turn finished, so its reply is persisted: swap the live bubble for the
   * real message. Steering needs this — the next turn may already be streaming
   * when the cancelled one lands, so only the stream this very turn produced is
   * cleared.
   */
  function onTurnDone(ev: WsEvent) {
    if (!ev.session_id) return;
    const sessionId = ev.session_id;
    if (ev.message) deps.applyServerMessage(sessionId, ev.message);
    const streamingId = streamTurnIds.get(sessionId);
    const settledId = ev.message?.id || ev.message_id;
    if (streamingId && settledId && streamingId !== settledId) return;
    streamTurnIds.delete(sessionId);
    pending.delete(sessionId);
    dropBufferedToolOutput(sessionId);
    deps.streamingBySession.value = {
      ...deps.streamingBySession.value,
      [sessionId]: emptyStream(),
    };
    scheduleContextRefresh(sessionId);
  }

  function onTurnCancelled(ev: WsEvent) {
    if (!ev.session_id) return;
    const sessionId = ev.session_id;
    if (ev.message) deps.applyServerMessage(sessionId, ev.message);
    const streamingId = streamTurnIds.get(sessionId);
    const cancelledId = ev.message?.id || ev.message_id;
    if (streamingId && cancelledId && streamingId !== cancelledId) return;
    streamTurnIds.delete(sessionId);
    pending.delete(sessionId);
    dropBufferedToolOutput(sessionId);
    deps.streamingBySession.value = {
      ...deps.streamingBySession.value,
      [sessionId]: emptyStream(),
    };
    scheduleContextRefresh(sessionId);
  }

  function applyUsageEvent(ev: WsEvent) {
    const store = deps.contextBySession;
    if (!store) return;
    const prev = store.value[ev.session_id!];
    if (!prev) return;
    const input = ev.input_tokens ?? prev.measured_input_tokens;
    const output = ev.output_tokens ?? prev.measured_output_tokens;
    const cacheRead = ev.cache_read_tokens ?? prev.measured_cache_read_tokens;
    const measured = input + output;
    const limit = ev.model_limit_tokens ?? prev.model_limit_tokens;
    const forecast =
      ev.model_limit_tokens !== undefined && measured === 0
        ? prev.forecast_tokens
        : measured + (prev.draft_tokens || 0);
    store.value = {
      ...store.value,
      [ev.session_id!]: {
        ...prev,
        measured_input_tokens: input,
        measured_output_tokens: output,
        measured_cache_read_tokens: cacheRead,
        measured_tokens: measured > 0 ? measured : prev.measured_tokens,
        total_tokens: measured > 0 ? measured : prev.total_tokens,
        forecast_tokens: forecast,
        model_limit_tokens: limit,
      },
    };
  }

  function handle(ev: WsEvent) {
    // The hub stamps a global sequence on every frame and evicts slow
    // clients by dropping their queue. A jump means this session missed
    // frames (often token deltas): resync its persisted state instead of
    // leaving a frozen bubble until the next reconnect. A seq going
    // backwards is a daemon restart — not a gap.
    if (typeof ev.seq === 'number') {
      if (
        lastSeq > 0 &&
        ev.seq > lastSeq + 1 &&
        ev.session_id &&
        deps.syncSessionMessages &&
        !resyncInFlight.has(ev.session_id)
      ) {
        const sessionId = ev.session_id;
        resyncInFlight.add(sessionId);
        deps
          .syncSessionMessages(sessionId)
          .catch(() => {})
          .finally(() => resyncInFlight.delete(sessionId));
      }
      if (ev.seq > lastSeq) lastSeq = ev.seq;
    }
    if (ev.type.startsWith('plugin:')) {
      try {
        deps.onPluginEvent?.(ev);
      } catch {
        // A broken plugin subscriber must not stop the chat event pump.
      }
      return;
    }
    if (ev.type.startsWith('btw_')) {
      try {
        deps.onBtwEvent?.(ev);
      } catch {
        // Same isolation as plugin frames: an overlay failure must not
        // stop token deltas for the main turn.
      }
      return;
    }
    if (ev.type === 'connected') {
      // Reconnect resyncs via onConnected; don't read the disconnect gap as
      // a fresh eviction on the first frames of the new socket.
      lastSeq = 0;
      deps.refreshApprovals();
      deps.onConnected?.();
    } else if (ev.type === 'workspace_changed') {
      deps.onWorkspaceChanged?.(ev);
    } else if (ev.type === 'cron_run_updated' && ev.run) {
      deps.onCronRunUpdated?.(ev.run);
    } else if (ev.type === 'plugin_job_updated' && ev.plugin_job) {
      deps.onPluginJobUpdated?.(ev.plugin_job);
    } else if (ev.type === 'plugin_ask_requested') {
      const ask = pluginAskFromEvent(ev);
      if (ask) deps.onPluginAskRequested?.(ask);
    } else if (ev.type === 'plugin_ask_resolved') {
      const askId = ev.ask_id || ev.id;
      if (askId) deps.onPluginAskResolved?.(askId);
    } else if (ev.type === 'scope_grant_requested') {
      const req = scopeGrantFromEvent(ev);
      if (req) deps.onScopeGrantRequested?.(req);
    } else if (ev.type === 'scope_grant_resolved') {
      const reqId = ev.req_id || ev.id;
      if (reqId) deps.onScopeGrantResolved?.(reqId);
    } else if (ev.type === 'queue_updated' && ev.session_id) {
      deps.onQueueUpdated?.(ev);
    } else if (ev.type === 'message_created' && ev.session_id && ev.message) {
      deps.applyServerMessage(ev.session_id, ev.message);
    } else if (ev.type === 'turn_done') {
      onTurnDone(ev);
      deps.onTurnDone?.(ev);
    } else if (ev.type === 'turn_cancelled') {
      onTurnCancelled(ev);
      deps.onTurnDone?.(ev);
    } else if (ev.type === 'thinking_delta' && ev.session_id && ev.delta) {
      if (ev.message_id) streamTurnIds.set(ev.session_id, ev.message_id);
      deps.applyAcpRetry?.(ev.session_id, { cleared: true });
      enqueue(ev.session_id, ev.delta, ev.model || '', 'thinking', ev.ttft_ms || 0);
    } else if (ev.type === 'token_delta' && ev.session_id && ev.delta) {
      if (ev.message_id) streamTurnIds.set(ev.session_id, ev.message_id);
      deps.applyAcpRetry?.(ev.session_id, { cleared: true });
      enqueue(ev.session_id, ev.delta, ev.model || '', 'content', ev.ttft_ms || 0);
    } else if (ev.type === 'tool_args_delta' && ev.session_id && ev.delta) {
      if (ev.message_id) streamTurnIds.set(ev.session_id, ev.message_id);
      enqueueToolArgs(ev.session_id, ev.delta, ev.model || '', ev.ttft_ms || 0);
    } else if (ev.type === 'tool_started') {
      if (ev.session_id) deps.applyAcpRetry?.(ev.session_id, { cleared: true });
      onToolStarted(ev);
      deps.setApprovalEntries(markToolStarted(deps.approvals.value, ev));
    } else if (ev.type === 'tool_output') {
      onToolOutput(ev);
    } else if (ev.type === 'tool_finished') {
      onToolFinished(ev);
      deps.setApprovalEntries(markToolFinished(deps.approvals.value, ev));
    } else if (ev.type === 'usage_updated' && ev.session_id) {
      applyUsageEvent(ev);
      scheduleContextRefresh(ev.session_id);
    } else if (ev.type === 'context_updated' && ev.session_id) {
      applyUsageEvent(ev);
      scheduleContextRefresh(ev.session_id);
    } else if (ev.type === 'approval_requested' && ev.approval) {
      deps.setApprovalEntries(upsertApproval(deps.approvals.value, ev.approval));
    } else if (ev.type === 'approval_resolved' && ev.id) {
      deps.setApprovalEntries(
        resolveApproval(deps.approvals.value, ev.id, ev.allow ?? false, ev.reason || 'user'),
      );
    } else if (ev.type === 'job_updated' && ev.job) {
      const index = jobs.value.findIndex((job) => job.id === ev.job!.id);
      if (index === -1) jobs.value = [ev.job, ...jobs.value];
      else {
        const next = [...jobs.value];
        next[index] = ev.job;
        jobs.value = next;
      }
    } else if (
      (ev.type === 'subagent_started' || ev.type === 'subagent_updated' || ev.type === 'subagent_finished') &&
      ev.task
    ) {
      deps.applySubagentTask(ev.task);
    } else if (
      (ev.type === 'acp_child_started' || ev.type === 'acp_child_updated' || ev.type === 'acp_child_finished') &&
      ev.session_id &&
      ev.child
    ) {
      onAcpChild(ev.session_id, ev.child);
    } else if (ev.type === 'acp_commands_updated' && ev.session_id && ev.commands) {
      deps.applyAcpCommands(ev.session_id, ev.commands);
    } else if (ev.type === 'acp_controls_updated' && ev.session_id) {
      deps.applyAcpControls?.(ev.session_id, {
        modes: ev.modes,
        current_mode_id: ev.current_mode_id,
        config_options: ev.config_options,
        commands: ev.commands,
      });
    } else if (ev.type === 'acp_mode_updated' && ev.session_id && ev.mode_id) {
      deps.applyAcpMode?.(ev.session_id, ev.mode_id);
    } else if (ev.type === 'acp_plan_updated' && ev.session_id && ev.entries) {
      deps.applyAcpPlan?.(ev.session_id, ev.entries);
    } else if (ev.type === 'acp_elicitation_created' && ev.session_id && ev.elicitation) {
      deps.applyAcpElicitationCreated?.(ev.session_id, ev.elicitation);
    } else if (ev.type === 'acp_elicitation_resolved' && ev.id) {
      deps.applyAcpElicitationResolved?.(ev.session_id || '', ev.id);
    } else if (ev.type === 'acp_compaction' && ev.session_id) {
      // Child-session compactions surface on their own card; only a compaction
      // of this session itself is worth a notice.
      if (!ev.child_session_id && ev.status === 'completed') {
        deps.showNotice(t('agentCompactedSessionContext'));
      } else if (!ev.child_session_id && ev.status === 'failed') {
        deps.showNotice(t('agentContextCompactionFailed') + ' ' + (ev.summary || t('unknownError')));
      }
    } else if (ev.type === 'acp_retry' && ev.session_id) {
      // On this event the wire `message` field is a string, not a MessageNode.
      deps.applyAcpRetry?.(ev.session_id, {
        attempt: ev.attempt,
        delay_ms: ev.delay_ms,
        message:
          typeof ev.message === 'string'
            ? (ev.message as unknown as string)
            : undefined,
        cleared: ev.cleared,
      });
    } else if (ev.type === 'acp_context' && ev.session_id) {
      deps.applyAcpContext?.(ev.session_id, {
        used_tokens: ev.used_tokens,
        context_size: ev.context_size,
        cost_amount: ev.cost_amount,
        cost_currency: ev.cost_currency,
        provider: ev.provider,
        model: ev.model,
      });
    } else if (ev.type === 'context_compact_failed' && ev.session_id) {
      deps.showNotice(t('compactionFailed') + ' ' + (ev.error || t('unknownError')));
    } else if (ev.type === 'context_compacted' && ev.session_id) {
      const sessionId = ev.session_id;
      if (deps.syncSessionMessages) {
        deps.syncSessionMessages(sessionId).catch(() => {});
      } else {
        api
          .listMessages(sessionId)
          .then((res) => deps.setMessages(sessionId, res.messages))
          .catch(() => {});
        deps.refreshSessionContext(sessionId).catch(() => {});
      }
    }
  }

  function start() {
    wsConn = connectWS(handle);
  }

  function stop() {
    wsConn?.stop();
    wsConn = null;
    if (raf) cancelAnimationFrame(raf);
    raf = 0;
    pending.clear();
    pendingToolOutput.clear();
    lastSeq = 0;
  }

  function send(data: unknown): boolean {
    return wsConn?.send(data) ?? false;
  }

  /** Binds the live bubble to a detached turn id (hydration after a reload). */
  function bindStreamTurn(sessionId: string, messageId: string) {
    if (sessionId && messageId) streamTurnIds.set(sessionId, messageId);
  }

  /**
   * Drops buffered deltas and the turn binding for a session without
   * flushing: hydration replaces the bubble wholesale from the persisted
   * draft, so replaying stale buffered deltas on top would duplicate text.
   */
  function clearStreamBuffer(sessionId: string) {
    pending.delete(sessionId);
    streamTurnIds.delete(sessionId);
    dropBufferedToolOutput(sessionId);
  }

  return { jobs, start, stop, send, handle, flushStreams, bindStreamTurn, clearStreamBuffer };
}
