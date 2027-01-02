import type {
  AcpAuthInfo,
  CheckpointPreview,
  CheckpointRewindResult,
  RewindMode,
  SessionCheckpoint,
  AcpControlsSnapshot,
  AcpLaunchData,
  AcpLaunchRequest,
  Attachment,
  AttachmentKind,
  BackgroundJob,
  CompactionConfig,
  ContextEstimateRequest,
  ContextInfo,
  CronJob,
  CronPermissionMode,
  CronRun,
  FileView,
  FsDirListing,
  GitChange,
  GitDiffResponse,
  GitStatus,
  HookExecutionLog,
  HookRule,
  McpServer,
  MessageNode,
  QueueItem,
  ReferenceSnapshot,
  ContextRefPayload,
  ModelInfo,
  PendingApproval,
  PluginAskAnswer,
  PluginScope,
  PluginScopeGrantInput,
  ScopeGrantAnswer,
  PluginInfo,
  PluginJob,
  PluginPortConflict,
  PolicyProfile,
  Project,
  ProviderStatus,
  ProvidersUsageResponse,
  Role,
  Session,
  SkillDetail,
  SkillMeta,
  SubagentTask,
  TerminalInfo,
  TerminalList,
  TreeNode,
  WorktreeActionResult,
  WorktreeBranches,
  WorktreeStatus,
  WsEvent,
} from './types';
import type { TerminalConfigPayload } from '../.flick/contract/Cathedral/Contract.js';

async function jsonFetch<T>(url: string, init?: RequestInit): Promise<T> {
  const res = await fetch(url, {
    headers: { 'Content-Type': 'application/json', ...(init?.headers || {}) },
    ...init,
  });
  if (!res.ok) {
    const txt = await res.text();
    throw new Error(`${res.status} ${txt}`);
  }
  return res.json() as Promise<T>;
}

export interface CronPayload {
  name: string;
  schedule: string;
  prompt: string;
  role_id?: string;
  workspace?: string;
  provider?: string;
  model?: string;
  thinking?: string;
  permission_mode?: CronPermissionMode;
  enabled?: boolean;
}

export const api = {
  health: () => jsonFetch<{ status: string; version: string; fake_llm: boolean }>('/api/health'),
  listModels: (refresh = false) =>
    jsonFetch<{ models: ModelInfo[]; errors: Record<string, string>; cached: boolean }>(
      `/api/models${refresh ? '?refresh=1' : ''}`,
    ),
  providers: () => jsonFetch<{ fake_llm: boolean; encrypted: boolean; providers: ProviderStatus[] }>('/api/providers'),
  providerUsage: (refresh = false) =>
    jsonFetch<ProvidersUsageResponse>(refresh ? '/api/providers/usage?refresh=1' : '/api/providers/usage'),
  clearProviderSecret: (providerId: string) =>
    jsonFetch<{ cleared: string }>(`/api/providers/${encodeURIComponent(providerId)}/secret`, { method: 'DELETE' }),
  codexOAuth: (action: 'start' | 'status' | 'cancel', id = '') =>
    jsonFetch<{ status: string; auth_url?: string; flow_id?: string; message?: string }>(
      `/api/providers/codex/oauth/${action}?id=${encodeURIComponent(id)}`, { method: 'POST' },
    ),
  acpAuthCheck: (provider: string, refresh = false) =>
    jsonFetch<AcpAuthInfo>(
      `/api/providers/acp-auth?provider=${encodeURIComponent(provider)}${refresh ? '&refresh=1' : ''}`,
    ),
  saveAcpLaunch: (payload: AcpLaunchRequest) =>
    jsonFetch<AcpLaunchData>('/api/providers/acp-launch', { method: 'POST', body: JSON.stringify(payload) }),
  saveSetting: (key: string, value: string) =>
    jsonFetch<{ saved: string }>('/api/settings', { method: 'POST', body: JSON.stringify({ key, value }) }),
  defaultModel: () =>
    jsonFetch<{ provider: string; model: string; thinking?: string }>('/api/settings/default-model'),
  saveDefaultModel: (provider: string, model: string, thinking = '') =>
    jsonFetch<{ provider: string; model: string; thinking?: string }>('/api/settings/default-model', {
      method: 'POST',
      body: JSON.stringify({ provider, model, thinking }),
    }),
  policyProfile: () => jsonFetch<PolicyProfile>('/api/settings/policy'),
  savePolicyProfile: (profile: PolicyProfile) =>
    jsonFetch<PolicyProfile>('/api/settings/policy', {
      method: 'POST',
      body: JSON.stringify(profile),
    }),
  // Terminal config lives behind the `cathedral-terminal` built-in plugin
  // (`/api/plugins/cathedral-terminal/api/config`); a disabled plugin 404s.
  terminalConfig: () => jsonFetch<TerminalConfigPayload>('/api/plugins/cathedral-terminal/api/config'),
  saveTerminalConfig: (config: string) =>
    jsonFetch<TerminalConfigPayload>('/api/plugins/cathedral-terminal/api/config', {
      method: 'POST',
      body: JSON.stringify({ config }),
    }),

  // Roles live in the `cathedral-subagents` built-in plugin; a disabled
  // plugin 404s (the settings loader treats that as an empty list).
  listRoles: () => jsonFetch<{ roles: Role[] }>('/api/plugins/cathedral-subagents/api/roles'),
  createRole: (role: Omit<Role, 'id'>) =>
    jsonFetch<Role>('/api/plugins/cathedral-subagents/api/roles', { method: 'POST', body: JSON.stringify(role) }),
  updateRole: (id: string, role: Omit<Role, 'id'>) =>
    jsonFetch<Role>(`/api/plugins/cathedral-subagents/api/roles/${encodeURIComponent(id)}`, {
      method: 'PUT',
      body: JSON.stringify(role),
    }),
  deleteRole: (id: string) =>
    jsonFetch<{ deleted: string }>(`/api/plugins/cathedral-subagents/api/roles/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    }),

  listSessions: (project = '') =>
    jsonFetch<{ sessions: Session[] }>(`/api/sessions${projectQuery(project)}`),
  createSession: (
    title: string,
    workspace = '',
    worktree?: { use_worktree?: boolean; base_branch?: string },
  ) =>
    jsonFetch<Session>('/api/sessions', {
      method: 'POST',
      body: JSON.stringify({
        title,
        ...(workspace ? { workspace } : {}),
        ...(worktree?.use_worktree ? { use_worktree: true } : {}),
        ...(worktree?.base_branch ? { base_branch: worktree.base_branch } : {}),
      }),
    }),
  enableWorktree: (sessionId: string, baseBranch = '') =>
    jsonFetch<Session>(`/api/plugins/cathedral-worktree/api/sessions/${encodeURIComponent(sessionId)}/worktree`, {
      method: 'POST',
      body: JSON.stringify(baseBranch ? { base_branch: baseBranch } : {}),
    }),
  worktreeStatus: (sessionId: string) =>
    jsonFetch<WorktreeStatus>(`/api/plugins/cathedral-worktree/api/sessions/${encodeURIComponent(sessionId)}/worktree/status`),
  mergeWorktree: (
    sessionId: string,
    payload: { strategy: 'merge' | 'squash'; commit_message?: string; auto_commit: boolean },
  ) =>
    jsonFetch<WorktreeActionResult>(`/api/plugins/cathedral-worktree/api/sessions/${encodeURIComponent(sessionId)}/worktree/merge`, {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  discardWorktree: (sessionId: string, force = false) =>
    jsonFetch<WorktreeActionResult>(`/api/plugins/cathedral-worktree/api/sessions/${encodeURIComponent(sessionId)}/worktree/discard`, {
      method: 'POST',
      body: JSON.stringify({ force }),
    }),
  projectBranches: (projectId: string) =>
    jsonFetch<WorktreeBranches>(`/api/projects/${encodeURIComponent(projectId)}/plugins/cathedral-git/api/git/branches`),
  updateSession: (
    id: string,
    patch: { title?: string; provider?: string; model?: string; thinking?: string },
  ) =>
    jsonFetch<Session>(`/api/sessions/${encodeURIComponent(id)}`, {
      method: 'PATCH',
      body: JSON.stringify(patch),
    }),
  renameSession: (id: string, title: string) =>
    jsonFetch<Session>(`/api/sessions/${encodeURIComponent(id)}`, {
      method: 'PATCH',
      body: JSON.stringify({ title }),
    }),
  deleteSession: (id: string) =>
    jsonFetch<{ deleted: string }>(`/api/sessions/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  acpSessionControls: (sessionId: string) =>
    jsonFetch<AcpControlsSnapshot>(`/api/sessions/${encodeURIComponent(sessionId)}/acp-controls`),
  acpSetMode: (sessionId: string, modeId: string) =>
    jsonFetch<AcpControlsSnapshot>(`/api/sessions/${encodeURIComponent(sessionId)}/acp-mode`, {
      method: 'POST',
      body: JSON.stringify({ mode_id: modeId }),
    }),
  acpSetConfig: (sessionId: string, configId: string, value: unknown) =>
    jsonFetch<AcpControlsSnapshot>(`/api/sessions/${encodeURIComponent(sessionId)}/acp-config`, {
      method: 'POST',
      body: JSON.stringify({ config_id: configId, value }),
    }),
  acpResolveElicitation: (id: string, action: 'accept' | 'decline' | 'cancel', content?: Record<string, unknown>) =>
    jsonFetch<{ ok: boolean }>(`/api/acp/elicitations/${encodeURIComponent(id)}`, {
      method: 'POST',
      body: JSON.stringify(content ? { action, content } : { action }),
    }),
  listMessages: (sessionId: string, all = false) =>
    jsonFetch<{ messages: MessageNode[]; active_turn?: MessageNode | null }>(
      `/api/sessions/${encodeURIComponent(sessionId)}/messages${all ? '?all=1' : ''}`,
    ),
  /**
   * Asks the daemon's native model to repair a broken interactive widget.
   * `previous` is the last candidate that still failed its probe; `error`
   * is that candidate's runtime error (`original_error` on the first try).
   */
  widgetRepair: (
    sessionId: string,
    payload: {
      original: string;
      original_error: string;
      previous?: string;
      error: string;
      attempt: number;
      limit: number;
    },
  ) =>
    jsonFetch<{ code: string; provider: string; model: string }>(
      `/api/plugins/cathedral-widgets/api/sessions/${encodeURIComponent(sessionId)}/widget-repair`,
      { method: 'POST', body: JSON.stringify(payload) },
    ),
  /** Persists a verified widget repair into the assistant message it came from. */
  widgetPatch: (
    sessionId: string,
    messageId: string,
    payload: { original_code: string; repaired_code: string },
  ) =>
    jsonFetch<{ updated: boolean }>(
      `/api/plugins/cathedral-widgets/api/sessions/${encodeURIComponent(sessionId)}/messages/${encodeURIComponent(messageId)}/widget-patch`,
      { method: 'POST', body: JSON.stringify(payload) },
    ),
  sendMessage: (
    sessionId: string,
    content: string,
    model: string,
    provider = '',
    parentId = '',
    attachmentIds: readonly string[] = [],
    skills: readonly string[] = [],
    references: readonly ContextRefPayload[] = [],
  ) =>
    // `async: true` detaches the turn from this request: the daemon
    // answers 202 as soon as the streaming draft exists and finishes the
    // turn in the background, so closing the tab or losing the connection
    // can no longer kill the run. A synchronous fallback daemon answers
    // 201 with the settled reply instead; both shapes are accepted.
    jsonFetch<SendMessageResponse>(
      `/api/sessions/${encodeURIComponent(sessionId)}/messages`,
      {
        method: 'POST',
        body: JSON.stringify({
          content,
          model,
          provider,
          async: true,
          parent_id: parentId,
          ...(attachmentIds.length ? { attachment_ids: [...attachmentIds] } : {}),
          // Skills are resolved by the daemon before the turn starts; the UI
          // only ever sends the names the palette offered.
          ...(skills.length ? { skills: [...skills] } : {}),
          // `@` references travel structurally: the daemon resolves each
          // target against the workspace and snapshots the result on the turn.
          ...(references.length ? { references: references.map((ref) => ({ ...ref })) } : {}),
        }),
      },
    ),
  /**
   * Resolves pending `@` references without starting a turn. The composer uses
   * it to flag a missing target on its chip and to preview a session excerpt.
   */
  resolveReferences: (sessionId: string, references: readonly ContextRefPayload[]) =>
    jsonFetch<{ references: ReferenceSnapshot[] }>(
      `/api/sessions/${encodeURIComponent(sessionId)}/references`,
      { method: 'POST', body: JSON.stringify({ references: references.map((ref) => ({ ...ref })) }) },
    ),
  /**
   * Images upload as binary `multipart/form-data` (`file` + optional `thumbnail`
   * Blobs, no base64); text attachments send raw UTF-8 `content` with
   * `kind: "text"`.
   */
  uploadAttachment: async (
    sessionId: string,
    payload: {
      name: string;
      mime?: string;
      kind?: AttachmentKind;
      content?: string;
      file?: Blob;
      data_url?: string;
      thumbnail?: Blob | string | null;
      width?: number;
      height?: number;
    },
  ): Promise<Attachment> => {
    const url = `/api/sessions/${encodeURIComponent(sessionId)}/attachments`;
    if (payload.file instanceof Blob) {
      const form = new FormData();
      form.append('kind', payload.kind || 'image');
      form.append('name', payload.name);
      if (payload.mime) form.append('mime', payload.mime);
      if (payload.width != null) form.append('width', String(payload.width));
      if (payload.height != null) form.append('height', String(payload.height));
      form.append('file', payload.file, payload.name);
      if (payload.thumbnail instanceof Blob) {
        form.append('thumbnail', payload.thumbnail, 'thumbnail');
      }
      const res = await fetch(url, { method: 'POST', body: form });
      if (!res.ok) {
        const txt = await res.text();
        throw new Error(`${res.status} ${txt}`);
      }
      return res.json() as Promise<Attachment>;
    }
    return jsonFetch<Attachment>(url, {
      method: 'POST',
      body: JSON.stringify(payload),
    });
  },
  deleteAttachment: (sessionId: string, attachmentId: string) =>
    jsonFetch<{ deleted: string }>(
      `/api/sessions/${encodeURIComponent(sessionId)}/attachments/${encodeURIComponent(attachmentId)}`,
      { method: 'DELETE' },
    ),
  cancelSession: (sessionId: string) =>
    jsonFetch<{ session_id: string; cancelled: boolean }>(
      `/api/sessions/${encodeURIComponent(sessionId)}/cancel`,
      { method: 'POST' },
    ),
  // Side chat (the `cathedral-btw` built-in plugin): answers 202 and
  // streams `btw_*` WS events; nothing is persisted on the daemon and the
  // main turn is never cancelled. Disabling the plugin 404s these routes.
  startBtw: (sessionId: string, question: string) =>
    jsonFetch<{ btw_id: string; session_id: string; status: string; provider?: string; model?: string }>(
      `/api/plugins/cathedral-btw/api/sessions/${encodeURIComponent(sessionId)}/btw`,
      { method: 'POST', body: JSON.stringify({ question }) },
    ),
  cancelBtw: (sessionId: string) =>
    jsonFetch<{ session_id: string; cancelled: boolean }>(
      `/api/plugins/cathedral-btw/api/sessions/${encodeURIComponent(sessionId)}/btw/cancel`,
      { method: 'POST' },
    ),

  /** The persistent server-side queue of one session, in drain order. */
  listQueue: (sessionId: string) =>
    jsonFetch<{ session_id: string; items: QueueItem[] }>(
      `/api/sessions/${encodeURIComponent(sessionId)}/queue`,
    ),
  enqueueQueue: (
    sessionId: string,
    payload: {
      content: string;
      attachment_ids?: readonly string[];
      skills?: readonly string[];
      references?: readonly ContextRefPayload[];
    },
  ) =>
    jsonFetch<{ item: QueueItem }>(`/api/sessions/${encodeURIComponent(sessionId)}/queue`, {
      method: 'POST',
      body: JSON.stringify({
        content: payload.content,
        ...(payload.attachment_ids?.length ? { attachment_ids: [...payload.attachment_ids] } : {}),
        ...(payload.skills?.length ? { skills: [...payload.skills] } : {}),
        ...(payload.references?.length
          ? { references: payload.references.map((ref) => ({ kind: ref.kind, target: ref.target })) }
          : {}),
      }),
    }),
  updateQueueItem: (
    sessionId: string,
    itemId: string,
    payload: {
      content?: string;
      attachment_ids?: readonly string[];
      skills?: readonly string[];
      references?: readonly ContextRefPayload[];
    },
  ) =>
    jsonFetch<{ item: QueueItem }>(
      `/api/sessions/${encodeURIComponent(sessionId)}/queue/${encodeURIComponent(itemId)}`,
      {
        method: 'PATCH',
        body: JSON.stringify({
          ...(payload.content !== undefined ? { content: payload.content } : {}),
          ...(payload.attachment_ids ? { attachment_ids: [...payload.attachment_ids] } : {}),
          ...(payload.skills ? { skills: [...payload.skills] } : {}),
          ...(payload.references
            ? { references: payload.references.map((ref) => ({ kind: ref.kind, target: ref.target })) }
            : {}),
        }),
      },
    ),
  deleteQueueItem: (sessionId: string, itemId: string) =>
    jsonFetch<{ deleted: string }>(
      `/api/sessions/${encodeURIComponent(sessionId)}/queue/${encodeURIComponent(itemId)}`,
      { method: 'DELETE' },
    ),
  /**
   * Promotes one queued item to an immediate steer. The daemon answers
   * `202 {status:"steering", assistant_id}` while a turn runs (the steer
   * launches when that turn finalizes) or the usual accepted-turn shape
   * when the queue item starts a turn outright.
   */
  promoteQueueItem: (sessionId: string, itemId: string) =>
    jsonFetch<SteerResponse>(
      `/api/sessions/${encodeURIComponent(sessionId)}/queue/${encodeURIComponent(itemId)}/promote`,
      { method: 'POST' },
    ),
  /**
   * Steers the running turn with a new message: native turns stop softly
   * between steps, ACP turns cancel at once (partial work preserved), and
   * the steer launches as the next turn. Idle sessions start a turn.
   */
  steerSession: (
    sessionId: string,
    payload: {
      content: string;
      attachment_ids?: readonly string[];
      skills?: readonly string[];
      references?: readonly ContextRefPayload[];
    },
  ) =>
    jsonFetch<SteerResponse>(`/api/sessions/${encodeURIComponent(sessionId)}/steer`, {
      method: 'POST',
      body: JSON.stringify({
        content: payload.content,
        ...(payload.attachment_ids?.length ? { attachment_ids: [...payload.attachment_ids] } : {}),
        ...(payload.skills?.length ? { skills: [...payload.skills] } : {}),
        ...(payload.references?.length
          ? { references: payload.references.map((ref) => ({ kind: ref.kind, target: ref.target })) }
          : {}),
      }),
    }),

  /**
   * File checkpoints of a session and the rewind verbs. A rewind preview is
   * read-only; the rewind itself moves the chat head and/or restores files
   * depending on `mode`, and answers the safety checkpoint that can undo a
   * file restore. Restoring from a safety checkpoint is the same endpoint
   * with its id and `mode: 'files'`.
   */
  listCheckpoints: (sessionId: string) =>
    jsonFetch<{ checkpoints: SessionCheckpoint[] }>(
      `/api/sessions/${encodeURIComponent(sessionId)}/checkpoints`,
    ),
  rewindPreview: (sessionId: string, target: { target_message_id?: string; checkpoint_id?: string }) =>
    jsonFetch<CheckpointPreview>(`/api/sessions/${encodeURIComponent(sessionId)}/rewind/preview`, {
      method: 'POST',
      body: JSON.stringify(target),
    }),
  rewind: (
    sessionId: string,
    payload: {
      target_message_id?: string;
      checkpoint_id?: string;
      mode: RewindMode;
      restore_prompt?: boolean;
    },
  ) =>
    jsonFetch<CheckpointRewindResult>(`/api/sessions/${encodeURIComponent(sessionId)}/rewind`, {
      method: 'POST',
      body: JSON.stringify({
        ...(payload.target_message_id ? { target_message_id: payload.target_message_id } : {}),
        ...(payload.checkpoint_id ? { checkpoint_id: payload.checkpoint_id } : {}),
        mode: payload.mode,
        ...(payload.restore_prompt ? { restore_prompt: true } : {}),
      }),
    }),
  sessionBranches: (sessionId: string) =>
    jsonFetch<{ session_id: string; active_head_id: string; nodes: MessageNode[] }>(
      `/api/sessions/${encodeURIComponent(sessionId)}/branches`,
    ),
  switchBranch: (sessionId: string, head_id: string) =>
    jsonFetch<{ session_id: string; active_head_id: string }>(
      `/api/sessions/${encodeURIComponent(sessionId)}/branch`,
      { method: 'POST', body: JSON.stringify({ head_id }) },
    ),
  /**
   * Regenerates the reply to the user message behind `messageId` (an assistant
   * message, or the user message itself): the daemon switches the head onto
   * that user message — no duplicate is persisted — and streams a new reply
   * as its sibling. Answers `202` like an async send, `201` when settled.
   */
  regenerateMessage: (sessionId: string, messageId: string) =>
    jsonFetch<SendMessageResponse>(`/api/sessions/${encodeURIComponent(sessionId)}/regenerate`, {
      method: 'POST',
      body: JSON.stringify({ message_id: messageId, async: true }),
    }),
  forkSession: (sessionId: string, messageId: string) =>
    jsonFetch<{ session: Session; messages: MessageNode[] }>(
      `/api/sessions/${encodeURIComponent(sessionId)}/fork`,
      { method: 'POST', body: JSON.stringify({ message_id: messageId }) },
    ),
  sessionContext: (sessionId: string, provider = '', model = '', draft = '') => {
    const query = new URLSearchParams();
    if (model) {
      query.set('provider', provider);
      query.set('model', model);
    }
    if (draft) query.set('draft', draft);
    const suffix = query.toString() ? '?' + query.toString() : '';
    return jsonFetch<ContextInfo>(`/api/sessions/${encodeURIComponent(sessionId)}/context${suffix}`);
  },
  /**
   * Forecasts the next turn including everything pending: skill bodies,
   * resolved `@` references and text attachments (uploaded ids and draft
   * byte lengths). The daemon resolves each addition exactly as a send
   * would, so the meter cannot drift from the turn it predicts.
   */
  sessionContextEstimate: (sessionId: string, estimate: ContextEstimateRequest) =>
    jsonFetch<ContextInfo>(`/api/sessions/${encodeURIComponent(sessionId)}/context/estimate`, {
      method: 'POST',
      body: JSON.stringify(estimate),
    }),
  compactionConfig: () => jsonFetch<CompactionConfig>('/api/context/config'),
  saveCompactionConfig: (cfg: {
    limit_tokens: number;
    autocompact_ratio: number;
    autocompact_enabled: boolean;
    keep_recent_messages: number;
    reserve_tokens: number;
    project_instructions: boolean;
    system_prompt?: string;
    compaction_provider?: string;
    compaction_model?: string;
    compaction_thinking?: string;
  }) =>
    jsonFetch<CompactionConfig>('/api/context/config', { method: 'POST', body: JSON.stringify(cfg) }),
  compactSession: (sessionId: string, provider = '', model = '') =>
    jsonFetch<{ status: string; session_id: string }>(
      `/api/sessions/${encodeURIComponent(sessionId)}/compact`,
      { method: 'POST', body: JSON.stringify({ provider, model }) },
    ),

  listApprovals: () => jsonFetch<{ approvals: PendingApproval[] }>('/api/approvals'),
  resolveApproval: (id: string, allow: boolean) =>
    jsonFetch<{ id: string; allow: boolean }>(`/api/approvals/${encodeURIComponent(id)}`, {
      method: 'POST',
      body: JSON.stringify({ allow }),
    }),

  // Hooks live behind the `cathedral-hooks` built-in plugin (mounted at
  // `/api/plugins/cathedral-hooks/api/hooks...`); a disabled plugin 404s.
  listHooks: (project = '') =>
    jsonFetch<{ hooks: HookRule[] }>(`/api/plugins/cathedral-hooks/api/hooks${projectQuery(project)}`),
  saveHook: (hook: {
    id?: string;
    name: string;
    event: string;
    match_tool: readonly string[];
    command: readonly string[];
    timeout_ms: number;
    fail_policy: string;
    enabled?: boolean;
    priority: number;
  }) =>
    jsonFetch<HookRule>('/api/plugins/cathedral-hooks/api/hooks', {
      method: 'POST',
      body: JSON.stringify(hook),
    }),
  deleteHook: (id: string) =>
    jsonFetch<{ deleted: string }>(`/api/plugins/cathedral-hooks/api/hooks/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    }),
  listHookLogs: (limit = 50) =>
    jsonFetch<{ logs: HookExecutionLog[] }>(
      `/api/plugins/cathedral-hooks/api/hooks/logs?limit=${limit}`,
    ),

  // Skills live behind the `cathedral-skills` built-in plugin; a disabled
  // plugin answers 404 and the list degrades to no skills (the composer
  // palette and settings then simply offer none).
  listSkills: async (): Promise<{ skills: SkillMeta[] }> => {
    try {
      return await jsonFetch<{ skills: SkillMeta[] }>('/api/plugins/cathedral-skills/api/skills');
    } catch (error) {
      if (error instanceof Error && error.message.startsWith('404')) return { skills: [] };
      throw error;
    }
  },
  skill: (name: string) =>
    jsonFetch<SkillDetail>(`/api/plugins/cathedral-skills/api/skills/${encodeURIComponent(name)}`),

  listPlugins: (projectId = '') =>
    jsonFetch<PluginListResponse>(
      `/api/plugins${projectId ? '?project_id=' + encodeURIComponent(projectId) : ''}`,
    ),
  setPluginEnabled: (
    id: string,
    enabled: boolean,
    projectId = '',
    options?: SetPluginEnabledOptions,
  ) =>
    jsonFetch<PluginToggleResponse>(
      `/api/plugins/${encodeURIComponent(id)}${projectId ? '?project_id=' + encodeURIComponent(projectId) : ''}`,
      {
        method: 'PUT',
        body: JSON.stringify({
          enabled,
          ...(options?.enable_dependencies ? { enable_dependencies: true } : {}),
        }),
      },
    ),
  /**
   * Declarative plugin settings (`GET|PUT /api/plugins/:id/settings`).
   * Secret values are masked by the daemon (`value: ''`, `has_value` tells
   * whether one is stored); an empty secret on save keeps the stored one.
   */
  pluginSettings: (id: string, projectId = '') =>
    jsonFetch<PluginSettingsResponse>(
      `/api/plugins/${encodeURIComponent(id)}/settings${projectId ? '?project_id=' + encodeURIComponent(projectId) : ''}`,
    ),
  savePluginSettings: (
    id: string,
    values: Record<string, string | number | boolean>,
    projectId = '',
  ) =>
    jsonFetch<PluginSettingsResponse>(
      `/api/plugins/${encodeURIComponent(id)}/settings${projectId ? '?project_id=' + encodeURIComponent(projectId) : ''}`,
      { method: 'PUT', body: JSON.stringify({ values }) },
    ),
  // Prompts live in the `cathedral-prompts` built-in plugin; the UI reaches
  // them through `ui.callBackend(...)` (see plugins/builtins/promptsPlugin.ts).
  // MCP server rows live in the `cathedral-mcp` built-in plugin; a disabled
  // plugin 404s these routes and the settings loader degrades to `[]`.
  listMCP: () => jsonFetch<{ servers: McpServer[] }>('/api/plugins/cathedral-mcp/api/servers'),
  addMCP: (srv: Omit<McpServer, 'id'>) =>
    jsonFetch<McpServer>('/api/plugins/cathedral-mcp/api/servers', { method: 'POST', body: JSON.stringify(srv) }),
  deleteMCP: (id: string) =>
    jsonFetch<{ deleted: string }>(`/api/plugins/cathedral-mcp/api/servers/${encodeURIComponent(id)}`, { method: 'DELETE' }),

  listCrons: () => jsonFetch<{ crons: CronJob[] }>('/api/crons'),
  getCron: (id: string) => jsonFetch<CronJob>(`/api/crons/${encodeURIComponent(id)}`),
  createCron: (c: CronPayload) =>
    jsonFetch<CronJob>('/api/crons', { method: 'POST', body: JSON.stringify(c) }),
  updateCron: (id: string, patch: Partial<CronPayload>) =>
    jsonFetch<CronJob>(`/api/crons/${encodeURIComponent(id)}`, {
      method: 'PATCH',
      body: JSON.stringify(patch),
    }),
  deleteCron: (id: string) => jsonFetch<{ deleted: string }>(`/api/crons/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  runCron: (id: string) =>
    jsonFetch<{ run: CronRun }>(`/api/crons/${encodeURIComponent(id)}/run`, { method: 'POST' }),
  listCronRuns: (id: string) =>
    jsonFetch<{ runs: CronRun[] }>(`/api/crons/${encodeURIComponent(id)}/runs`),
  getCronRun: (cronId: string, runId: string) =>
    jsonFetch<{ run: CronRun }>(
      `/api/crons/${encodeURIComponent(cronId)}/runs/${encodeURIComponent(runId)}`,
    ),
  cancelCronRun: (cronId: string, runId: string) =>
    jsonFetch<{ cancelled: string }>(
      `/api/crons/${encodeURIComponent(cronId)}/runs/${encodeURIComponent(runId)}/cancel`,
      { method: 'POST' },
    ),

  listSubagents: (sessionId = '') =>
    jsonFetch<{ tasks: SubagentTask[] }>(
      `/api/plugins/cathedral-subagents/api/subagents${sessionId ? '?session_id=' + encodeURIComponent(sessionId) : ''}`,
    ),
  cancelSubagent: (id: string) =>
    jsonFetch<{ cancelled: string; status: string }>(
      `/api/plugins/cathedral-subagents/api/subagents/${encodeURIComponent(id)}/cancel`,
      { method: 'POST' },
    ),

  listPluginJobs: () => jsonFetch<{ jobs: PluginJob[] }>('/api/plugin-jobs'),
  cancelPluginJob: (id: string) =>
    jsonFetch<{ ok: boolean; job: PluginJob }>(
      `/api/plugin-jobs/${encodeURIComponent(id)}/cancel`,
      { method: 'POST' },
    ),
  resolvePluginAsk: (askId: string, body: { cancelled?: boolean; value?: string }) =>
    jsonFetch<PluginAskAnswer>(`/api/plugin-asks/${encodeURIComponent(askId)}`, {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  listPluginScopes: (pluginId: string) =>
    jsonFetch<{ scopes: PluginScope[] }>(`/api/plugins/${encodeURIComponent(pluginId)}/scopes`),
  mutatePluginScopeGrant: (
    pluginId: string,
    scopeId: string,
    body: PluginScopeGrantInput | { grants: PluginScopeGrantInput[] },
  ) =>
    jsonFetch<{ scope: PluginScope }>(
      `/api/plugins/${encodeURIComponent(pluginId)}/scopes/${encodeURIComponent(scopeId)}/grants`,
      { method: 'POST', body: JSON.stringify(body) },
    ),
  revokePluginScope: (pluginId: string, scopeId: string) =>
    jsonFetch<{ scope: PluginScope }>(
      `/api/plugins/${encodeURIComponent(pluginId)}/scopes/${encodeURIComponent(scopeId)}/revoke`,
      { method: 'POST' },
    ),
  resolvePluginGrantRequest: (reqId: string, body: { approved: boolean; cancelled?: boolean }) =>
    jsonFetch<ScopeGrantAnswer>(`/api/plugin-grant-requests/${encodeURIComponent(reqId)}`, {
      method: 'POST',
      body: JSON.stringify(body),
    }),

  exportConfig: (includeSecrets: boolean) =>
    jsonFetch<{ bundle: string; roles_count: number }>(`/api/config/export?include_secrets=${includeSecrets ? '1' : '0'}`),
  importConfig: (bundle: string) =>
    jsonFetch<{ imported_roles: number; theme: string }>('/api/config/import', { method: 'POST', body: JSON.stringify({ bundle }) }),

  workspaceFiles: (project = '') =>
    jsonFetch<{ files: string[] }>(`/api/workspace/files${projectQuery(project)}`),
  workspaceTree: (path = '', project = '') =>
    jsonFetch<{ path: string; nodes: TreeNode[] }>(
      `/api/workspace/tree${projectQuery(project, path ? 'path=' + encodeURIComponent(path) : '')}`,
    ),
  workspaceFile: (path: string, project = '') =>
    jsonFetch<{ path: string; content: string }>(
      `/api/workspace/file${projectQuery(project, 'path=' + encodeURIComponent(path))}`,
    ),
  workspaceGit: (project = '') =>
    jsonFetch<{ root: string; is_git: boolean; changes: GitChange[] }>(`/api/plugins/cathedral-git/api/workspace/git${projectQuery(project)}`),
  workspaceDiff: (path = '', project = '') =>
    jsonFetch<{ path: string; diff: string }>(
      `/api/plugins/cathedral-git/api/workspace/diff${projectQuery(project, path ? 'path=' + encodeURIComponent(path) : '')}`,
    ),

  projectFile: (projectId: string, path: string) =>
    jsonFetch<FileView>(
      `/api/projects/${encodeURIComponent(projectId)}/file?path=${encodeURIComponent(path)}`,
    ),
  projectGitStatus: (projectId: string) =>
    jsonFetch<GitStatus>(`/api/projects/${encodeURIComponent(projectId)}/plugins/cathedral-git/api/git/status`),
  projectGitDiff: (projectId: string, scope: string, path = '') => {
    const query = `scope=${encodeURIComponent(scope)}${path ? '&path=' + encodeURIComponent(path) : ''}`;
    return jsonFetch<GitDiffResponse>(`/api/projects/${encodeURIComponent(projectId)}/plugins/cathedral-git/api/git/diff?${query}`);
  },
  projectStage: (projectId: string, path: string) =>
    jsonFetch<{
      head: string;
      branch?: string;
      ahead?: number;
      behind?: number;
      staged: GitStatus['staged'];
      unstaged: GitStatus['unstaged'];
      path: string;
      action: string;
    }>(
      `/api/projects/${encodeURIComponent(projectId)}/plugins/cathedral-git/api/git/stage`,
      { method: 'POST', body: JSON.stringify({ path }) },
    ),
  projectUnstage: (projectId: string, path: string) =>
    jsonFetch<{
      head: string;
      branch?: string;
      ahead?: number;
      behind?: number;
      staged: GitStatus['staged'];
      unstaged: GitStatus['unstaged'];
      path: string;
      action: string;
    }>(
      `/api/projects/${encodeURIComponent(projectId)}/plugins/cathedral-git/api/git/unstage`,
      { method: 'POST', body: JSON.stringify({ path }) },
    ),
  projectStageAll: (projectId: string) =>
    jsonFetch<{
      head: string;
      branch?: string;
      ahead?: number;
      behind?: number;
      staged: GitStatus['staged'];
      unstaged: GitStatus['unstaged'];
      path: string;
      action: string;
    }>(
      `/api/projects/${encodeURIComponent(projectId)}/plugins/cathedral-git/api/git/stage-all`,
      { method: 'POST', body: JSON.stringify({}) },
    ),
  projectUnstageAll: (projectId: string) =>
    jsonFetch<{
      head: string;
      branch?: string;
      ahead?: number;
      behind?: number;
      staged: GitStatus['staged'];
      unstaged: GitStatus['unstaged'];
      path: string;
      action: string;
    }>(
      `/api/projects/${encodeURIComponent(projectId)}/plugins/cathedral-git/api/git/unstage-all`,
      { method: 'POST', body: JSON.stringify({}) },
    ),
  projectDiscard: (projectId: string, path: string) =>
    jsonFetch<{
      head: string;
      branch?: string;
      ahead?: number;
      behind?: number;
      staged: GitStatus['staged'];
      unstaged: GitStatus['unstaged'];
      path: string;
      action: string;
    }>(
      `/api/projects/${encodeURIComponent(projectId)}/plugins/cathedral-git/api/git/discard`,
      { method: 'POST', body: JSON.stringify({ path }) },
    ),
  projectCommit: (projectId: string, message: string) =>
    jsonFetch<{ commit: string; output: string }>(
      `/api/projects/${encodeURIComponent(projectId)}/plugins/cathedral-git/api/git/commit`,
      { method: 'POST', body: JSON.stringify({ message }) },
    ),
  projectGenerateCommitMessage: (
    projectId: string,
    opts: { session_id?: string; provider?: string; model?: string } = {},
  ) =>
    jsonFetch<{ message: string; provider: string; model: string }>(
      `/api/projects/${encodeURIComponent(projectId)}/plugins/cathedral-git/api/git/commit-message`,
      { method: 'POST', body: JSON.stringify(opts) },
    ),
  projectGitBranches: (projectId: string) =>
    jsonFetch<{ branches: string[]; current: string }>(
      `/api/projects/${encodeURIComponent(projectId)}/plugins/cathedral-git/api/git/branches`,
    ),
  projectGitCheckout: (projectId: string, branch: string, create = false) =>
    jsonFetch<{ branch: string; current: string; branches: string[] }>(
      `/api/projects/${encodeURIComponent(projectId)}/plugins/cathedral-git/api/git/checkout`,
      { method: 'POST', body: JSON.stringify({ branch, create }) },
    ),
  projectGitDeleteBranch: (projectId: string, branch: string, force = false) =>
    jsonFetch<{ branch: string; current: string; branches: string[] }>(
      `/api/projects/${encodeURIComponent(projectId)}/plugins/cathedral-git/api/git/branch-delete`,
      { method: 'POST', body: JSON.stringify({ branch, force }) },
    ),
  projectGitCommits: (projectId: string, limit = 30, offset = 0) =>
    jsonFetch<import('./types').GitCommitsResponse>(
      `/api/projects/${encodeURIComponent(projectId)}/plugins/cathedral-git/api/git/commits?limit=${limit}&offset=${offset}`,
    ),
  projectGitCommitDiff: (projectId: string, sha: string) =>
    jsonFetch<import('./types').GitCommitDiffResponse>(
      `/api/projects/${encodeURIComponent(projectId)}/plugins/cathedral-git/api/git/commit-diff?sha=${encodeURIComponent(sha)}`,
    ),

  listProjects: () => jsonFetch<{ projects: Project[] }>('/api/projects'),
  openProject: (path: string) =>
    jsonFetch<Project>('/api/projects/open', { method: 'POST', body: JSON.stringify({ path }) }),
  deleteProject: (id: string) =>
    jsonFetch<{ deleted: string }>(`/api/projects/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  saveProjectLayout: (id: string, layoutJson: string) =>
    jsonFetch<{ saved: string; size: number }>(`/api/projects/${encodeURIComponent(id)}/layout`, {
      method: 'PUT',
      body: JSON.stringify({ layout_json: layoutJson }),
    }),
  saveProjectSystemPrompt: (id: string, systemPrompt: string) =>
    jsonFetch<{ saved: string; system_prompt: string }>(
      `/api/projects/${encodeURIComponent(id)}/system-prompt`,
      {
        method: 'PUT',
        body: JSON.stringify({ system_prompt: systemPrompt }),
      },
    ),
  fsDirs: (path = '') =>
    jsonFetch<FsDirListing>(`/api/fs/dirs${path ? '?path=' + encodeURIComponent(path) : ''}`),

  // PTY lifecycle lives behind the `cathedral-terminal` built-in plugin:
  // project-scoped create/list under `/api/projects/<id>/plugins/...` and
  // item operations (rename/close/exists) under the global plugin mount.
  // A disabled plugin 404s every route here.
  createTerminal: (projectId: string) =>
    jsonFetch<TerminalInfo>(
      `/api/projects/${encodeURIComponent(projectId)}/plugins/cathedral-terminal/api/terminals`,
      { method: 'POST' },
    ),
  listTerminals: (projectId: string) =>
    jsonFetch<TerminalList>(
      `/api/projects/${encodeURIComponent(projectId)}/plugins/cathedral-terminal/api/terminals`,
    ),
  renameTerminal: (terminalId: string, title: string) =>
    jsonFetch<TerminalInfo>(`/api/plugins/cathedral-terminal/api/terminals/${encodeURIComponent(terminalId)}`, {
      method: 'PATCH',
      body: JSON.stringify({ title }),
    }),
  terminalExists: async (terminalId: string) => {
    const res = await fetch(`/api/plugins/cathedral-terminal/api/terminals/${encodeURIComponent(terminalId)}`, {
      method: 'HEAD', signal: AbortSignal.timeout(2000),
    });
    return res.status !== 404;
  },
  closeTerminal: async (terminalId: string) => {
    const res = await fetch(`/api/plugins/cathedral-terminal/api/terminals/${encodeURIComponent(terminalId)}`, { method: 'DELETE' });
    if (!res.ok && res.status !== 404) throw new Error(`${res.status} ${await res.text()}`);
  },
};

/**
 * `202 Accepted` carries `user_message` + `assistant_id` + `status` while
 * the turn streams detached; a synchronous `201` carries the settled
 * `assistant_message` instead.
 */
/**
 * A steer/promote answer: either the accepted-turn shape of an idle start
 * (`streaming`, with the user message + new assistant id) or
 * `{status:"steering", assistant_id}` for the turn being steered away from.
 */
export interface SteerResponse {
  status?: string;
  session_id?: string;
  assistant_id?: string;
  user_message?: MessageNode;
}

export interface SendMessageResponse {
  user_message: MessageNode;
  assistant_message?: MessageNode;
  assistant_id?: string;
  status?: string;
  cancelled?: boolean;
}

export interface SetPluginEnabledOptions {
  /** Enable this plugin's disabled `requires` dependencies in the same request. */
  enable_dependencies?: boolean;
}

/**
 * `PUT /api/plugins/:id` answer. Wave-0 daemons return
 * `{ enabled, cascaded_disabled? }`; older daemons return the full
 * `PluginInfo`, hence the `Partial<PluginInfo>` intersection.
 */
export type PluginToggleResponse = {
  enabled: boolean;
  cascaded_disabled?: string[];
} & Partial<PluginInfo>;

/** One stored plugin setting as served by the settings endpoints; secrets are masked. */
export interface PluginSettingValue {
  key: string;
  value: string;
  has_value: boolean;
  is_secret: boolean;
}

/** `GET|PUT /api/plugins/:id/settings` answer. */
export interface PluginSettingsResponse {
  plugin_id: string;
  values: PluginSettingValue[];
}

/** `/api/plugins`: discovery plus enabled override conflicts when the daemon reports them. */
export interface PluginListResponse {
  plugins: PluginInfo[];
  /** Absent on older daemons; normalized to `[]` by the loader. */
  conflicts?: PluginPortConflict[];
}

/** A path segment that is `.` or `..` is never a valid plugin/project id. */
function validId(id: string): boolean {
  return id !== '' && id !== '.' && id !== '..';
}

/**
 * Builds a request path for one plugin backend. The daemon proxies
 * `<base>/api/<path>` to the plugin's own `/api/*` routes: a scoped project
 * uses `/api/projects/<project>/plugins/<id>/api/...`, the default workspace
 * keeps `/api/plugins/<id>/api/...`. Leading slashes on `path` are optional
 * and equivalent. The pathname is validated separately from the query so
 * dot segments can never rewrite the prefix.
 */
export function pluginApiPath(pluginId: string, path: string, projectId = ''): string {
  if (!validId(pluginId)) throw new Error('plugin id is invalid');
  if (projectId !== '' && !validId(projectId)) throw new Error('project id is invalid');
  const queryAt = path.indexOf('?');
  const rawPath = queryAt === -1 ? path : path.slice(0, queryAt);
  const query = queryAt === -1 ? '' : path.slice(queryAt);
  let decodedPath: string;
  let decodedQuery: string;
  try {
    decodedPath = decodeURIComponent(rawPath);
    decodedQuery = decodeURIComponent(query);
  } catch {
    throw new Error('plugin API path is not valid');
  }
  if (decodedPath.includes('\\') || decodedPath.includes('\0') || decodedQuery.includes('\\') || decodedQuery.includes('\0')) {
    throw new Error('plugin API path is not allowed');
  }
  const segments = decodedPath.split('/').filter((segment) => segment !== '');
  if (segments.some((segment) => segment === '.' || segment === '..')) {
    throw new Error('plugin API path escapes the plugin');
  }
  const base = projectId
    ? `/api/projects/${encodeURIComponent(projectId)}/plugins/${encodeURIComponent(pluginId)}`
    : `/api/plugins/${encodeURIComponent(pluginId)}`;
  const suffix = segments.map((segment) => encodeURIComponent(segment)).join('/');
  return `${base}/api${suffix ? `/${suffix}` : ''}${query}`;
}

/** Calls a plugin's backend route and returns the raw response for plugin-specific content. */
export function callPluginApi(
  pluginId: string,
  path: string,
  init?: RequestInit,
  projectId = '',
): Promise<Response> {
  return fetch(pluginApiPath(pluginId, path, projectId), init);
}

/** Builds `?project=<id>&<extra>` for project-scoped workspace endpoints. */
function projectQuery(project: string, extra = ''): string {
  const parts: string[] = [];
  if (project) parts.push('project=' + encodeURIComponent(project));
  if (extra) parts.push(extra);
  return parts.length ? '?' + parts.join('&') : '';
}

/** The stored text body of a text attachment (UTF-8). */
export function attachmentTextUrl(sessionId: string, attachmentId: string): string {
  return (
    `/api/sessions/${encodeURIComponent(sessionId)}/attachments/${encodeURIComponent(attachmentId)}/text`
  );
}

/** Original or thumbnail URL; both are re-authorized against the session. */
export function attachmentUrl(sessionId: string, attachmentId: string, thumbnail = false): string {
  return (
    `/api/sessions/${encodeURIComponent(sessionId)}/attachments/${encodeURIComponent(attachmentId)}` +
    (thumbnail ? '/thumbnail' : '')
  );
}

export interface WsConnection {
  stop(): void;
  send(data: unknown): boolean;
}

export function connectWS(onEvent: (ev: WsEvent) => void): WsConnection {
  let closed = false;
  let ws: WebSocket | null = null;
  let timer: number | undefined;
  let attempt = 0;

  const nextDelayMs = () => {
    const base = Math.min(8000, 500 * Math.pow(2, attempt));
    attempt = Math.min(attempt + 1, 5);
    const jitter = Math.floor(Math.random() * 250);
    return base + jitter;
  };

  const open = () => {
    if (closed) return;
    const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
    ws = new WebSocket(`${proto}//${location.host}/ws`);
    ws.onopen = () => {
      attempt = 0;
    };
    ws.onmessage = (e) => {
      try {
        onEvent(JSON.parse(e.data) as WsEvent);
      } catch {
        // ignore malformed frames
      }
    };
    ws.onclose = () => {
      if (!closed) timer = window.setTimeout(open, nextDelayMs());
    };
  };
  open();

  return {
    stop() {
      closed = true;
      if (timer) clearTimeout(timer);
      ws?.close();
    },
    send(data: unknown) {
      if (!ws || ws.readyState !== WebSocket.OPEN) return false;
      ws.send(JSON.stringify(data));
      return true;
    },
  };
}
