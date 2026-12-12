# Built-in Plugins Architecture Spec

## 1. Motivation & Design Principles

Cathedral already has a strong plugin foundation:
- **Core ports** (`context_builder`, `compactor`, `policy`, `tools`, `agent_loop`) with `wrap` / `override`, priority resolution, conflict detection, and capability/effect gates (`Plugins.fl`, `PluginPorts.fl`, `PluginSessionPorts.fl`, `PluginTools.fl`, `PluginPolicy.fl`).
- **Out-of-process runtime** (`stdio-jsonrpc` + `bwrap` sandbox in `ffi_plugin_rpc.go`).
- **UI extension host** (`PluginHost`, `CathedralUiApi`, `loader.ts`, plus the first built-in consumer `builtinPromptsPlugin.ts`).

The goal of this architecture is to extract Cathedral's rich feature set into **built-in plugins (enabled by default)** so that:
1. Any built-in feature can be **disabled** cleanly (both backend and UI disappear together).
2. External (`global` or `project`) plugins can **wrap**, **override**, or **build on top of** built-in features through stable contracts.
3. The plugin interface remains **transport-agnostic**: in-process (`builtin`), out-of-process (`stdio-jsonrpc`), and a future `wasm` runtime (e.g., `wazero` in Go) sit behind the same port and runtime contracts.

### Why lack of WASM is not an interface flaw
WASM is an execution transport, not an interface design. Because Cathedral's core ports communicate via typed schemas (JSON-RPC / Flick `service` seams) and never expose raw host memory or internal structs, adding `transport: "wasm"` later only requires a new runtime adapter in `PluginRuntime` / `ffi_plugin_*` — no changes to `PluginPorts`, `PluginTools`, `PluginPolicy`, or `PluginSessionPorts`.

---

## 2. Kernel vs. Built-in Plugins

### Stays in Core (Microkernel)
These subsystems are non-optional and own security invariants:
- Sessions, message tree, branches, checkpoints, queue, turn orchestration (`Sessions`, `SessionTurn`, `SessionBranches`, `SessionCheckpoints`, `SessionQueue`, `AgentLoop`, `AgentRun`).
- Providers, model catalog, router, ACP transport (`Providers`, `Models`, `Router`, `acp_*`).
- Base `Policy` floor and `Approvals` (plugins can only tighten policy, never weaken it).
- Projects, workspace FS, Settings, `Crons`, and the Plugin Host itself.

### Built-in Plugins (`source = "builtin"`, `enabled_by_default = true`)

> **ID format constraint:** `Storage.Plugins.valid_id` enforces `[a-z0-9_-]{1,80}`, and WS plugin frames use `:` as delimiter (`plugin:<id>:<event>` in `packages/ui/src/plugins/pluginHost.ts`). Therefore built-in IDs use the `cathedral-` prefix (hyphen, not colon).

| Plugin ID | Responsibility | Core Ports / Services | Depends On (`requires`) |
|---|---|---|---|
| `cathedral-core-tools` | `read`, `write`, `edit`, `glob`, `grep`, `shell`, `web_fetch` | `tools` (priority 0) | — |
| `cathedral-prompts` | Markdown prompt templates & `/name` slash commands | HTTP API, UI slash commands | — |
| `cathedral-skills` | `SKILL.md` discovery, catalog injection, `use_skill` tool | `context_builder` (`wrap`), `tools`, HTTP API, UI composer | — |
| `cathedral-btw` | Side-chat `/btw` | HTTP API, UI slash command + side drawer | — |
| `cathedral-hooks` | User-configured shell/script hooks | `lifecycle`, HTTP API, UI settings | — |
| `cathedral-git` | Git status, diff, staging, branches | HTTP API, `git` service, UI sidebar + `DiffReview` | — |
| `cathedral-worktree` | Per-session git worktrees | HTTP API, `lifecycle`, UI controls | `cathedral-git` |
| `cathedral-terminal` | Embedded PTY terminals & terminal config | HTTP API, WS PTY, UI `TerminalPane` + settings | — |
| `cathedral-subagents` | Roles & `subagent_*` tools | `tools`, HTTP API, `subagents` service, UI panels | — |
| `cathedral-mcp` | External MCP server bridge | `tools` (`wrap`), HTTP API, UI settings | — |
| `cathedral-widgets` | Interactive `ui` / `widget` renderers & repair | HTTP API, UI message renderers | — |

---

## 3. Contract, Discovery & Enablement

### 3.1 Contract (`packages/contract/src/Cathedral/Contract.fl`)
Extend `PluginInfo`:
- `source : String` — `"builtin" | "global" | "project"`
- `default_enabled : Bool` — `true` only for `source == "builtin"`, always `false` for external plugins
- `requires : List String` — declared plugin IDs this plugin depends on
- `dependents : List String` — computed list of currently discovered plugins that depend on this plugin (for UI cascade warnings)

Extend `PluginPortBinding.port` allowed values:
- Existing: `"compactor"`, `"context_builder"`, `"policy"`, `"tools"`, `"agent_loop"`
- New: `"lifecycle"` (supports `"wrap"` mode; multiple plugins subscribe in priority order)

### 3.2 Precedence & Resolution (`Plugins.fl`, `PluginPorts.fl`)
- **Discovery order (first-name-wins for same ID):** `global` > `project` > `builtin`.
  - Preserves the existing security invariant: an untrusted project repo cannot shadow a user's global plugin.
  - A `global` or `project` plugin with a custom ID can still override or wrap any `builtin` port via `priority > 0`.
- **Port priority:**
  - `builtin` bindings run at `priority = 0` with lowest `source_rank` (`project = 0`, `global = 1`, `builtin = 2` for port tie-breaking, while ID shadowing remains `global > project > builtin`).
  - External plugins with `priority > 0` cleanly override built-ins without removing them.
- **Tri-state enablement (`Storage/Plugins.fl`):**
  - `plugin_states` stores explicit user overrides (`plugin_id`, `enabled`).
  - Effective state: `Map.get id states |> Option.with_default manifest.default_enabled`.
  - Disabling a built-in writes `(id, false)` into `plugin_states`. Re-enabling writes `(id, true)`.

### 3.3 Dependency Graph & Cascade Disable
- A plugin is **effectively enabled** only if its own state is enabled AND every plugin in `requires` is effectively enabled and valid.
- When the user disables plugin `A` via `PUT /api/plugins/:id`:
  - The API computes transitive enabled `dependents` of `A` (e.g., disabling `cathedral-git` affects `cathedral-worktree`).
  - Disabling `A` atomically persists `enabled = false` for `A` and its active dependents, stops any external processes among them, and returns `{ enabled: false, cascaded_disabled: [...] }`.
  - `SettingsPluginsTab.vue` shows a confirmation/warning listing affected dependents before toggling off.
- When re-enabling a dependent `B` whose dependency `A` is disabled:
  - Either return `400` with `missing_dependencies: ["cathedral-git"]`, or accept `{ enabled: true, enable_dependencies: true }` from UI confirmation.

---

## 4. Transport-Agnostic Runtime (`PluginRuntime`)

### 4.1 Core Transport Abstraction
Replace the single `stdio-jsonrpc` assumption in `CoreManifest` with a transport union:
```flick
type PluginTransport
  = BuiltinTransport String          // in-process handler key (e.g. "cathedral-skills")
  | StdioJsonRpc CoreCommandConfig   // existing bwrap + JSON-RPC process
  // Future: | WasmTransport WasmConfig
```

`PluginRuntime.call` / `call_cached` dispatches on `PluginTransport`:
- `BuiltinTransport key` -> invokes the registered in-process Flick/Go handler directly (zero IPC/process overhead, same JSON/typed contract).
- `StdioJsonRpc cfg` -> existing `Ffi.plugin_rpc_configure` + `Ffi.plugin_rpc_call`.
- Future `WasmTransport` -> `wazero` instance pool in Go, exposing the exact same `call(method, params_json)` + host callbacks (`kv/*`, `ws/emit`, `service/call`).

### 4.2 Canonical HTTP Routing (`/api/plugins/<id>/*`)
Each extracted feature moves its HTTP endpoints directly under the unified plugin namespace:
- Project-scoped: `/api/projects/:project_id/plugins/:plugin_id/*`
- Global/default: `/api/plugins/:plugin_id/*`

Behavior:
- Requests first pass through `Api.Plugins.handle_api`, which checks `is_effectively_enabled(plugin_id)`.
- If the plugin is disabled, the route returns `404` / `503` consistently (no zombie endpoints).
- For `BuiltinTransport`, `handle_api` dispatches directly to the built-in plugin's Flick HTTP handler instead of proxying over stdio JSON-RPC.
- UI code calls `ui.callBackend(subpath, init)` identically for both built-in and external plugins.
- Legacy top-level routes (`/api/prompts`, `/api/skills`, etc.) are removed in the same wave as each feature's extraction, with UI and smoke tests updated in lockstep.

---

## 5. Building on Top of Built-in Plugins

Three composition primitives let external plugins extend built-in features without coupling to core internals:

### 5.1 `lifecycle` Core Port
A unified event bus for both built-in (`cathedral-hooks`, `cathedral-worktree`) and external plugins:
- Events: `session/created`, `session/deleted`, `turn/before`, `turn/after`, `tool/before`, `tool/after`.
- `mode = "wrap"` only; runs in priority order.
- Timeouts and errors are isolated per plugin (fail-open with warning for observational hooks; policy enforcement remains strictly in the fail-closed `policy` port).

### 5.2 Inter-Plugin Service Calls (`requires` + Host Call)
When plugin `B` declares `requires: ["cathedral-git"]`, it may call exported service methods of `cathedral-git` through the host:
- External plugins: JSON-RPC callback `service/call` with `{ target: "cathedral-git", method: "status", params: {...} }`.
- Built-in plugins: direct typed Flick service call via `Layer.succeed`.
- The host enforces that `target` is in the caller's `requires` list and is currently enabled.

### 5.3 Named UI Sub-Slots
In addition to top-level `PluginHost` slots (activity bar, sidebar, tabs, composer, topbar, settings), built-in UI plugins can expose named sub-slots (e.g., `cathedral-git:diff-toolbar`, `cathedral-terminal:header-actions`):
- `ui.registerSlotItem(slotId: string, contribution: SubSlotContribution): Disposer`
- Host component `<PluginSlot :name="'cathedral-git:diff-toolbar'" :context="slotCtx" />` renders registered items in priority/order sequence.
- When `cathedral-git` is disabled, its components unmount and any sub-slot items targeting it are simply unused until re-enabled.

---

## 6. Unified Core ↔ UI Lifecycle

`packages/ui/src/plugins/loader.ts` gains a static registry of built-in UI plugin modules:
```ts
const builtinUiModules: Record<string, () => Promise<PluginModule>> = {
  'cathedral-prompts': () => import('./builtins/promptsPlugin'),
  'cathedral-skills': () => import('./builtins/skillsPlugin'),
  // ...added per wave
};
```

On every `loader.sync()` (startup, project switch, or toggle in `SettingsPluginsTab.vue`):
1. `GET /api/plugins` returns all discovered plugins (`builtin`, `global`, `project`) with their effective `enabled` state.
2. Enabled built-in plugins with an entry in `builtinUiModules` are activated via the exact same `host.createApi(info.id, projectId)` path as external ESM plugins.
3. Disabled built-in plugins are deactivated via `host.deactivatePlugin(info.id)`, immediately removing their slash commands, sidebar panels, tabs, keybindings, tool/message renderers, and sub-slots.
4. `SettingsPluginsTab.vue` groups or badges plugins by source (`Built-in`, `Global`, `Project`), shows `requires` / `dependents`, and prompts on cascade disable.

---

## 7. Migration Plan by Waves

### Wave 0 — Built-in Plugin Foundation
- Add `source = "builtin"`, `default_enabled`, `requires`, `dependents` to `Contract.fl`, `Plugins.fl`, `PluginPorts.fl`.
- Add `PluginTransport` (`BuiltinTransport` | `StdioJsonRpc`) to `PluginRuntime.fl` and in-process dispatch in `Api/Plugins.fl`.
- Implement dependency resolution and cascade disable in `Api/Plugins.fl` + `Storage/Plugins.fl`.
- Add `builtinUiModules` registry to `packages/ui/src/plugins/loader.ts` and built-in badges + cascade confirmation to `SettingsPluginsTab.vue`.
- **Exit criteria:** `just fmt && just check` + `just smoke` pass with zero behavior regressions; unit tests cover precedence (`global > project > builtin`), tri-state toggle, and cascade disable.

### Wave 1 (Pilot) — `cathedral-prompts` + `cathedral-skills`
Validates the full vertical slice (Core ports + HTTP `/api/plugins/<id>/*` + UI activation/deactivation):
1. **`cathedral-prompts`**:
   - Register built-in manifest (`id = "cathedral-prompts"`, `default_enabled = true`).
   - Move `Api/Prompts.fl` routes to `/api/plugins/cathedral-prompts/prompts` and `/api/plugins/cathedral-prompts/expand`.
   - Move `builtinPromptsPlugin.ts` into `builtinUiModules['cathedral-prompts']`, calling `ui.callBackend(...)`.
   - Verify disabling `cathedral-prompts` removes `/name` slash commands in UI and returns `404`/`503` on backend.
2. **`cathedral-skills`**:
   - Register built-in manifest (`id = "cathedral-skills"`, `default_enabled = true`, ports: `context_builder` wrap + `tools`).
   - Extract `use_skill` from hardcoded `builtin_specs` into `cathedral-skills`'s `tools` handler.
   - Inject the available skills catalog via `cathedral-skills`'s `context_builder` wrap instead of hardcoding in `AgentContext`.
   - Move `Api/Skills.fl` routes to `/api/plugins/cathedral-skills/*`.
   - Wire `composerSkills.ts` activation into `builtinUiModules['cathedral-skills']`.
   - Update `tests/smoke/skills.mjs` and `tests/smoke/plugins*.mjs`.

### Wave 2 — `cathedral-core-tools`, `cathedral-btw`, `cathedral-hooks`
- Introduce the `lifecycle` core port.
- Extract `read`, `write`, `edit`, `glob`, `grep`, `shell`, `web_fetch` into `cathedral-core-tools` (`tools` port, priority 0).
- Extract `btw` into `cathedral-btw` (`/api/plugins/cathedral-btw/*` + UI slash command/drawer).
- Extract `hooks` into `cathedral-hooks` consuming the new `lifecycle` port (`/api/plugins/cathedral-hooks/*` + UI settings).

### Wave 3 — `cathedral-git`, `cathedral-worktree`, `cathedral-terminal`
- Introduce inter-plugin `service/call` and named UI sub-slots (`<PluginSlot />`).
- Extract `git` (`cathedral-git`, exporting `git` service + `diff-toolbar` sub-slot).
- Extract `worktree` (`cathedral-worktree`, `requires: ["cathedral-git"]`) — end-to-end proof of dependency graph & cascade disable.
- Extract `terminal` (`cathedral-terminal`).

### Wave 4 — `cathedral-subagents`, `cathedral-mcp`, `cathedral-widgets`
- Extract `subagents` & `roles` (`cathedral-subagents`, `tools` port for `subagent_*` + `subagents` service).
- Extract `mcp` (`cathedral-mcp`, `tools` wrap port).
- Extract `widgets` & `widget-repair` (`cathedral-widgets`, UI message renderers + repair endpoint).

---

## 8. Verification & Test Plan

For every wave:
1. **Flick pure unit tests (`packages/core/test`)**:
   - Discovery precedence (`global > project > builtin`), tri-state enablement, `requires` validation, cycle rejection, cascade disable calculation, port priority resolution with `builtin` at `0`.
   - Pilot-specific: `cathedral-skills` `context_builder` wrap + `use_skill` tool resolution when enabled vs. disabled vs. overridden by an external plugin.
2. **Go tests**:
   - In-process vs. `stdio-jsonrpc` dispatch parity; `service/call` permission enforcement (reject calls to plugins not declared in `requires` or disabled).
3. **UI tests (`packages/ui/test` with Vitest)**:
   - `loader.ts` activates/deactivates `builtinUiModules` on toggle; disposers clean up slash commands, composer items, and sub-slots.
   - `SettingsPluginsTab.vue` renders built-in badges and cascade disable confirmation.
4. **Full repo checks & E2E**:
   - `just fmt && just check`
   - `just smoke` (updated `skills.mjs`, `plugins.mjs`, `plugins-core.mjs`, plus new smoke assertions for disabling a built-in plugin and overriding it with an external plugin).
