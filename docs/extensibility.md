# Extensibility: instructions, skills, prompts, roles, hooks, and plugins

Cathedral is shaped by plain files and small programs, in roughly the order
you will reach for them:

1. **Project instructions** (`AGENTS.md` / `CLAUDE.md`) — always-on project rules.
2. **Skills** (`SKILL.md`) — loadable instruction packs.
3. **Prompt templates** (`/name`) — reusable message text.
4. **Roles and subagents** — delegate slices of work to other models.
5. **Lifecycle hooks** — your own commands in the turn loop.
6. **Plugins** — larger built-in and external extensions, UI and core.

Two precedence rules recur below, and both are deliberate:

- **Global beats project** for skills, prompts, and plugins with the same
  name/id. A repository you open cannot shadow *your* global setup.
- Built-in plugins are enabled by default and can be turned off cleanly
  (Settings → Plugins); external plugins are disabled until you enable them.

## Project instructions and system prompts: `AGENTS.md`, `CLAUDE.md`, Settings → Context

Cathedral autoloads `AGENTS.md` and its `CLAUDE.md` alias from the workspace
root — when present and non-empty — into every native turn's system prompt
(Settings → Context toggles this; it is on by default). The block is capped at
**32,000 characters** with an explicit truncation notice, so a huge
instructions file cannot silently eat the context window.
`CATHEDRAL_PROJECT_INSTRUCTIONS` (`1/true/on/yes` or their negatives) overrides
the setting per launch — sandbox and smoke runs use it to switch autoload off.

In addition, Settings → Context lets you edit:

- **Global system prompt** — stored in SQLite (`settings.system_prompt`),
  included in `cath1_` settings export/import bundles, and applied across all
  projects (both native and ACP providers).
- **Project system prompt** — stored per project in SQLite
  (`projects.system_prompt`) and appended after the global prompt without
  committing local rules to git.

These files are **project rules within Cathedral's base prompt**, not above
it: the injected header says so, direct user instructions win on conflict,
and neither file can override Cathedral's security rules, permission
system, or sandboxing. Only the workspace root is read — a nested
`AGENTS.md` in a subfolder is not autoloaded.

## Skills: `SKILL.md`

A skill is a directory containing a `SKILL.md`. Discovery looks in three
roots, highest priority first:

1. `~/.cathedral/skills/<name>/SKILL.md` (global)
2. `~/.agents/skills/<name>/SKILL.md` (compatibility root)
3. `<workspace>/.cathedral/skills/<name>/SKILL.md` (project)
4. `<workspace>/.agents/skills/<name>/SKILL.md` (project compatibility root)

First name wins across roots. The skill *name* and *description* come from
`name:` / `description:` lines in the file (quotes stripped; the directory
name is the fallback name), and a name containing a path separator is
skipped during discovery — a skill name is one segment, never a path.

### Two ways a skill reaches the model

- **You attach it.** Pick it in the `/` palette at the start of a line; it
  becomes a chip on the draft. The daemon resolves the name against
  discovery, reads the complete file, and **snapshots the whole body onto
  your user message**. A name that no longer resolves refuses the send and
  persists nothing — a deleted skill never becomes a silently skill-less
  turn. There is no size cap applied here beyond the model's context: the
  body is delivered whole, and the context forecast prices it in full
  before you send.
- **The agent loads it.** The system prompt carries only a catalog of skill
  names and descriptions under `<available_skills>`. When a skill matches
  the task, the agent calls `use_skill <name>` and gets the full body on
  demand. Unselected skill bodies never enter the prompt.

Snapshots are replayed as sent: regenerate, edit & resend, fork, queued
sends, and ACP re-sync all reuse the body captured at the original turn,
even if the file has since been edited. ACP agents receive the same
catalog and the same `use_skill` tool through the MCP bridge.

Settings → Skills lists discovered skills with their source and location;
open one to read its file. Removing the directory removes the skill —
there is no registry to update, discovery is a filesystem scan.

## Prompt templates: `/name`

A prompt template is a Markdown file that expands into a message:

- Files live flat in `~/.cathedral/prompts/` (global, wins) and
  `<workspace>/.cathedral/prompts/` (project), plus the `prompts_dir` of
  enabled plugins. First name wins in that order.
- An optional leading `---` frontmatter block may set `name:` and
  `description:`; the fallback name is the file stem. Without a well-formed
  block the whole file is the body — including any `name:` lines in it,
  which are then just text.
- Expansion is one pass: `$1`…`$N` are positional arguments (the argument
  string is tokenised with single/double quotes grouping whitespace, quotes
  removed), `$@` is the whole argument string, a missing position expands
  to empty, and argument text is never rescanned — a literal `$1` typed as
  an argument stays literal.

Type the template name in the `/` palette, or send `/name arg1 "arg two"`
directly. A `/name` with no matching template is sent as ordinary text.

## Roles and subagents

A **role** is a named delegation target: provider + model (+ optional
thinking mode and prompt), created in Settings → Roles. Cathedral ships
with **no roles** — delegation is impossible until you define at least one.
The Settings form requires a name, a provider, and a model; the thinking
mode is optional, and the optional **role prompt** becomes the role's own
slice of the assembled system prompt (after Cathedral's immutable base
prompt, alongside your global prompt, project instructions, and the skill
catalog). Each role also carries its own **Policy** section in the same
expanded editor: per effect (`fs_read`, `fs_write`, `shell`, `net`, `mcp`,
`subagent`) you pick «По умолчанию» (inherit the global profile),
«Разрешить», «Спрашивать» or «Запретить», see which tools the effect
covers, and a live summary of the tools the role can actually invoke.
Inside a subagent `ask` becomes `deny` and nested subagents are always
denied, so those are reflected in the summary. The roles API and import
bundles still accept the same per-effect `policy_overrides`.

The main agent's prompt carries a listing of your roles (id, name, provider,
model), so it can delegate without guessing; the listing goes away with the
`cathedral-subagents` plugin. When it wants help, it calls the
`subagent_*` tools:

| Tool | Effect |
| --- | --- |
| `subagent_spawn(role, prompt)` | Start a background subagent; returns immediately with `task_id`, `status`, `role` |
| `subagent_wait(task_ids?)` | Wait for tasks (all of this chat's, if empty) and return status and last message |
| `subagent_status(task_ids?)` | List recent tasks of this chat with results |
| `subagent_cancel(task_id)` | Cancel a task |

Semantics worth knowing:

- The prompt must be self-contained: the subagent gets no chat history
  beyond its role prompt and whatever your prompt states.
- The role is **snapshotted at spawn** (provider, model, thinking, prompt,
  overrides). Editing or deleting the role afterwards does not change a
  running task. The model and thinking mode are validated at spawn — an
  unsupported thinking mode is an error then, not midway through the run.
- At most **4 subagents run concurrently** by default
  (`CATHEDRAL_SUBAGENT_LIMIT`, range 1–32); extra spawns queue in order and
  start as slots free. `subagent_wait` gives up after ten minutes.
- Subagents work in the **same workspace** as the parent chat. Parallel
  subagents editing the same files will collide exactly as two people
  would — partition the work, or isolate the parent session in a worktree
  first (see [workspace-and-git.md](workspace-and-git.md)).
- Safety floor (see [agents-and-safety.md](agents-and-safety.md)): inside a
  subagent, policy `ask` becomes `deny`, and `subagent_*` tools are always
  denied — subagents cannot spawn or control subagents.
- Watch runs in the **Jobs** sidebar section: queued/running first, then
  newest finished, with run duration excluding queue wait. **Stop** cancels
  an active task.

Cron jobs sit next to subagents in Jobs: a name, a five-field cron schedule
(`0 3 * * *`), and a prompt. On schedule the daemon runs the prompt as a
detached background job; it does not post into any chat. Delete the cron to
stop future runs.

## Lifecycle hooks

Hooks are your own commands inserted at fixed points of a turn. A hook rule
has a name, an event, an optional tool filter, a command (argv list), a
timeout, a fail policy, a priority, and an enabled flag.

Events (legacy shell-hook names; `before_agent_start` and `context` both
fire before the model call, `context` keeping its own selection name):

| Event | Fires | Payload (JSON on stdin) |
| --- | --- | --- |
| `before_agent_start` | Once, before a turn starts | `session_id`, `workspace`, `provider`, `model`, `system_prompt`, `content` — `system_prompt` is the mutable layers only (your global prompt, project instructions, capability text); the immutable Cathedral base prompt is added afterwards and cannot be stripped. Patching `content`/`system_prompt` takes effect; blocking refuses the turn |
| `context` | Before **each** model call, with the assembled context | `session_id`, `provider`, `model`, `system_prompt`, `messages` — mutate may rewrite `system_prompt`/`messages`, but the base prompt is re-prepended afterwards; blocking stops the turn |
| `tool_call` | Before a tool executes | `session_id`, `tool`, `effect`, `detail`, `args` |
| `tool_result` | After a tool executes | Same as `tool_call`, plus `ok`, `output` |
| `turn_end` | After a turn settles | `session_id`, `workspace`, `provider`, `model`, `cancelled`, `assistant_content`, `tool_calls_count` |
| `session_before_compact` | Before auto/manual compaction | `session_id`, `provider`, `model`, `auto` |

The command receives the event payload as JSON on **stdin** and answers on
**stdout**:

- Exit `0` with empty stdout → **continue**.
- Exit `0` with JSON `{"action":"continue"|"mutate"|"block","reason":"…","patch":{…}}`
  → continue, patch the payload (top-level keys replaced/added), or block.
- Exit `2` → **block** (reason from stderr, or a default naming the hook).
- Anything else — timeout, bad JSON, other exit codes — falls to the rule's
  **fail policy**: `closed` blocks, `open` continues with a warning. The
  default is `closed` for `tool_call`, `open` for everything else, so a
  broken `tool_result` hook cannot silently eat tool output while blocking
  writes on a dead hook is the safer failure.

A `block` stops the chain (later hooks do not run). A `mutate` patch —
including patching `output` to an empty string — is honoured as an explicit
edit, not confused with "no change".

Rules run in order: **project rules before global ones**, then priority
descending, then name ascending. `match_tool` limits a rule to named tools;
empty matches all.

Where rules live:

- **Global** rules are stored in the database and managed in Settings →
  Hooks (the form accepts `sh -c "…"` or a JSON argv list; timeout defaults
  to 5,000 ms, allowed range 100–60,000 ms). The last **200 runs** are
  journalled there with action, duration, exit code, and error text.
- **Project** rules live in `<workspace>/.cathedral/hooks.json` and are
  **read-only in the UI** (no toggle/edit/delete there — edit the file).
  Invalid project rules are skipped rather than run.
- Disabling the `cathedral-hooks` plugin removes hook execution entirely.

Minimal example — refuse writes to `.env` files:

```json
{
  "name": "block-env",
  "event": "tool_call",
  "match_tool": ["write", "edit"],
  "command": ["sh", "-c", "if grep -q '\\.env'; then echo 'Refusing to edit .env' >&2; exit 2; fi"],
  "timeout_ms": 3000,
  "fail_policy": "closed",
  "enabled": true,
  "priority": 10
}
```

Hooks intercept Cathedral's own tool execution. An ACP agent's internal
tools do not pass through shell hooks — only its permission requests and
its use of the MCP bridge are visible to Cathedral.

## Plugins

A plugin extends Cathedral either in the browser (**UI plugin**, native
ESM), as a core extension (**core plugin**, `stdio-jsonrpc` or `wasm`), or
both. For the full plugin authoring guide (manifest schema, UI actions API,
declarative settings, WASM ABI, `data_dir`, and all host callbacks), see
[plugins.md](plugins.md). Eleven features ship as **built-in plugins**,
enabled by default and toggleable in Settings → Plugins:

| Plugin | Provides | Turning it off removes |
| --- | --- | --- |
| `cathedral-prompts` | `/name` prompt templates | Prompt commands (backend and palette) |
| `cathedral-skills` | Skill discovery, catalog injection, `use_skill` | Skill catalog, `use_skill` tool, palette skill entries |
| `cathedral-core-tools` | `read`, `write`, `edit`, `glob`, `grep`, `shell`, `web_fetch` | All seven tools — native, ACP bridge, and `/btw`'s read-only subset |
| `cathedral-btw` | `/btw` side chat | The `/btw` command (drafts then send as ordinary text) |
| `cathedral-hooks` | Lifecycle hook rules and journal | Hook execution and the hooks settings/routes |
| `cathedral-git` | Git status, diff, staging, branches, commit; exports a `git` service other plugins can call | Git sidebar/diff surface and routes — and, by cascade, `cathedral-worktree` (below) |
| `cathedral-worktree` | Per-session isolated worktrees (`requires: ["cathedral-git"]`) | Worktree enable/bar controls and routes. Deleting a session still cleans up its worktree: that path stays in core so a disabled plugin cannot orphan one |
| `cathedral-terminal` | Embedded PTY terminals and terminal appearance config | Closes **every running PTY** and refuses new terminals; removes the Terminal settings section |
| `cathedral-subagents` | Roles, the `subagent_*` tools, and the roles listing in the system prompt | The tools everywhere (native, ACP bridge, legacy), the listing, routes, Roles settings, and subagent UI panels. Existing-task cleanup on session delete stays in core |
| `cathedral-mcp` | External MCP server bridge (`tools` wrap port) and the MCP server registry | The wrap port, server routes/settings block, and all MCP-bridged tools — including the bridge Cathedral offers ACP agents, which then lists and calls nothing |
| `cathedral-widgets` | Interactive `ui`/`widget` renderers and automatic widget repair | `ui`/`widget` fences fall back to ordinary Markdown code blocks, no repair runs, and agents stop receiving the widget capability instructions |

A disabled built-in's backend routes answer `404` ("plugin is disabled") —
there are no zombie endpoints — and its UI contributions (slash commands,
panels, palette entries) unmount in the same sync.

### External plugins: layout and manifest

External plugins are directories with a `plugin.json`, discovered in this
order (first id wins):

1. `~/.cathedral/plugins/<dir>/` (global)
2. `<workspace>/.cathedral/plugins/<dir>/` (project)
3. Built-in manifests

Global beating project is a security property: a repository cannot shadow
your global plugin by shipping the same id. External plugins are
**disabled by default**; enable them in Settings → Plugins. A plugin whose
manifest fails validation stays disabled and shows the reason there instead
of breaking startup.

Minimal manifest (UI + prompts):

```json
{
  "id": "demo-ui",
  "name": "Demo UI",
  "version": "0.1.0",
  "description": "Example",
  "api_version": 1,
  "capabilities": ["ui_slot"],
  "contributes": {
    "prompts_dir": "./prompts",
    "ui": { "entry": "./ui/entry.js", "styles": ["./ui/style.css"] }
  }
}
```

Ids are `[a-z0-9_-]` (up to 80 characters). Asset paths must be relative
and stay inside the plugin directory; styles are injected as stylesheets
and removed on deactivation.

A plugin may declare `requires: ["other-id", …]`. A plugin is effectively
enabled only when every requirement is enabled too; disabling a plugin
also disables its enabled dependents, and the Settings dialog lists them
beforehand.

### UI plugins

The entry module exports `activate(api)` and optionally `deactivate()`.
Every `register*` call returns a **disposer**; deactivation (plugin
disabled, project switched, module replaced) runs disposers and removes
the plugin's contributions. A throwing `activate` is caught, recorded as
the plugin's error, and leaves the rest of the app running.

The `api` object handed to `activate` provides:

- `callBackend(path, init?)` — calls `/api/plugins/<your-id>/*` (or the
  project-scoped equivalent) under your fixed identity.
- `onEvent(event, handler)` — subscribes to your `plugin:<id>:<event>`
  WebSocket events.
- `workspace` — the live workspace store, and `vue` bindings (`ref`,
  `computed`, `h`, `defineComponent`, …) since external ESM cannot import
  Vue itself.
- Registrations: activity-bar items, sidebar panels, tab types, tool
  renderers, message renderers, composer actions, slash commands, topbar
  widgets, settings sections, keybindings, named sub-slot items, and
  overriding built-in components (`shell`, `topbar`, `activity-bar`,
  `sidebar`, `split-pane`, `chat-pane`, `composer`, `message-item`,
  `diff-view`) by priority. Conflicting overrides are reported in Settings.

Styles listed in the manifest are served from the plugin directory; only
the `ui/` subtree is mounted as UI assets, everything else under
`/assets/`.

### Core plugins

A core plugin is a local executable speaking newline-delimited JSON-RPC
2.0 on stdio, declared under `contributes.core`:

```json
{
  "contributes": {
    "core": {
      "transport": "stdio-jsonrpc",
      "command": ["./bin/my-plugin"],
      "timeout_ms": 1500,
      "ports": [
        { "port": "tools", "mode": "wrap", "priority": 10 },
        { "port": "policy", "mode": "wrap", "priority": 50 }
      ]
    }
  }
}
```

Ports (the seams a plugin may wrap or override):

| Port | Mode | RPC method(s) |
| --- | --- | --- |
| `tools` | wrap / override¹ | `tools/list` → `{tools:[{name,description,effect,parameters_json}]}`, `tools/call` `{tool, arguments_json}` → `{ok, output}` |
| `policy` | wrap / override¹ | `policy/decide` `{tool, effect, arguments_json, session_id, is_subagent, default_decision}` → `{decision, reason}` |
| `context_builder` | wrap / override¹ | `context/build` → `{system_prompt, extra_blocks:[{id,title,content,source}]}` |
| `compactor` | **override only** | `compactor/compact` `{messages,…}` → `{summary, covered_until_id}` |
| `agent_loop` | **override only** | `agent_loop/run` → `{content, thinking, tool_calls, input_tokens, output_tokens, cancelled}` |
| `llm_provider` | **global wrap only** (requires `net`) | `llm_provider/list` → `{providers:[…]}`; optional `llm_provider/models` & `llm_provider/complete` for `transport: "rpc"` |
| `acp_provider` | **global wrap only** (requires `shell`) | `acp_provider/list` → `{providers:[{id, name, command, args, env, scrub_env, skip_authenticate, auth_hint, install_hint, client_capabilities}]}` |
| `lifecycle` | **wrap only** | `lifecycle/event` `{event, hook_event, tool, session_id, payload}` → `{blocked, action, reason, payload, patch, patched}` |

¹ An `override` binding additionally requires the `core_override`
capability in the manifest. `tool_name` — the plain tool name, such as
`"read"` — is only valid on the `tools` port, to override one named tool.
An override must also have `priority > 0` to beat the built-in at 0.

Rules of the road:

- **Highest priority wins** an override target; `wrap` bindings chain in
  priority order. Built-ins sit at priority 0, so an external plugin with
  `priority > 0` cleanly overrides or wraps any of them. Competing
  overrides are surfaced as port conflicts in Settings.
- Tool effects from `tools/list` are gated by the plugin's declared
  `capabilities`: a tool whose effect (`fs_read`, `fs_write`, `shell`,
  `net`, `mcp`, `subagent`) is not declared is not offered at all.
- `policy` wrappers can only tighten the built-in verdict; transport
  errors, timeouts, and malformed answers fail closed to deny.
- Malformed `tools/call`, `context/build`, compaction, or `agent_loop`
  answers are treated as failures of that call, not as empty successes.
  Lifecycle errors degrade to a warning and the chain continues — except
  observational hooks are the only thing lifecycle can block; permission
  is still enforced by the separate policy port.
- The plugin HTTP surface is `http/handle` with
  `{method, path, query_pairs, body}` → `{status, content_type, body}`,
  reached from its UI half via `callBackend`.
- Callbacks from plugin to daemon: `kv/get|set|delete|list` (per-plugin
  key-value storage; secret-looking keys are encrypted at rest), `ws/emit`
  (push `plugin:<id>:<event>` to its UI half), `service/call` (inter-plugin
  calls to `requires`), `jobs/*` (background jobs), plus capability-gated
  host services (`llm/complete`, `sessions/*`, `subagents/*`, `crons/*`, and
  `ui/ask`). See [plugins.md](plugins.md) for schemas and capability names.
- External `stdio-jsonrpc` plugins run under the plugin `bwrap` sandbox
  described in [agents-and-safety.md](agents-and-safety.md), with a writable
  per-plugin `CATHEDRAL_PLUGIN_DATA_DIR` (`~/.cathedral/plugin-data/<id>`).
  `wasm` plugins run in-process via `wazero` with the same host callbacks
  and WASI `data` mount.
- `timeout_ms` defaults to 15,000 and is also the ceiling for lifecycle
  and tool calls; a hung plugin call times out instead of hanging a turn.

### External MCP servers

Separate from plugins: MCP servers registered with the daemon (a stdio
command + args, or an HTTP `url`) expose their tools to built-in turns
under the `mcp` effect, subject to the policy profile. They are listed in
Settings → Skills. Registering a server is an explicit API action
(`POST /api/plugins/cathedral-mcp/api/servers`), and its tools appear as
`mcp`-gated tools — `ask` by default in the Safe preset. Disabling
`cathedral-mcp` removes the routes, the settings block, and the bridging of
those tools into turns. (The loopback MCP *bridge* Cathedral offers to ACP
agents is described in [agents-and-safety.md](agents-and-safety.md); that
is Cathedral acting as a server, not a client — and the same
`cathedral-mcp` plugin owns it.)
