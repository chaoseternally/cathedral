import type { GitChange, MessageNode, ProviderStatus, Role, Session, WsEvent } from './types';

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
  providers: () => jsonFetch<{ fake_llm: boolean; providers: ProviderStatus[] }>('/api/providers'),
  codexOAuthStart: () => jsonFetch<{ auth_url: string }>('/api/providers/codex/oauth/start', { method: 'POST' }),

  listRoles: () => jsonFetch<{ roles: Role[] }>('/api/roles'),
  createRole: (role: Omit<Role, 'id'>) => jsonFetch<Role>('/api/roles', { method: 'POST', body: JSON.stringify(role) }),
  deleteRole: (id: string) => jsonFetch<{ deleted: string }>(`/api/roles/${encodeURIComponent(id)}`, { method: 'DELETE' }),

  listSessions: () => jsonFetch<{ sessions: Session[] }>('/api/sessions'),
  createSession: (title: string, role_id = '') =>
    jsonFetch<Session>('/api/sessions', { method: 'POST', body: JSON.stringify({ title, role_id }) }),
  listMessages: (sessionId: string) =>
    jsonFetch<{ messages: MessageNode[] }>(`/api/sessions/${encodeURIComponent(sessionId)}/messages`),
  sendMessage: (sessionId: string, content: string, model: string, provider = '') =>
    jsonFetch<{ user_message: MessageNode; assistant_message: MessageNode }>(
      `/api/sessions/${encodeURIComponent(sessionId)}/messages`,
      { method: 'POST', body: JSON.stringify({ content, model, provider }) },
    ),

  exportConfig: (includeSecrets: boolean) =>
    jsonFetch<{ bundle: string; roles_count: number }>(`/api/config/export?include_secrets=${includeSecrets ? '1' : '0'}`),
  importConfig: (bundle: string) =>
    jsonFetch<{ imported_roles: number; theme: string }>('/api/config/import', { method: 'POST', body: JSON.stringify({ bundle }) }),

  workspaceFiles: () => jsonFetch<{ files: string[] }>('/api/workspace/files'),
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
