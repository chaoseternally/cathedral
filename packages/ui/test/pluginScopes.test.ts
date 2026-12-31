import test from 'node:test';
import assert from 'node:assert/strict';
import {
  activeScopeGrants,
  dequeueGrantRequest,
  enqueueGrantRequest,
  isPrivateNetOptIn,
  scopeGrantFromEvent,
  scopeGrantRisk,
  scopeGrantSummary,
} from '../src/pluginScopes.ts';

test('scopeGrantFromEvent parses valid requests and ignores malformed frames', () => {
  assert.equal(scopeGrantFromEvent({ type: 'scope_grant_requested' }), null);
  assert.equal(scopeGrantFromEvent({ type: 'scope_grant_requested', req_id: 'greq_1' }), null);
  assert.equal(
    scopeGrantFromEvent({ type: 'scope_grant_requested', req_id: 'greq_1', scope_id: 'scp_1', grants: [] }),
    null,
  );

  const req = scopeGrantFromEvent({
    type: 'scope_grant_requested',
    req_id: 'greq_1',
    plugin_id: 'bots',
    scope_id: 'scp_1',
    scope_label: 'Reed',
    reason: 'Need access to cathedral repo',
    grants: [{ kind: 'project_fs', target: 'cathedral', mode: 'ro' }],
  });
  assert.ok(req);
  assert.equal(req.req_id, 'greq_1');
  assert.equal(req.plugin_id, 'bots');
  assert.equal(req.scope_label, 'Reed');
  assert.equal(req.grants.length, 1);
});

test('scope grant queue deduplicates and dequeues cleanly', () => {
  const req = {
    req_id: 'greq_1',
    plugin_id: 'bots',
    scope_id: 'scp_1',
    scope_label: 'Reed',
    grants: [{ kind: 'net', mode: 'allow' }],
    reason: '',
  };
  const q1 = enqueueGrantRequest([], req);
  assert.equal(q1.length, 1);
  const q2 = enqueueGrantRequest(q1, req);
  assert.equal(q2.length, 1);
  assert.equal(dequeueGrantRequest(q2, 'greq_1').length, 0);
});

test('scopeGrantRisk and private net opt-in highlight elevated grants', () => {
  assert.equal(scopeGrantRisk({ kind: 'private_fs', mode: 'rw' }), 'low');
  assert.equal(scopeGrantRisk({ kind: 'project_fs', mode: 'ro' }), 'medium');
  assert.equal(scopeGrantRisk({ kind: 'project_fs', mode: 'rw' }), 'high');
  assert.equal(scopeGrantRisk({ kind: 'shell', mode: 'private_only' }), 'high');
  assert.equal(scopeGrantRisk({ kind: 'net', mode: 'allow', config: { allow_private_net: false } }), 'medium');
  assert.equal(scopeGrantRisk({ kind: 'net', mode: 'allow', config: { allow_private_net: true } }), 'high');
  assert.equal(isPrivateNetOptIn({ kind: 'net', mode: 'allow', config: { allow_private_net: true } }), true);
  assert.equal(isPrivateNetOptIn({ kind: 'net', mode: 'allow', config: { allow_private_net: false } }), false);
});

test('scopeGrantSummary and activeScopeGrants format grants cleanly', () => {
  assert.equal(
    scopeGrantSummary({ kind: 'net', mode: 'allow', config: { allow_private_net: true, allow_hosts: ['localhost'] } }),
    'net · allow (private net / localhost; hosts: localhost)',
  );
  assert.equal(
    scopeGrantSummary({ kind: 'sessions', target: 'proj_1', mode: 'allow', config: { read: true, send: true } }),
    'sessions · proj_1 · allow (read, send)',
  );
  assert.equal(
    scopeGrantSummary({ kind: 'shell', mode: 'scoped', config: { allow_net: true, ro_binds: ['/opt/tools'] } }),
    'shell · scoped (network; ro_binds: /opt/tools)',
  );
  const active = activeScopeGrants({
    scope_id: 'scp_1',
    owner_plugin_id: 'bots',
    label: 'Reed',
    private_root: '/x',
    grants_version: 2,
    created_at: '',
    updated_at: '',
    grants: [
      { id: '1', scope_id: 'scp_1', kind: 'private_fs', target: '', mode: 'rw', config: {}, granted_by: 'default', created_at: '' },
      { id: '2', scope_id: 'scp_1', kind: 'shell', target: '', mode: 'deny', config: {}, granted_by: 'user', created_at: '', revoked_at: '2026-12-24T00:00:00Z' },
    ],
  });
  assert.equal(active.length, 1);
  assert.equal(active[0]?.kind, 'private_fs');
});
