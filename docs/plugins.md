# Building Plugins for Cathedral

Cathedral plugins extend the UI (native ESM in the browser), the core daemon (`stdio-jsonrpc` 2.0 or `wasm` via `wazero`), or both.

For a high-level overview of all extensibility layers (`AGENTS.md`, skills, prompt templates, roles, hooks, and plugins), see [extensibility.md](extensibility.md).

---

## 1. Discovery, Precedence, and Enablement

External plugins are directories containing a `plugin.json` manifest, scanned in first-id-wins order:

1. `~/.cathedral/plugins/<dir>/` (`global`)
2. `<workspace>/.cathedral/plugins/<dir>/` (`project`)
3. Built-in manifests (`builtin`)

- **Global beats project** with the same `id`: a repository cannot shadow your global plugin.
- **External plugins are disabled by default** until you turn them on in **Settings → Plugins**.
- **Consent modal**: enabling an external plugin (or any plugin requesting sensitive capabilities) opens a consent dialog listing every declared capability with its risk level and any `requires` dependencies.
- **Dependency graph**: if plugin `B` declares `requires: ["A"]`, `B` is effectively enabled only while `A` is enabled; disabling `A` cascades to `B`.

---

## 2. Manifest (`plugin.json`)

```json
{
  "id": "my-bot",
  "name": "My Bot",
  "version": "0.1.0",
  "description": "Persona bot with persistent memory",
  "api_version": 1,
  "capabilities": ["ui_slot", "llm", "sessions_read"],
  "requires": ["cathedral-git"],
  "contributes": {
    "prompts_dir": "./prompts",
    "settings": [
      {
        "key": "api_key",
        "label": "External Key",
        "type": "secret",
        "required": false,
        "description": "Stored encrypted in plugin KV"
      },
      {
        "key": "mode",
        "label": "Mode",
        "type": "select",
        "options": ["fast", "deep"],
        "default": "fast"
      }
    ],
    "ui": {
      "entry": "./ui/entry.js",
      "styles": ["./ui/style.css"]
    },
    "core": {
      "transport": "stdio-jsonrpc",
      "command": ["./bin/my-bot"],
      "timeout_ms": 15000,
      "ports": [
        { "port": "context_builder", "mode": "wrap", "priority": 10 },
        { "port": "tools", "mode": "wrap", "priority": 10 }
      ]
    }
  }
}
```

### Rules
- `id`: `[a-z0-9_-]{1,80}`.
- All asset paths (`prompts_dir`, `ui.entry`, `ui.styles`, `core.module`, relative `core.command`) must be relative, use `/`, and stay inside the plugin directory (symlinks escaping the plugin root are rejected).
- `api_version`: `1`.

### Known `capabilities`

Unknown capabilities fail manifest validation and keep the plugin disabled.

| Capability | Purpose |
| --- | --- |
| `ui_slot` | UI plugin contributions |
| `fs_read` | `fs_read` tool effect; read-only workspace mount in `bwrap` / WASI (`/workspace`) |
| `fs_write` | `fs_write` tool effect; read-write workspace mount in `bwrap` / WASI (`/workspace`) |
| `shell` | `shell` tool effect |
| `net` | `net` tool effect; disables `--unshare-net` in `bwrap` |
| `mcp` | `mcp` tool effect |
| `subagent` | `subagent` tool effect; `subagents/spawn`, `subagents/cancel`, `subagents/wait` callbacks |
| `core_override` | Required for `mode: "override"` on core ports (`priority > 0` to beat built-ins at `0`) |
| `llm` | `llm/complete` host callback |
| `agent_run` | Asynchronous model runs, plugin tools and scoped agent sessions. May incur charges and retain provider history. |
| `agent_observe` | Receive project agent lifecycle metadata. Replies are ignored. |
| `agent_control` | Observe runs, block turns and tools, and send system instructions. |
| `sessions_read` | `sessions/list`, `sessions/get`, `sessions/messages` host callbacks |
| `sessions_write` | `sessions/create`, `sessions/send` host callbacks |
| `cron` | `crons/list`, `crons/create`, `crons/update`, `crons/pause`, `crons/resume`, `crons/delete`, `crons/trigger`, `crons/runs`, `crons/cancel_run` host callbacks |
| `ui_ask` | `ui/ask` interactive user prompt callback |
| `scopes` | `scopes/create`, `scopes/list`, `scopes/get`, `scopes/request_grant`, `scopes/revoke_grant`, `scopes/revoke` isolated scope callbacks |

---

### Agent callbacks (experimental)

The stdio and WASM transports support the same pull protocol. The host scopes run IDs and session keys to the project and plugin. Declare `agent_run` explicitly. Existing `llm/complete` calls still require `llm`.

1. Call `agents/capabilities` with `provider` and `model` for the adapter's session and streaming modes. Model availability is checked at execution time.
2. Start a turn with `agents/run`. For example, on a fake daemon use

```json
{"provider":"fake","model":"fake-default","input":{"mode":"snapshot","messages":[{"role":"user","content":"Hello"}]},"stream":{"mode":"pull"}}
```

3. Save the returned `run_id` and return control to the host. Call `agents/poll` with `run_id` and `after_seq` (initially 0). Polling is nonblocking. Advance to `last_seq`, drain `has_more`, then wait briefly before polling again. Events include `text_delta.text`, `usage`, ACP `context`, and exactly one terminal event (`run_completed.content`, `run_failed.code` or `run_cancelled`). Completed runs expire after five minutes. Call `agents/cancel` with `run_id` to stop.
4. Optional `tools` entries contain `name`, `description` and `input_schema`. Handle `tool_call_started` in the plugin, validate arguments and authorize each operation. Send `agents/tool_result` with `run_id`, `call_id`, `ok` and string `content`. Tool names grant no built-in access. Set `limits.timeout_ms`, `limits.tool_timeout_ms` and `limits.max_steps` to bound the turn. The step limit counts native generations or forwarded ACP tool calls.

Native runs use snapshots. Registered ACP adapters (built-in or plugin-provided) launch external processes with local account access and a dedicated temporary working directory (plus deny-all config for `opencode-acp`). They may store history and are not an OS sandbox. The host rejects strict ACP requests. Explicitly supply `"isolation":{"strict":false,"provider_persistence":"allow","agent_tools":"deny"}` for ACP adapters. Plugin tools and `host_tools` require MCP enabled. ACP receives input instructions as prompt text.

To expose Cathedral built-in tools (`read`, `write`, `edit`, `glob`, `grep`, `shell`, `web_fetch`, `use_skill`, `list_sessions`, `read_session`, `subagent_*`) safely inside `agents/run`, pass a host-issued `scope_id` (from `scopes/create`), an explicit `host_tools` allowlist, and optional `approval_mode` (`"deny_ask"` default or `"ask"`). Every tool call is checked against enabled built-ins, manifest capabilities, the global policy profile, active scope grants, and `host_tools`. Changing grants invalidates cached persistent ACP sessions with `SESSION_STALE`.

For persistent ACP runs pass `"session":{"mode":"persistent","scope_key":"example"}` on a snapshot. After completion, send only new messages with `input.mode="delta"`, the same tools and scope, and `session.expected_session_id` and `session.expected_revision` from the last successful event's `agent_session_id` and `revision`. Never replay an unacknowledged turn blindly. On expiration, changes to instructions, tools or scope grants, or approaching the context limit, send a fresh snapshot with `session.rotate=true`. The plugin owns the history and rotation policy. Idle TTL defaults to 30 minutes. Use `agents/session/status`, `agents/session/close` or `agents/session/rotate` with `scope_key`. Rotation closes the idle session and requires a new snapshot.

## 3. Declarative Settings (`contributes.settings`)

Declare typed fields in `contributes.settings` to get an auto-generated form in **Settings → Plugins** without writing Vue code:

- **Keys**: `[a-zA-Z0-9_.-]{1,64}`, unique per plugin.
- **Types** (`type` or `setting_type`): `"string"`, `"secret"`, `"number"`, `"boolean"`, `"select"` (requires non-empty `options`).
- **Storage**: persisted in per-plugin KV under `settings:<key>` via `GET/PUT /api/plugins/:id/settings` (and project-scoped `/api/projects/:project_id/plugins/:id/settings`).
- **Secrets**: sealed via `SecretBox` at rest, masked on `GET` (`value: ""`, `has_value: true`), and preserved on `PUT` when an empty string is submitted.

---

## 4. UI Plugins (`contributes.ui`)

Your `entry` ESM module exports `activate(api)` and optional `deactivate()`. Every `register*` method returns a `Disposer` automatically cleaned up on deactivation or project switch.

External ESM plugins cannot `import` from `'vue'` directly (there is no runtime import map); use `api.vue` (`h`, `defineComponent`, `ref`, `shallowRef`, `computed`, `watch`, `onMounted`, `onUnmounted`, `markRaw`, `nextTick`) and `api.components` (`CatBadge`, `CatButton`, `CatCallout`, `CatCard`, `CatEmptyState`, `CatIcon`, `CatInput`, `CatKbd`, `CatModal`, `CatSelect`, `CatSkeleton`, `CatSwitch`, `CatTabs`, `CatTextarea`).

### `CathedralUiApi` Surface
- **Localization** — During activation, call `api.i18n.register({ en: { save: "Save" }, ru: { save: "Сохранить" } })`. Each activation has its own catalog. Calling `register` again replaces it. Read `api.i18n.t("save")` inside a render function or computed value to follow language changes. Unknown keys return the key. The read-only ref `api.i18n.locale` exposes the active language.
- **Identity & communication**: `pluginId`, `projectId`, `pluginsVersion`, `callBackend(path, init?)` (routes to `/api/plugins/<id>/*` or project-scoped), `onEvent(event, handler)` (subscribes to `plugin:<id>:<event>` WS frames).
- **Registrations**:
  - `registerActivityItem`, `registerSidebarPanel`, `registerTabType`, `registerTopbarWidget`, `registerSettingsSection`
  - `registerToolRenderer`, `registerMessageRenderer`
  - `registerComposerAction`, `registerSlashCommand`
  - `registerKeybinding`, `registerSlotItem(slotId, item)`
  - `overrideComponent(id, component, { priority? })` for `cathedral:shell`, `builtin:topbar`, `builtin:activity-bar`, `builtin:sidebar`, `builtin:split-pane`, `builtin:chat-pane`, `builtin:composer`, `builtin:message-item`, `builtin:diff-view`
- **Action helpers**:
  - `composer.getDraft(sessionId?)`, `composer.setDraft(text, sessionId?)`, `composer.send(text?, sessionId?)`
  - `sessions.list()`, `sessions.activeId()`, `sessions.open(sessionId)`, `sessions.create({ title? })`
  - `tabs.open(kind, { id?, title?, props? })`, `tabs.close(tabId)`
  - `notify({ title, body?, tone? })`
- **Store**: `workspace` (live `WorkspaceContext`).

---

## 5. Core Transports & Sandboxes

### Option A: `stdio-jsonrpc`
```json
"core": {
  "transport": "stdio-jsonrpc",
  "command": ["./bin/plugin"],
  "timeout_ms": 15000,
  "ports": [...]
}
```
- Speaks newline-delimited JSON-RPC 2.0 on stdin/stdout (4 MiB line limit).
- Runs in a `bwrap` sandbox (disable with `CATHEDRAL_PLUGIN_BWRAP=0`): `--unshare-pid`, `--unshare-net` unless `net` capability, workspace mounted `--bind` (`fs_write`) or `--ro-bind` (`fs_read`), plugin root `--ro-bind`.
- **Writable `data_dir`**: `~/.cathedral/plugin-data/<id>` (`0700`) is mounted writable and exported as `CATHEDRAL_PLUGIN_DATA_DIR` (alongside `CATHEDRAL_PLUGIN_ID`, `CATHEDRAL_PLUGIN_ROOT`, `CATHEDRAL_PROJECT_ID`, `CATHEDRAL_WORKSPACE`).

### Option B: `wasm` (`wazero`)
```json
"core": {
  "transport": "wasm",
  "module": "./plugin.wasm",
  "stateful": false,
  "timeout_ms": 15000,
  "ports": [...]
}
```
- Runs in an in-process `wazero` interpreter with context-deadline cancellation (`timeout_ms`) and a hard **64 MiB** (`1024` pages) memory ceiling per instance.
- **Instance lifecycle**:
  - **`stateful: false` (default)**: fresh instance per `cathedral_call` from the cached compiled module, closed immediately after the call — zero retained RAM or memory leaks between calls.
  - **`stateful: true`**: keeps a warm instance between calls, bounded by optional `cathedral_free(ptr, len)`, automatic recycle when linear memory exceeds **16 MiB**, and a **60s idle TTL** that closes idle instances while keeping the compiled module cached.
- **WASI (`wasi_snapshot_preview1`)**:
  - Writable `data_dir` is preopened at `data` (`CATHEDRAL_PLUGIN_DATA_DIR=/data`; use relative paths like `"probe.txt"` on the preopened fd).
  - Workspace is preopened at `workspace` only when `fs_write` (rw) or `fs_read` (ro) is declared.
- **Guest ABI**:
  - Exports: `memory`, `cathedral_alloc(size: i32) -> ptr: i32`, `cathedral_call(method_ptr: i32, method_len: i32, params_ptr: i32, params_len: i32) -> packed_ptr_len: i64` (`(ptr << 32) | len` pointing to JSON `{"result": ...}` or `{"error": {"code": ..., "message": ...}}`), and optional `cathedral_free(ptr: i32, len: i32)`.
  - Host import: module `"cathedral"`, function `host_call(method_ptr, method_len, params_ptr, params_len) -> packed_ptr_len: i64` — routes to the exact same host callbacks as `stdio-jsonrpc`.

---

## 6. Core Ports

| Port | Mode | Methods | Notes |
| --- | --- | --- | --- |
| `tools` | `wrap` / `override` | `tools/list`, `tools/call` | Effects gated by `capabilities`; `tool_name` overrides a single tool |
| `policy` | `wrap` / `override` | `policy/decide` | Can only tighten verdicts; errors/timeouts fail closed (`deny`) |
| `context_builder` | `wrap` / `override` | `context/build` | Returns `{system_prompt?, extra_blocks?}`; base prompt cannot be stripped |
| `compactor` | `override` only | `compactor/compact` | `{messages, ...}` → `{summary, covered_until_id}` |
| `agent_loop` | `override` only | `agent_loop/run` | Replaces the turn loop |
| `lifecycle` | `wrap` only | `lifecycle/event` | Fail-open observational chain; events include `turn/before`, `turn/after`, `tool/before`, `tool/after`, `session/before_compact`, `session/created`, `session/deleted`, `project/switched`, `file/changed` |
| `llm_provider` | `wrap` only (requires `net`) | `llm_provider/list`, optional `llm_provider/usage`, `llm_provider/models`, `llm_provider/complete` | Registers native LLM providers (`openai_compat` endpoints with optional custom headers/static models, or custom `rpc` providers supporting streaming, tool calls, compaction, and `llm/complete`). IDs must not collide with built-ins or end with `-acp`. |
| `acp_provider` | `wrap` only (requires `shell`) | `acp_provider/list`, optional `acp_provider/usage` | Registers ACP CLI providers (`command`, `args`, `env`, `scrub_env`, `skip_authenticate`, `auth_hint`, `install_hint`, `client_capabilities`). IDs must end with `-acp` and not collide with built-ins. |

Provider ports are global. Install them in `~/.cathedral/plugins`. Project manifests declaring either port are rejected. The daemon discovers providers at startup, after relevant settings or enablement changes, and on explicit model refresh. Reading `/api/providers` uses the last published catalog. A failed list call is logged and contributes no entries for that refresh.

The five default providers are enabled built-in plugins named `cathedral-provider-<id>`. Disable them individually in Settings → Plugins. Their IDs remain reserved while disabled to protect saved sessions, credentials and launch overrides. The sandbox provider `fake` is independent. Only trusted built-ins can reference host credential settings or select native ACP dialects.

Both list methods return `{"providers":[...]}`. Each entry needs a unique `id`. Built-in names and `antigravity-acp` are reserved. For an OpenAI-compatible endpoint provide `base_url`, optional `api_key`, `headers` and `models`. Set `configured: true` explicitly for keyless servers. For `transport: "rpc"`, supply inline models or answer `llm_provider/models` with `{"models":[{"id":"demo"}]}`.

To publish quota windows, add `"usage": true` to a provider in the list. The host calls the winning global plugin via `llm_provider/usage` (configured LLMs) or `acp_provider/usage` with `{"provider":"demo","refresh":false}`. A daily quota response might look like this.

```json
{"windows":[{"id":"daily","label":"Daily","remaining_percent":72.5,"period_seconds":86400,"resets_at":1800000000}]}
```

Each window needs a unique nonempty ID and a remaining percentage from 0 to 100. Optional fields include `label`, `short_label`, `limited`, `period_seconds` and `resets_at` (Unix seconds). The host reads up to 32 windows, derives used percentages and supplies provider identity and check time. Return an empty list and a safe `message` when unavailable. Errors affect only that provider. The endpoint caches reports for 60 seconds. Manual refresh passes `refresh: true`. Settings → Providers controls visibility and the primary window in the top bar locally. Hiding a chip does not stop polling.

An RPC completion receives `provider`, `model`, `thinking`, `system_prompt`, OpenAI-style `messages`, `with_tools` and optional `tools`. Return `content`, optional `thinking`, `tool_calls` (each with `id`, `name`, JSON string `arguments`) and optional `input_tokens`, `output_tokens`, `cache_read_tokens`. For streaming, send ordered notifications before the final response, using the completion's JSON-RPC id.

```json
{"jsonrpc":"2.0","method":"llm_provider/delta","params":{"request_id":42,"content":"Hello"}}
```

WASM guests call `llm_provider/delta` via `host_call` without `request_id`. Each delta may contain `thinking` and/or `content`. The host concatenates each streamed field and ignores its final copy. Return any unstreamed fields and usage in the final result.

ACP catalog refresh can launch the declared command automatically. Use a bare executable name or a contained `./path`. Enabled global ACP plugins launch their CLI on the host (like built-in ACP providers), inheriting the host environment plus declared `env` values with `scrub_env` applied, so existing local CLI tokens and configs work out of the box.

Core plugins also serve HTTP via `http/handle` (`{method, path, query_pairs, body}` → `{status, content_type, body}`), reached from the UI via `api.callBackend(...)`.

---

## 7. Host Callbacks (Plugin → Cathedral)

Both `stdio-jsonrpc` and `wasm` plugins can call these host methods:

- **Per-plugin KV**: `kv/get`, `kv/set`, `kv/delete`, `kv/list` (secret-looking keys encrypted at rest).
- **WebSocket push**: `ws/emit` `{event, data}` → broadcasts `plugin:<id>:<event>` to the UI.
- **Inter-plugin calls**: `service/call` `{target, method, params}` (requires `target` in `requires` and enabled; e.g. `cathedral-git` `status`/`branches`/`diff`, `cathedral-subagents` `list`/`status`).
- **LLM completion** (`llm` capability): `llm/complete` `{provider?, model?, thinking?, system_prompt?, messages, timeout_ms?}` → `{content, thinking, provider, model, input_tokens, output_tokens}`. Uses native providers only (no ACP, no key/baseURL overrides, base prompt preserved, timeout clamped 1–120s).
- **Isolated scopes** (`scopes` capability): `scopes/create`, `scopes/list`, `scopes/get`, `scopes/request_grant`, `scopes/revoke_grant`, `scopes/revoke`. Creates host-owned containers with a private data root (`private:/`, `rw` by default); additional grants (`project_fs`, `shell`, `net`, `skills`, `sessions`, `subagent`, `cron`) require user approval via `scopes/request_grant` or Settings → Plugins.
- **Sessions** (`sessions_read` / `sessions_write`): `sessions/list`, `sessions/get`, `sessions/messages`, `sessions/create`, `sessions/send`. Scoped to the plugin's active project/workspace or an owned `scope_id` (private scoped sessions are hidden from ordinary project listings); `sessions/send` validates the model and enqueues into the session turn queue.
- **Subagents** (`subagent` capability + `cathedral-subagents` enabled): `subagents/spawn`, `subagents/cancel`, `subagents/wait`. Routed through `Policy` (`allow`/`ask`/`deny`), enforces `depth = 1`, and inherits narrowed `scope_id` permissions when spawned under a scope.
- **Crons** (`cron` capability): `crons/list`, `crons/create`, `crons/update`, `crons/pause`, `crons/resume`, `crons/delete`, `crons/trigger`, `crons/runs`, `crons/cancel_run`. Supports recurring (`cron`) and one-shot (`once` + `run_at`) schedules, single restart catch-up, live scope/grant revocation checks, and `plugin:<id>:cron_completed` delivery.
- **Background jobs** (no extra capability): `jobs/start`, `jobs/update`, `jobs/finish`, `jobs/list`, `jobs/cancel`. Persisted in SQLite (`plugin_jobs`, optionally tagged with `scope_id`) and shown in the UI Jobs panel without hitting `timeout_ms`.
- **Interactive prompt** (`ui_ask` capability): `ui/ask` `{title, message?, kind: "confirm"|"text"|"select", options?, default_value?, timeout_ms?}` → `{answered, cancelled, value}`.

### Lifecycle for plugin agents

Enable a plugin with a lifecycle wrap binding and either `agent_observe` or
`agent_control`. Both apply to `agents/run` in the owning project. They do
not grant access to another plugin's poll, cancel, session or queue APIs.
The built-in cathedral-hooks runs configured rules when enabled. Ordinary
chat lifecycle subscriptions keep their existing behavior.

A caller can pass an optional `agent_id` (up to 128 bytes) when
`agents/capabilities` advertises `agent_lifecycle`. The label comes from
the caller. Use the host's project and plugin IDs for authorization.

The `lifecycle/event` request uses the existing envelope. Parse its
`payload` JSON string to filter by `source === "plugin_agent"`,
`project_id`, `plugin_id`, `agent_id`, `run_id`, `backend`, `model` and
`provider`. The synthetic session ID is `plugin-run:<run_id>`. Requests
exclude messages, memory, original system instructions, attachments,
tool arguments, results and provider session cursors.

| event | hook_event | additional metadata |
| --- | --- | --- |
| turn/before | before_agent_start, then context | one event per phase |
| tool/before | tool_call | tool, call_id |
| tool/after | tool_result | tool, call_id, ok, blocked |
| tool_loop_detected | empty | period, rounds, final |
| turn/after | turn_end | status, cancelled |

An example controller for a specific bot follows.

```js
function onLifecycle({event, payload}) {
  const p = JSON.parse(payload)
  if (p.source !== "plugin_agent" || p.plugin_id !== "bots" ||
      p.agent_id !== "my-bot") return {}
  if (event === "tool/before" && p.tool === "shell")
    return {blocked: true, reason: "Shell disabled for this bot"}
  if (event === "tool_loop_detected")
    return {patch: {steer: "Summarize the evidence already gathered."}}
  return {}
}
```

A block on either start phase fails the run with `LIFECYCLE_BLOCKED`.
Blocking a tool returns a tool error to the model. A start-phase
`patch.system_prompt` adds instructions without replacing the original.
`patch.steer` uses system forceSend for the current run. At tool boundaries
the instruction travels with the tool response. At loop detection it goes
into the next native step or the MCP response. The combined instruction
limit is 8192 bytes per event. Turn end is informational.

Wraps run in priority order until a block. Each event has a ten-second
budget. A failed subscriber or missing verdict is fail-open. Mandatory
scope checks still apply. During a lifecycle RPC the receiving process
cannot start another agent run (`LIFECYCLE_RECURSION`). Native host and
plugin tools and Cathedral's ACP plugin bridge participate. Tools that
an ACP provider executes outside that bridge are invisible to these hooks.
