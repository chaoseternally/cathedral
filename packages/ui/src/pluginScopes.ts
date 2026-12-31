import type {
  PluginScope,
  PluginScopeGrant,
  PluginScopeGrantInput,
  ScopeGrantRequest,
  WsEvent,
} from './types.ts';

export type GrantRisk = 'low' | 'medium' | 'high';

export function scopeGrantRisk(grant: { kind: string; mode?: string; config?: Record<string, unknown> }): GrantRisk {
  if (grant.kind === 'shell') return 'high';
  if (grant.kind === 'project_fs' && grant.mode === 'rw') return 'high';
  if (grant.kind === 'net' && grant.config?.allow_private_net === true) return 'high';
  if (grant.kind === 'sessions') return 'high';
  if (grant.kind === 'cron' || grant.kind === 'subagent' || grant.kind === 'mcp' || grant.kind === 'net') return 'medium';
  if (grant.kind === 'project_fs') return 'medium';
  return 'low';
}

export function scopeGrantSummary(grant: {
  kind: string;
  target?: string;
  mode?: string;
  config?: Record<string, unknown>;
}): string {
  const parts = [grant.kind];
  if (grant.target) parts.push(grant.target);
  if (grant.mode) parts.push(grant.mode);
  const notes: string[] = [];
  if (grant.kind === 'net') {
    if (grant.config?.allow_private_net === true) notes.push('private net / localhost');
    const hosts = Array.isArray(grant.config?.allow_hosts) ? grant.config.allow_hosts : [];
    if (hosts.length) notes.push(`hosts: ${hosts.join(', ')}`);
  }
  if (grant.kind === 'sessions') {
    const ops = ['read', 'create', 'send'].filter((op) => grant.config?.[op] === true);
    if (ops.length) notes.push(ops.join(', '));
  }
  if (grant.kind === 'shell') {
    if (grant.config?.allow_net === true) notes.push('network');
    const binds = Array.isArray(grant.config?.ro_binds)
      ? grant.config.ro_binds.filter((v): v is string => typeof v === 'string' && v.trim() !== '')
      : [];
    if (binds.length) notes.push(`ro_binds: ${binds.join(', ')}`);
  }
  const head = parts.join(' · ');
  return notes.length ? `${head} (${notes.join('; ')})` : head;
}

export function isPrivateNetOptIn(grant: PluginScopeGrantInput): boolean {
  return grant.kind === 'net' && grant.mode === 'allow' && grant.config?.allow_private_net === true;
}

export function activeScopeGrants(scope: PluginScope): PluginScopeGrant[] {
  return (scope.grants || []).filter((g) => !g.revoked_at && g.mode !== 'deny');
}

export function scopeGrantFromEvent(ev: WsEvent): ScopeGrantRequest | null {
  const reqId = ev.req_id || ev.id || '';
  if (!reqId || !ev.scope_id) return null;
  const grants = Array.isArray(ev.grants)
    ? ev.grants.filter((g): g is PluginScopeGrantInput => Boolean(g && typeof g.kind === 'string' && g.kind.trim() !== ''))
    : [];
  if (!grants.length) return null;
  return {
    req_id: reqId,
    plugin_id: ev.plugin_id || '',
    scope_id: ev.scope_id,
    scope_label: ev.scope_label || ev.scope_id,
    grants,
    reason: typeof ev.reason === 'string' ? ev.reason : '',
    timeout_ms: ev.timeout_ms,
  };
}

export function enqueueGrantRequest(
  queue: readonly ScopeGrantRequest[],
  req: ScopeGrantRequest,
): ScopeGrantRequest[] {
  if (queue.some((entry) => entry.req_id === req.req_id)) return [...queue];
  return [...queue, req];
}

export function dequeueGrantRequest(
  queue: readonly ScopeGrantRequest[],
  reqId: string,
): ScopeGrantRequest[] {
  return queue.filter((entry) => entry.req_id !== reqId);
}
