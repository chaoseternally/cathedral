import type {
  BackgroundJob,
  CompactionConfig,
  ContextInfo,
  CronJob,
  GitChange,
  McpServer,
  MessageNode,
  ModelInfo,
  PendingApproval,
  ProviderStatus,
  Role,
  Session,
  SkillMeta,
  TreeNode,
  WsEvent,
} from './types';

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

export const api = {
  health: () => jsonFetch<{ status: string; version: string; fake_llm: boolean }>('/api/health'),
  listModels: (refresh = false) =>
    jsonFetch<{ models: ModelInfo[]; errors: Record<string, string>; cached: boolean }>(
      `/api/models${refresh ? '?refresh=1' : ''}`,
    ),
  providers: () => jsonFetch<{ fake_llm: boolean; encrypted: boolean; providers: ProviderStatus[] }>('/api/providers'),
  clearProviderSecret: (providerId: string) =>
    jsonFetch<{ cleared: string }>(`/api/providers/${encodeURIComponent(providerId)}/secret`, { method: 'DELETE' }),
  codexOAuthStart: () => jsonFetch<{ auth_url: string }>('/api/providers/codex/oauth/start', { method: 'POST' }),
  saveSetting: (key: string, value: string) =>
    jsonFetch<{ saved: string }>('/api/settings', { method: 'POST', body: JSON.stringify({ key, value }) }),
  defaultModel: () => jsonFetch<{ provider: string; model: string }>('/api/settings/default-model'),
  saveDefaultModel: (provider: string, model: string) =>
    jsonFetch<{ provider: string; model: string }>('/api/settings/default-model', {
      method: 'POST',
      body: JSON.stringify({ provider, model }),
    }),

  listRoles: () => jsonFetch<{ roles: Role[] }>('/api/roles'),
  createRole: (role: Omit<Role, 'id'>) => jsonFetch<Role>('/api/roles', { method: 'POST', body: JSON.stringify(role) }),
  deleteRole: (id: string) => jsonFetch<{ deleted: string }>(`/api/roles/${encodeURIComponent(id)}`, { method: 'DELETE' }),

  listSessions: () => jsonFetch<{ sessions: Session[] }>('/api/sessions'),
  createSession: (title: string, role_id = '') =>
    jsonFetch<Session>('/api/sessions', { method: 'POST', body: JSON.stringify({ title, role_id }) }),
  renameSession: (id: string, title: string) =>
    jsonFetch<Session>(`/api/sessions/${encodeURIComponent(id)}`, {
      method: 'PATCH',
      body: JSON.stringify({ title }),
    }),
  deleteSession: (id: string) =>
    jsonFetch<{ deleted: string }>(`/api/sessions/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  listMessages: (sessionId: string, all = false) =>
    jsonFetch<{ messages: MessageNode[] }>(
      `/api/sessions/${encodeURIComponent(sessionId)}/messages${all ? '?all=1' : ''}`,
    ),
  sendMessage: (sessionId: string, content: string, model: string, provider = '', parentId = '') =>
    jsonFetch<{ user_message: MessageNode; assistant_message: MessageNode; cancelled?: boolean }>(
      `/api/sessions/${encodeURIComponent(sessionId)}/messages`,
      { method: 'POST', body: JSON.stringify({ content, model, provider, parent_id: parentId }) },
    ),
  cancelSession: (sessionId: string) =>
    jsonFetch<{ session_id: string; cancelled: boolean }>(
      `/api/sessions/${encodeURIComponent(sessionId)}/cancel`,
      { method: 'POST' },
    ),

  sessionBranches: (sessionId: string) =>
    jsonFetch<{ session_id: string; active_head_id: string; nodes: MessageNode[] }>(
      `/api/sessions/${encodeURIComponent(sessionId)}/branches`,
    ),
  switchBranch: (sessionId: string, head_id: string) =>
    jsonFetch<{ session_id: string; active_head_id: string }>(
      `/api/sessions/${encodeURIComponent(sessionId)}/branch`,
      { method: 'POST', body: JSON.stringify({ head_id }) },
    ),
  forkSession: (sessionId: string, messageId: string) =>
    jsonFetch<{ session: Session; messages: MessageNode[] }>(
      `/api/sessions/${encodeURIComponent(sessionId)}/fork`,
      { method: 'POST', body: JSON.stringify({ message_id: messageId }) },
    ),
  sessionContext: (sessionId: string, provider = '', model = '') => {
    const query = model
      ? `?provider=${encodeURIComponent(provider)}&model=${encodeURIComponent(model)}`
      : '';
    return jsonFetch<ContextInfo>(`/api/sessions/${encodeURIComponent(sessionId)}/context${query}`);
  },
  compactionConfig: () => jsonFetch<CompactionConfig>('/api/context/config'),
  saveCompactionConfig: (cfg: {
    limit_tokens: number;
    autocompact_ratio: number;
    autocompact_enabled: boolean;
    keep_recent_messages: number;
    reserve_tokens: number;
  }) =>
    jsonFetch<CompactionConfig>('/api/context/config', { method: 'POST', body: JSON.stringify(cfg) }),
  compactSession: (sessionId: string, provider = '', model = '') =>
    jsonFetch<{ session_id: string; summary: string; covered_through_id: string; compacted_count: number }>(
      `/api/sessions/${encodeURIComponent(sessionId)}/compact`,
      { method: 'POST', body: JSON.stringify({ provider, model }) },
    ),

  listApprovals: () => jsonFetch<{ approvals: PendingApproval[] }>('/api/approvals'),
  resolveApproval: (id: string, allow: boolean) =>
    jsonFetch<{ id: string; allow: boolean }>(`/api/approvals/${encodeURIComponent(id)}`, {
      method: 'POST',
      body: JSON.stringify({ allow }),
    }),

  listSkills: () => jsonFetch<{ skills: SkillMeta[] }>('/api/skills'),
  listMCP: () => jsonFetch<{ servers: McpServer[] }>('/api/mcp'),
  addMCP: (srv: Omit<McpServer, 'id'>) => jsonFetch<McpServer>('/api/mcp', { method: 'POST', body: JSON.stringify(srv) }),
  deleteMCP: (id: string) => jsonFetch<{ deleted: string }>(`/api/mcp/${encodeURIComponent(id)}`, { method: 'DELETE' }),

  listCrons: () => jsonFetch<{ crons: CronJob[] }>('/api/crons'),
  createCron: (c: { name: string; schedule: string; prompt: string; role_id?: string }) =>
    jsonFetch<CronJob>('/api/crons', { method: 'POST', body: JSON.stringify(c) }),
  deleteCron: (id: string) => jsonFetch<{ deleted: string }>(`/api/crons/${encodeURIComponent(id)}`, { method: 'DELETE' }),

  listSubagents: () => jsonFetch<{ jobs: BackgroundJob[] }>('/api/subagents'),
  spawnSubagent: (title: string, prompt: string, role_id = '') =>
    jsonFetch<BackgroundJob>('/api/subagents', { method: 'POST', body: JSON.stringify({ title, prompt, role_id }) }),

  exportConfig: (includeSecrets: boolean) =>
    jsonFetch<{ bundle: string; roles_count: number }>(`/api/config/export?include_secrets=${includeSecrets ? '1' : '0'}`),
  importConfig: (bundle: string) =>
    jsonFetch<{ imported_roles: number; theme: string }>('/api/config/import', { method: 'POST', body: JSON.stringify({ bundle }) }),

  workspaceFiles: () => jsonFetch<{ files: string[] }>('/api/workspace/files'),
  workspaceTree: (path = '') =>
    jsonFetch<{ path: string; nodes: TreeNode[] }>(
      `/api/workspace/tree${path ? '?path=' + encodeURIComponent(path) : ''}`,
    ),
  workspaceFile: (path: string) => jsonFetch<{ path: string; content: string }>(`/api/workspace/file?path=${encodeURIComponent(path)}`),
  workspaceGit: () => jsonFetch<{ changes: GitChange[] }>('/api/workspace/git'),
  workspaceDiff: (path = '') =>
    jsonFetch<{ path: string; diff: string }>(`/api/workspace/diff${path ? '?path=' + encodeURIComponent(path) : ''}`),
};

export function connectWS(onEvent: (ev: WsEvent) => void): () => void {
  let closed = false;
  let ws: WebSocket | null = null;
  let timer: number | undefined;

  const open = () => {
    if (closed) return;
    const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
    ws = new WebSocket(`${proto}//${location.host}/ws`);
    ws.onmessage = (e) => {
      try {
        onEvent(JSON.parse(e.data) as WsEvent);
      } catch {
        // ignore malformed frames
      }
    };
    ws.onclose = () => {
      if (!closed) timer = window.setTimeout(open, 1500);
    };
  };
  open();

  return () => {
    closed = true;
    if (timer) clearTimeout(timer);
    ws?.close();
  };
}
