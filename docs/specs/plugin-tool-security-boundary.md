# Plugin Tool Security Boundary & Scoped Capabilities

Status: Implemented (Phases 1–4 + UI; Phase 5 and scoped `mcp_servers` forwarding deferred)
Date: 2026-12-23
Scope: Universal Cathedral Core (`packages/core`, `docs/plugins.md`, plugin RPC & Agent API)

This specification defines the single permission model, isolation boundary, and host-tool contract allowing any Cathedral plugin (including multi-entity plugins such as global companions, research agents, or automation plugins) to safely use Cathedral's built-in tools, filesystems, shell, MCP servers, skills, sessions, subagents, durable jobs, and schedules — **without** giving up isolation between entities, between plugins, or between plugins and ungranted host/project data.

---

## 1. Current State & Gaps

Verified against the current codebase:

| Surface | Existing file | Current gap |
| --- | --- | --- |
| Capability registry | [Plugins.fl](../../packages/core/src/Cathedral/Core/Plugins.fl) | Flat manifest list (`fs_read`, `fs_write`, `shell`, `net`, `mcp`, `subagent`, `core_override`, `ui_slot`, `llm`, `sessions_read`, `sessions_write`, `cron`, `ui_ask`, `agent_run`). No per-entity scope or per-project grant model. |
| Plugin agent runs | [ffi_plugin_agents.go](../../packages/core/src/Cathedral/Core/ffi_plugin_agents.go) | `pluginAgentBridge` exposes only plugin-defined callback tools (`in.Tools`). `issueScopedSession("", dir, session.bridge)` leaves `sessionID` and `projectID` empty, so no Cathedral built-in tools, skills, MCP servers, sessions, or subagents are reachable. |
| External ACP isolation | [ffi_plugin_agents.go](../../packages/core/src/Cathedral/Core/ffi_plugin_agents.go) | Soft boundary only (`strict: false`, `provider_persistence: "allow"`). External ACP binaries are denied their own built-in tools via config/`session/request_permission → deny`, not wrapped in an OS sandbox. |
| Built-in shell sandbox | [ffi_daemon.go](../../packages/core/src/Cathedral/Core/ffi_daemon.go) | `runShellTool` uses `--ro-bind / /` and falls back to unsandboxed `bash -c` if `bwrap` is absent or `UseBwrap == false`. |
| Plugin process sandbox | [ffi_plugin_rpc.go](../../packages/core/src/Cathedral/Core/ffi_plugin_rpc.go) | `buildPluginCommand` already implements the stronger runtime-only mount set (`/nix/store`, `/usr`, `/bin`, `/sbin`, `/lib`, `/lib64`, minimal `/etc/*`, `--unshare-pid`, conditional `--unshare-net`, `--tmpfs /tmp`, `--bind dataDir`, `--ro-bind cfg.Root`). |
| Policy enforcement | [ffi_daemon.go](../../packages/core/src/Cathedral/Core/ffi_daemon.go) | `enforcePolicy` evaluates global `activePolicyProfile()` plus `subagentRuntime` and `cronRuntime`. It has no `pluginScopeRuntime` for plugin/scope/run intersection. |
| Sessions & subagents | [ffi_plugin_sessions.go](../../packages/core/src/Cathedral/Core/ffi_plugin_sessions.go) | Confined to `p.cfg.ProjectID` (or daemon workspace when empty). No host-issued opaque scope for global multi-entity plugins. Subagents launched from a scoped run would currently inherit daemon workspace policy instead of a narrowed caller scope. |
| Crons | [ffi_plugin_crons.go](../../packages/core/src/Cathedral/Core/ffi_plugin_crons.go) | Name-prefix ownership (`[plugin:<id>] `). Missing one-shot times, atomic update/pause/resume, restart catch-up, run lookup/cancel, and completion delivery into an owned target. |
| Background jobs | [ffi_plugin_jobs.go](../../packages/core/src/Cathedral/Core/ffi_plugin_jobs.go) | In-memory only (`pluginJobsMaxRetained = 200`); lost on daemon restart. |
| Attachments | `Attachments.fl` | Deferred: plugins store their own files/uploads inside `scope.private_root`. A Core attachments bridge is only needed later for referencing shared Cathedral session attachments. |

### 1.1 Layering: Core vs. Plugin API vs. Plugins

To keep Cathedral's trusted computing base small:

- **Core (enforcement & host state only):** `plugin_scopes` / `plugin_scope_grants`, `resolveScopedPath`, `execScopedShell`, `enforcePolicy` (`pluginScopeRuntime`), scoped dispatch inside `agents/run` & `acp_mcp.go`, `SSRF` check for `web_fetch`, scope inheritance/isolation for `subagents`, `sessions`, and `crons`, and durable `plugin_jobs`. No domain concepts (companions, memory engines, virtual-FS UX, inter-entity messaging, status generation) enter Core.
- **Built-in plugins (reused, never duplicated):** `cathedral-core-tools` (`read`, `write`, `edit`, `glob`, `grep`, `shell`, `web_fetch`), `cathedral-subagents` (`subagent_*`), `cathedral-mcp`, and `cathedral-skills` (`use_skill`) continue to own their tool schemas and implementations; Core invokes them under the scoped runtime instead of writing parallel tool implementations.
- **External plugins:** own domain models, UX, memory, files/attachments inside `scope.private_root`, self-configuration tools, inter-entity messaging (bounded by each recipient's own `scope_id`), and Activity presentation (consuming durable `plugin_jobs` / `cron_completed` / `subagent` updates).

---

## 2. Core Principles

1. **Deny by default, monotonic narrowing.**
   Every tool call, RPC callback, filesystem operation, shell exec, subagent spawn, and scheduled fire is checked against the intersection of five layers:

   ```text
   EffectivePermission =
       EnabledBuiltins          (cathedral-core-tools, cathedral-subagents, cathedral-mcp, cathedral-skills)
     ∩ ManifestCapabilities     (plugin.json `capabilities`, approved in Settings → Plugins)
     ∩ GlobalPolicyProfile      (Settings policy profile: allow | ask | deny)
     ∩ ScopeGrants              (host-issued `scope_id`: private root + explicit user-approved grants)
     ∩ RunRequestAllowlist      (per-`agents/run` `host_tools` and `mcp_servers` — can only narrow)
   ```

   No lower layer may widen a permission denied or absent in a higher layer.

2. **One host-enforced execution boundary across Native and ACP (reusing built-ins).**
   External ACP agents (`opencode-acp`, `agy-acp`, `codex-acp`, plugin-provided ACP) keep their **own** built-in agent tools strictly denied (`isolation.agent_tools = "deny"`). Every granted Cathedral tool (`read`, `write`, `edit`, `glob`, `grep`, `shell`, `web_fetch`, `read_session`, `use_skill`, `subagent_*`, approved MCP tools) dispatches through Cathedral's existing built-in plugins (`cathedral-core-tools`, `cathedral-subagents`, `cathedral-mcp`, `cathedral-skills`) wrapped by the scoped runtime (`resolveScopedPath`, `execScopedShell`, `enforcePolicy`) — never re-implemented in a separate Core toolset and never executed inside the external ACP binary.

3. **No self-granting.**
   A plugin may declare maximum `capabilities` in `plugin.json` and may **request** scope grants, but it can never silently grant itself access to a user's project directory, host shell, network, sessions, MCP servers, skills, or subagents.

4. **No confused deputy / authority laundering.**
   - Delegating to a subagent, scheduling a cron, or sending a message to another entity never grants effects or paths the caller's scope does not hold.
   - Plugin-defined callback tools (`in.Tools`) never fall through to Cathedral's built-in tool dispatcher.
   - Name collisions between `in.Tools` and `in.HostTools` fail validation at `agents/run` time (`TOOL_NAME_CONFLICT`).

5. **Headless safety.**
   Background, scheduled, and delegated runs never park on interactive approval (`awaitApproval`). Any remaining `ask` resolves to `deny` (or fails fast with `APPROVAL_REQUIRED`). Foreground interactive runs may opt into `approval_mode: "ask"`.

6. **Fail closed.**
   If strict `bwrap` isolation cannot be constructed for scoped `shell`, execution fails with `SANDBOX_UNAVAILABLE`. Scoped shell never falls back to unsandboxed `bash -c`.

7. **Live revocation.**
   Revoking a scope or grant checks out at **every** tool invocation, shell exec, subagent step, and cron fire — not only at scope creation — and bumps `grants_version` so cached persistent ACP sessions become `SESSION_STALE`.

---

## 3. Opaque Host-Issued Scopes

A **scope** (`scope_id = scp_<uuid>`) is an isolated, host-owned capability container belonging to exactly one plugin (`owner_plugin_id`). Multi-entity plugins create one scope per entity (for example, one per companion, workspace profile, or workflow) so entities cannot see or touch each other's files, sessions, subagents, crons, or grants.

### 3.1 Storage Contract (SQLite)

Proposed tables in the daemon SQLite schema:

```sql
CREATE TABLE IF NOT EXISTS plugin_scopes (
  id              TEXT PRIMARY KEY,              -- scp_<uuid>
  owner_plugin_id TEXT NOT NULL,                 -- validated cfg.PluginID
  label           TEXT NOT NULL DEFAULT '',      -- shown in approval/consent UI
  private_root    TEXT NOT NULL,                 -- host-allocated under ~/.cathedral/plugin-data/<plugin>/scopes/<scope>/
  grants_version  INTEGER NOT NULL DEFAULT 1,    -- incremented on every grant mutation or revocation
  created_at      TEXT NOT NULL,
  updated_at      TEXT NOT NULL,
  revoked_at      TEXT                           -- NULL while active
);
CREATE INDEX IF NOT EXISTS idx_plugin_scopes_owner ON plugin_scopes(owner_plugin_id);

CREATE TABLE IF NOT EXISTS plugin_scope_grants (
  id              TEXT PRIMARY KEY,              -- grn_<uuid>
  scope_id        TEXT NOT NULL REFERENCES plugin_scopes(id) ON DELETE CASCADE,
  kind            TEXT NOT NULL,                 -- private_fs | project_fs | shell | net | mcp | skills | sessions | subagent | cron
  target          TEXT NOT NULL DEFAULT '',      -- e.g. project_id, server_id, skill_name, or '*'
  mode            TEXT NOT NULL,                 -- e.g. ro | rw | allow | deny | private_only | scoped
  config_json     TEXT NOT NULL DEFAULT '{}',    -- kind-specific constraints (subpaths, allow_hosts, roles, limits)
  granted_by      TEXT NOT NULL,                 -- 'default' | 'user'
  created_at      TEXT NOT NULL,
  revoked_at      TEXT,
  UNIQUE (scope_id, kind, target)
);
CREATE INDEX IF NOT EXISTS idx_scope_grants_scope ON plugin_scope_grants(scope_id);
```

### 3.2 Default Grants on Scope Creation

When a plugin calls `scopes/create`, the host creates `private_root` (mode `0700`) and seeds **only**:

| Grant kind | Default |
| --- | --- |
| `private_fs` | `rw` (inside `private_root` only) |
| `project_fs` | *(none)* |
| `shell` | `deny` |
| `net` | `deny` |
| `mcp` | `deny` |
| `skills` | `deny` |
| `sessions` | `deny` |
| `subagent` | `deny` |
| `cron` | `deny` |

### 3.3 Grant Kinds & Constraints

| `kind` | `target` | `mode` | `config_json` | Notes |
| --- | --- | --- | --- | --- |
| `private_fs` | `""` | `ro` \| `rw` | `{}` | Host-allocated directory only; never caller-supplied path. |
| `project_fs` | `<project_id>` | `ro` \| `rw` | `{}` | Requires user consent. Whole-project canonicalized root in Phase 1; `subpaths` restriction is deferred to a later phase. |
| `shell` | `""` | `deny` \| `private_only` \| `scoped` | `{"timeout_max_s": 300, "ro_binds": []}` | `private_only` mounts only `private_root`; `scoped` also mounts active `project_fs` grants with matching `ro`/`rw`. `PATH` is inherited from the host (absolute entries only). Optional `ro_binds` adds explicit read-only host mounts (never `/`, `$HOME`, or `~/.cathedral`). |
| `net` | `""` | `deny` \| `allow` | `{"allow_hosts": [], "allow_private_net": false}` | Empty `allow_hosts` means any public host. SSRF blocking (loopback, link-local, RFC1918, cloud metadata) is **on by default** and may be explicitly opted out per grant via `allow_private_net: true` for local dev servers. Governs both `web_fetch` and `shell` (`--unshare-net` when denied). |
| `mcp` | `<server_id>` | `deny` \| `allow` | `{"tools": []}` | Empty `tools` allows all non-excluded tools of that MCP server. Excludes Cathedral's built-in bridge. |
| `skills` | `<skill_name>` \| `*` | `deny` \| `allow` | `{}` | Intersected with `cathedral-skills` enabled state. |
| `sessions` | `<project_id>` \| `*` | `deny` \| `allow` | `{"read": false, "create": false, "send": false}` | Never grants access to another plugin's private sessions/scopes. |
| `subagent` | `<role_id>` \| `*` | `deny` \| `allow` | `{"max_concurrent": 2}` | Depth is hard-capped at `1`. Child inherits narrowed scope grants. |
| `cron` | `""` | `deny` \| `allow` | `{"one_shot": true, "recurring": true, "max_active": 16}` | Scheduled runs execute under the same `scope_id`; revocation checked at fire time. |

### 3.4 Scope RPC Methods

Proposed plugin host callbacks (all owner-checked against `p.cfg.PluginID`; foreign `scope_id` returns `-32001`):

| Method | Purpose | Elevation |
| --- | --- | --- |
| `scopes/create` | Allocate a new scope `{ label }` → `{ scope_id, grants_version, grants }` | No elevation (default grants only) |
| `scopes/list` | List scopes owned by caller | Read-only |
| `scopes/get` | Read scope status, `grants_version`, and active grants | Read-only |
| `scopes/request_grant` | Ask user to approve one or more non-default grants `{ scope_id, grants, reason }` | Emits `scope_grant_requested`; **blocks up to clamped timeout or returns `pending`** — plugin cannot approve itself |
| `scopes/revoke_grant` | Narrow/revoke one of the caller's own grants immediately | Allowed (narrowing only) |
| `scopes/revoke` | Revoke the entire scope; cancels active runs, shell trees, subagents, and crons | Allowed (narrowing only) |

Host HTTP API for UI (**Settings → Plugins → Scopes** and consent modal):

- `GET /api/plugins/:id/scopes`
- `POST /api/plugins/:id/scopes/:scope_id/grants` (user grant/update/revoke; bumps `grants_version`)
- `POST /api/plugins/:id/scopes/:scope_id/revoke`
- `POST /api/plugin-grant-requests/:req_id` (approve/deny pending `scopes/request_grant`)

---

## 4. Capability Registry

Add dedicated `"scopes"` to `known_capabilities` in [Plugins.fl](../../packages/core/src/Cathedral/Core/Plugins.fl) so scope management is explicitly visible in the Settings → Plugins consent modal.

- `"scopes"` gates `scopes/*` lifecycle calls.
- Attaching/using any privileged grant (`project_fs`, `shell`, `net`, `mcp`, `skills`, `sessions`, `subagent`, `cron`) **additionally** requires the matching existing manifest capability (`fs_read`/`fs_write`, `shell`, `net`, `mcp`, `fs_read`, `sessions_read`/`sessions_write`, `subagent`, `cron`).
- A plugin declaring only `["ui_slot", "agent_run"]` keeps today's exact minimal footprint.

---

## 5. Multi-Root Filesystem & Strict Scoped Shell

### 5.1 Multi-Root Path Resolution

Introduce `resolveScopedPath(scope, rawPath, mode)` (replaces single-root `resolveSafePathIn` for scoped runs):

1. Address forms:
   - Relative path (`notes/todo.md`) → resolved inside `scope.private_root`.
   - `private:/notes/todo.md` → resolved inside `scope.private_root`.
   - `project:<project_id>:/src/main.go` → resolved inside that granted project root.
   - Absolute path → accepted **only** if it cleans inside `scope.private_root` or an active `project_fs` grant root (whole-project root in Phase 1; `subpaths` check reserved for later).
2. Containment check:
   - Reject NUL bytes, `..` traversal, and empty paths.
   - Canonicalize via `filepath.EvalSymlinks` (for `write`/`edit` of non-existent targets, canonicalize the nearest existing ancestor and join the remaining relative segments).
   - Verify the canonical path stays inside the exact matched root (and inside an allowed `subpath` if restricted).
   - Explicitly reject access to Cathedral internal directories (`~/.cathedral/plugin-data/<other_plugin>`, `~/.cathedral/plugin-data/<this_plugin>/scopes/<other_scope>`, daemon SQLite DB, auth/provider credential files) even if somehow nested or symlinked.
3. Mode check:
   - `read` / `glob` / `grep` require `ro` or `rw` grant on the matched root.
   - `write` / `edit` require `rw` grant on the matched root.
4. Errors: `PATH_ESCAPES_SCOPE` or `GRANT_DENIED`.

### 5.2 Strict Scoped Shell (`execScopedShell`)

Scoped plugin `shell` calls **must not** reuse `runShellTool`'s `--ro-bind / /` path. They use a dedicated runtime-only `bwrap` profile modeled on `buildPluginCommand` ([ffi_plugin_rpc.go](../../packages/core/src/Cathedral/Core/ffi_plugin_rpc.go)):

```text
bwrap
  --die-with-parent
  --unshare-pid
  --unshare-ipc
  --unshare-uts
  --dev /dev
  --proc /proc
  --tmpfs /tmp
  --ro-bind <runtime dir> <runtime dir>     # existing of /nix/store, /usr, /bin, /sbin, /lib, /lib64
  --ro-bind <etc file> <etc file>           # resolv.conf, hosts, nsswitch.conf, passwd, group, ssl, ca-certificates, ld.so.*
  [--unshare-net]                           # ALWAYS set unless scope has active `net: allow` grant
  --ro-bind|--bind <private_root> <private_root>
  # For each active project_fs grant (only when shell mode == "scoped"):
  #   --ro-bind|--bind <project_root> <project_root>
  #   (if subpath restriction is added later: --tmpfs <project_root>, then bind only allowed subpaths)
  --chdir <selected_cwd>                    # private_root by default, or explicitly requested granted project dir
  -- bash -c <command>
```

Additional hardening:
- **Process group kill** (`Setpgid: true`, `syscall.Kill(-pid, SIGKILL)`) on timeout, cancellation, or grant revocation.
- **Scrubbed environment**: `PATH`, `LANG`, `LC_ALL`, `TMPDIR=/tmp`, `HOME=<private_root>/home`. No daemon env vars, no provider API keys, no Cathedral tokens.
- **Network caveat**: Linux `--unshare-net` is all-or-nothing. When `net` is `allow` with non-empty `allow_hosts`, `web_fetch` enforces `allow_hosts` strictly, while `shell` should either stay `--unshare-net` or be gated behind an explicit `ask`/warning noting that shell cannot enforce per-host filtering without a proxy. Default recommendation: keep `--unshare-net` for `shell` unless `net` has `allow_hosts: []` (unrestricted public net) or a future egress proxy is configured.
- **Fail closed**: if `exec.LookPath("bwrap")` fails or `bwrap` exits with sandbox setup error, return `SANDBOX_UNAVAILABLE`. Never fall back to plain `bash -c`.

---

## 6. Unified `host_tools` Contract in `agents/run`

### 6.1 Additive Request Extensions

Extend `pluginAgentRequest` in [ffi_plugin_agents.go](../../packages/core/src/Cathedral/Core/ffi_plugin_agents.go) (all new fields optional; omitting them preserves exact current behavior):

```json
{
  "provider": "opencode-acp",
  "model": "opencode-go/deepseek-v4.1-flash",
  "scope_id": "scp_...",
  "host_tools": ["read", "glob", "grep", "shell", "web_fetch", "subagent_spawn", "subagent_wait", "subagent_status", "subagent_cancel"],
  "mcp_servers": ["web-search"],
  "approval_mode": "deny_ask",
  "tools": [
    { "name": "remember", "description": "...", "input_schema": { "type": "object" } }
  ],
  "session": {
    "mode": "persistent",
    "scope_key": "bot_123",
    "expected_session_id": "ags_...",
    "expected_revision": 3,
    "expected_grants_version": 2
  },
  "isolation": {
    "strict": false,
    "agent_tools": "deny",
    "provider_persistence": "allow"
  }
}
```

Validation rules:
1. If `host_tools` or `mcp_servers` is non-empty, `scope_id` is **required**, must exist, belong to `p.cfg.PluginID`, and not be revoked (`SCOPE_NOT_FOUND` / `SCOPE_REVOKED`).
2. Every name in `host_tools` must exist in the host's scoped catalog and be allowed by the intersection of enabled built-ins, manifest capabilities, policy profile, and scope grants (unknown name → `INVALID_AGENT_REQUEST`; ungranted → `GRANT_DENIED` or filtered out — recommended: fail fast with `GRANT_DENIED` if explicitly requested, so plugins surface clear errors instead of silent disappearance).
3. If any name appears in both `tools` and `host_tools` → `TOOL_NAME_CONFLICT`.
4. `isolation.agent_tools` remains `"deny"` (external ACP binaries' own tools stay disabled).
5. `approval_mode` defaults to `"deny_ask"`. `"ask"` is permitted only for foreground interactive runs (rejected for background/cron/subagent contexts).

### 6.2 `agents/capabilities` Additions

```json
{
  "backend": "acp",
  "session_modes": ["ephemeral", "persistent"],
  "plugin_tools": true,
  "strict_isolation": false,
  "stream_modes": ["pull"],
  "scoped_host_tools": true,
  "strict_shell_sandbox": true,
  "approvals": true
}
```

`strict_shell_sandbox` is `true` only when `bwrap` is installed and usable on the host.

### 6.3 Persistent ACP Session Invalidation

`pluginAgentSession` records:
- `scopeID`
- `grantsVersion`
- `hostTools` allowlist
- `mcpServers` allowlist
- `bridge.tools` (plugin callback tools)

On `input.mode == "delta"`, `sameTools(in)` checks **all five**. Any mismatch (or `expected_grants_version != scope.grants_version`) returns `SESSION_STALE` so the caller rotates to a fresh session with the updated tool schema and permissions.

### 6.4 Unified Dispatch in `pluginAgentBridge` & Native Loop

```text
tool call (name, args)
  ├── name ∈ in.Tools       ──► emit tool_call_started → wait agents/tool_result (plugin callback)
  │                             (never falls through to host tools)
  ├── name ∈ in.HostTools   ──► executeScopedHostTool(ctx, scope, run, name, args)
  │                             (re-checks revocation, grants, policy, containment; never sent to plugin)
  ├── name ∈ resolved MCP   ──► call approved MCP server (only servers/tools in scope.mcp ∩ in.mcp_servers)
  └── anything else         ──► deny (-32001 / TOOL_NOT_ALLOWED)
```

For ACP `session/request_permission` (`pluginACPRequest`):
- Allow **only** when the requested tool resolves unambiguously to an MCP tool issued by our scoped bridge (`in.Tools ∪ in.HostTools ∪ resolved MCP`).
- Deny every built-in tool of the external ACP binary (preserving the existing empty-after-deny recovery prompt).

Note: `pluginACPRequest.permitsPermissionRequest` currently uses substring matching (`strings.Contains`). Tighten this to exact tool-name match against known bridge prefixes (`cathedral_<name>`, `cathedral:<name>`, exact `<name>`) so a built-in tool whose name contains a short plugin tool name cannot be accidentally permitted.

---

## 7. Complete Tool-by-Tool Security Matrix

| Tool / RPC | Effect | Manifest cap | Scope grant | Built-in plugin | Runtime / hard constraint |
| --- | --- | --- | --- | --- | --- |
| `read`, `glob`, `grep` | `fs_read` | `fs_read` | `private_fs(ro\|rw)` or `project_fs(ro\|rw)` | `cathedral-core-tools` | `resolveScopedPath` + symlink containment; denies Cathedral secrets & other scopes |
| `write`, `edit` | `fs_write` | `fs_write` | `private_fs(rw)` or `project_fs(rw)` | `cathedral-core-tools` | Same + `rw` check on matched root |
| `shell` | `shell` | `shell` | `shell(private_only\|scoped)` | `cathedral-core-tools` | Runtime-only `bwrap`, `--unshare-net` unless `net: allow`, scrubbed env, fail closed |
| `web_fetch` | `net` | `net` | `net(allow)` + `allow_hosts` / `allow_private_net` | `cathedral-core-tools` | SSRF block ON by default (opt-out per grant via `allow_private_net: true`), 32 KiB cap |
| Approved MCP tools (incl. web search) | `mcp` | `mcp` | `mcp(allow)` on `<server_id>` + `tools` | `cathedral-mcp` | Deferred `tool_search`/`tool_call` filtered by same grant |
| `use_skill` | `fs_read` | `fs_read` | `skills(allow)` on `<name>` \| `*` | `cathedral-skills` | Skill catalog injected in prompt filtered to granted skills |
| `read_session` | `fs_read` | `sessions_read` | `sessions(read: true)` | *(core)* | Excludes other plugins' private scopes |
| `sessions/list\|get\|messages` | `fs_read` | `sessions_read` | `sessions(read: true)` | *(core)* | Caller's own project/private sessions; cross-project requires explicit grant |
| `sessions/create\|send` | `sessions_write` | `sessions_write` | `sessions(create/send: true)` | *(core)* | Exposes start-or-queue path for owned sessions; never bypasses target policy |
| `subagent_spawn` / `subagents/spawn` | `subagent` | `subagent` | `subagent(allow)` on `<role>` \| `*` | `cathedral-subagents` | Depth cap `1`, `ask → deny`, child inherits narrowed `scope_id` grants |
| `subagent_wait\|status\|cancel` | `subagent` | `subagent` | `subagent(allow)` | `cathedral-subagents` | Owner `scope_id` check on `task_id` |
| `crons/*` (extended) | `cron` | `cron` | `cron(allow)` | *(core)* | One-shot + recurring, pause/resume/update, catch-up = 1 latest missed occurrence, re-check revocation at fire time |
| `jobs/*` (extended) | *(none)* | *(enabled plugin)* | Optional `scope_id` | *(core)* | SQLite-persisted (`plugin_jobs`), owner-checked |
| Attachments / Files | `fs_read` / `fs_write` | `fs_read` / `fs_write` | `private_fs` | *(plugin / deferred bridge)* | Plugins keep files inside `scope.private_root`; Core bridge for shared session attachments is deferred (presenting an attachment ID alone never grants access) |
| Inter-entity messaging | *(plugin)* | *(plugin)* | *(none)* | *(plugin)* | Host enforces recipient's own `scope_id` grants; sender cannot elevate recipient |

---

## 8. Policy, Approvals, Audit & Errors

### 8.1 `enforceScopedPolicy`

Extend `enforcePolicy` in [ffi_daemon.go](../../packages/core/src/Cathedral/Core/ffi_daemon.go) with a `pluginScopeRuntime` context value carrying `{ PluginID, ScopeID, ApprovalMode, GrantsVersion }`:

1. Verify scope is active (`revoked_at IS NULL`) and `grants_version` matches.
2. Check enabled built-in plugin.
3. Check manifest capability.
4. Check matching `plugin_scope_grants` row (and target/mode constraints).
5. Evaluate `activePolicyProfile()` for `effect`.
6. If `subagentRuntimeOf(ctx) != nil`: apply role overrides, force `subagent → deny`, force `ask → deny`.
7. If `cronRuntimeOf(ctx) != nil`: apply role/cron overrides, force `ask → deny` unless explicitly `workspace_auto` and within granted scope.
8. If `rule == "ask"`:
   - If `ApprovalMode != "ask"` (default, background, cron, subagent): return `APPROVAL_REQUIRED` / `denied`.
   - If `ApprovalMode == "ask"`: create `pendingApproval` tagged with `plugin_id`, `scope_id`, `scope_label` and wait on existing `awaitApproval`.
9. Log every decision (`allow`, `deny`, `approved`, `rejected`) to the tool audit log with `plugin_id`, `scope_id`, `run_id`, `tool`, `effect`, `detail`, `reason`.

### 8.2 Stable Error Codes

| Code | Meaning |
| --- | --- |
| `SCOPE_NOT_FOUND` | Unknown `scope_id` or belongs to another plugin |
| `SCOPE_REVOKED` | Scope has been revoked |
| `GRANT_DENIED` | Requested tool, path, host, server, skill, session, or role is not granted |
| `GRANT_REVOKED` | Previously granted permission was revoked before/during execution |
| `SANDBOX_UNAVAILABLE` | `bwrap` missing or failed setup; execution refused (fail closed) |
| `PATH_ESCAPES_SCOPE` | Traversal, symlink escape, or forbidden Cathedral internal path |
| `SSRF_BLOCKED` | `web_fetch` target resolves to loopback, link-local, RFC1918, or metadata IP while `allow_private_net` is `false` |
| `TOOL_NAME_CONFLICT` | Same tool name present in both `tools` and `host_tools` |
| `TOOL_NOT_ALLOWED` | Model invoked a tool not in the active run allowlist |
| `APPROVAL_REQUIRED` | Effective policy is `ask` in a non-interactive / `deny_ask` run |
| `SESSION_STALE` | Persistent ACP session differs in `scope_id`, `grants_version`, `host_tools`, `mcp_servers`, or `tools` |
| `SUBAGENT_DEPTH_EXCEEDED` | Subagent attempted to spawn another subagent |

---

## 9. Durable Jobs & Extended Crons (Contract Summary)

To support autonomous scoped work cleanly under the same security boundary:

1. **Durable `plugin_jobs` table**: persist `id`, `plugin_id`, `scope_id`, `title`, `detail`, `status`, `progress`, `error`, `created_at`, `updated_at`, `finished_at` in SQLite so Activity survives daemon restarts.
2. **Extended `crons` schema**: add `owner_plugin_id`, `scope_id`, `kind` (`cron` | `once`), `run_at` (UTC RFC3339 for one-shot), `paused`, `last_claimed_occurrence`, `delivery_target` (opaque plugin correlation ID).
   - Add RPCs: `crons/update`, `crons/pause`, `crons/resume`, `crons/runs`, `crons/cancel_run`.
   - Restart catch-up: for each enabled, unpaused, non-revoked schedule, claim **at most one** latest missed occurrence keyed uniquely by `(cron_id, occurrence_key)`.
   - Completion delivery: emit scoped event (`plugin:<id>:cron_completed` / durable delivery row) instead of impersonating a user message.

---

## 10. Phased Implementation Plan

| Phase | Scope | Exit criteria |
| --- | --- | --- |
| **1. Scopes & Path Resolver** | `plugin_scopes` & `plugin_scope_grants` schema, `"scopes"` cap in `Plugins.fl`, `scopes/*` RPCs, Settings HTTP endpoints, `resolveScopedPath` | Unit tests: cross-plugin denial, cross-scope denial, symlink escape, self-grant denial, `grants_version` bump |
| **2. Strict Scoped Shell & `host_tools`** | `execScopedShell`, `executeScopedHostTool`, `pluginScopeRuntime` in `enforcePolicy`, `agents/run` additive fields, `acpMcpSession` scoping, exact `permitsPermissionRequest`, approval metadata, audit | Unit + integration tests: no `--ro-bind / /`, fail-closed without `bwrap`, `--unshare-net`, `TOOL_NAME_CONFLICT`, `SESSION_STALE` on grant change, prompt injection denied at host boundary, SSRF block |
| **3. Subagents & Sessions Under Scopes** | Child subagent inherits narrowed `pluginScopeRuntime`, depth cap `1`, `sessions/*` scoping + private-session hiding | Tests: RO parent → RO subagent, cross-scope `task_id` cancel denied, private sessions invisible in ordinary project lists |
| **4. Durable Jobs & Extended Crons** | `plugin_jobs` SQLite table, cron one-shot / pause / resume / update / catch-up / revocation at fire time / completion delivery | Restart test with 3 missed daily fires → 1 catch-up; paused/revoked schedule fires 0 times |
| **5. Deferred: Attachments Bridge & Optional ACP Binary Sandbox** | Scope-owned bridge for shared Cathedral session attachments (until then, plugin files live inside `scope.private_root`); evaluate wrapping external ACP binaries themselves in `bwrap` | Cross-scope attachment ID rejected |

### Key Integration Tests (Minimum Bar)

1. Two scopes `A` and `B` of the same plugin: `A` cannot read/write `B`'s files, attachments, sessions, subagent tasks, or crons via built-in tools, symlinks, or `shell`.
2. Scope with `project_fs(ro)` can `read`/`glob`/`grep` that project, cannot `write`/`edit`, cannot access a second ungranted project, and cannot write via `shell`.
3. Revoking a grant while a persistent ACP session is alive causes immediate `SESSION_STALE` on the next `delta` and denies any in-flight tool call.
4. `shell` fails closed with `SANDBOX_UNAVAILABLE` when `bwrap` is absent; when present, `~/.cathedral` and ungranted host paths do not exist inside the mount namespace.
5. `subagent_spawn` from a scoped run keeps the child confined to the same scope grants (never widens to daemon workspace).
6. Disabling the owning plugin or `cathedral-core-tools` / `cathedral-subagents` / `cathedral-mcp` / `cathedral-skills` immediately stops corresponding tool execution even for previously issued MCP tokens.
7. Ordinary Cathedral project sessions retain their existing tool list, prompts, and policy behavior unchanged.

---

## 11. Resolved Decisions

1. **Manifest capability for scopes**: **Dedicated `"scopes"` capability** in `Plugins.fl` (shown explicitly in Settings → Plugins consent modal).
2. **`project_fs` granularity**: **Whole-project `ro`/`rw`** in Phase 1; `subpaths` restriction deferred.
3. **External ACP binary OS sandbox**: **Deferred to Phase 5**; Phases 1–4 rely on `isolation.agent_tools = "deny"` and route all granted tools through Cathedral's host dispatcher.
4. **SSRF block on `web_fetch`**: **On by default**, with explicit per-grant opt-out (`config_json.allow_private_net: true`) for local dev servers.

5. **Layering & reuse**: Core enforces only the security boundary (`scopes`, `resolveScopedPath`, `execScopedShell`, `enforcePolicy`, scoped dispatch, durable `plugin_jobs`, and `subagents`/`crons`/`sessions` isolation); built-in tools are reused directly from `cathedral-core-tools` / `cathedral-subagents` / `cathedral-mcp` / `cathedral-skills` without duplication.
6. **Attachments bridge**: **Deferred** to Phase 5; plugins store their own files/uploads inside `scope.private_root`.
7. **Durable `plugin_jobs`**: **Kept** in Core SQLite (Phase 4) alongside extended `crons`.

*Status: Phases 1–4 and UI implemented; Phase 5 (attachments bridge, optional ACP binary sandbox) and scoped `mcp_servers` forwarding remain deferred.*
