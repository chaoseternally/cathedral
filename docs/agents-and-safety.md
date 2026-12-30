# Agents, providers, and safety

Cathedral can drive two kinds of model backends from one chat surface:
built-in API providers (Cathedral owns the loop and the tools) and external
ACP agents (the agent owns the loop; Cathedral hosts it and lends it
tools). This guide covers how to connect each kind, how their turns differ
in practice, and the safety machinery that applies to both: the policy
profile, approvals, workspace confinement, and `bubblewrap` sandboxes.

Settings paths below are under the gear icon unless stated otherwise.

## Built-in providers

| Provider | Id | Auth |
| --- | --- | --- |
| OpenCode Go | `opencode-go` | API key (OpenAI-compatible API) |
| OpenAI Codex | `openai-codex` | OAuth access token, or the PKCE browser flow |
| Fake LLM | `fake` | Only in sandbox mode (`just sandbox`); deterministic local stand-in, no network |

### Keys: environment first, vault second

Each built-in secret can come from the environment or from Cathedral's own
encrypted store (the "vault"):

| Secret | Environment variable | Default base URL |
| --- | --- | --- |
| OpenCode Go key | `OPENCODE_GO_API_KEY` | `https://opencode.ai/zen/go/v1` (`OPENCODE_GO_BASE_URL` overrides) |
| Codex token | `OPENAI_CODEX_ACCESS_TOKEN` | `https://api.openai.com/v1` (`OPENAI_CODEX_BASE_URL` overrides) |

Precedence is strict: **a non-empty environment value always wins** over a
stored one. Settings shows the source (`env` or `vault`) with a masked hint
(`••••` plus the last four characters) — the secret itself is never sent
back to the browser. Stored secrets are sealed with AES-256-GCM in the
SQLite database (`~/.cathedral/cathedral.db` by default, file mode `0600`,
master key beside it at `~/.cathedral/master.key`, also `0600`); the legacy
in-workspace database location is detected with a warning and never moved
automatically.

Practical consequences:

- **Disconnect** in Settings only clears the vault copy. If the provider
  still shows as configured from `env`, unset the variable in the daemon's
  environment and restart.
- Entering a new key and saving replaces the vault copy; if the env var is
  set, your saved key is stored but not used until the variable is gone.
- The **OAuth (PKCE)** button for Codex starts a browser sign-in and stores
  the resulting tokens the same way; pasting an access token manually works
  too. On refresh failure, sign in again rather than debugging the token.

With no key in either place, the provider card shows **not configured** and
its models do not appear. `just sandbox` needs no keys at all: it uses a
throwaway database and the fake provider so you can explore the UI.

## ACP agents

ACP (Agent Client Protocol) providers run a local CLI as a subprocess and
speak JSON-RPC over stdio. Cathedral shows them in the same model picker,
but the agent — not Cathedral — runs the loop, picks its own tools, and
manages its own session; Cathedral renders the stream, answers its
permission requests, and lends it Cathedral's tools (below).

| Provider | Id | Found in `PATH` as | Notes |
| --- | --- | --- | --- |
| Antigravity CLI | `agy-acp` | `agy` | Runs `agy acp`; needs a browser Google sign-in done in a terminal first |
| Codex ACP | `codex-acp` | `codex-acp`, or `codex` + `npx` | Falls back to `npx -y @agentclientprotocol/codex-acp@2.1.1` |
| OpenCode ACP | `opencode-acp` | `opencode2`, else `opencode` | Runs `<binary> acp` |

The provider card shows whether the binary was found and how many models it
advertises. **Check sign-in** probes the cached auth conclusion on demand:
`ok`, `auth_required` (with the agent's hint), or `unavailable`. For `agy`
the conclusion comes from its own `agy usage --json` snapshot, so checking
sign-in never opens an ACP session.

### Process lifecycle

An ACP agent process is started by a turn, not by a chat tab, a model switch
or a settings read:

- **The model catalog is cached, not re-probed.** The first daemon run on a
  machine discovers the catalog with one probe session and stores it; later
  runs serve that snapshot. Reading the catalog, the context window or the
  auth state never spawns the agent — only an explicit refresh
  (`?refresh=1`, the settings button) or a saved launch override does.
- **A model switch within one provider reuses the running process**
  (`session/set_config_option`, or `session/set_model` for legacy agents).
- **Idle sessions are reclaimed.** A session with no turn, side chat,
  pending approval/elicitation, steer or running subagent for 15 minutes is
  closed: Cathedral sends a best-effort `session/close`, stops the process
  and keeps the provider session id, so the next turn resumes the very same
  session (`session/resume`, then `session/load`, then `session/new`).
  `CATHEDRAL_ACP_IDLE_TIMEOUT` (Go duration or seconds, `0` disables) tunes
  the window; the floor is 60 seconds.

### Launch overrides

Each ACP card has a **Launch command** editor — the escape hatch when the
stock binary is wrong for your machine:

- **Command**: empty means the stock binary from `PATH`. A non-empty value
  replaces it.
- **Arguments**: one argument per line. Empty keeps the provider's stock
  arguments (for `opencode`/`agy`, the single argument `acp`); a non-empty
  list **replaces** them entirely, so include `acp` yourself if you want it.
- **Environment**: `KEY=VALUE` lines added to the child's environment.

Saving invalidates the cached model catalog, so the next model refresh
re-probes the agent with the new launch settings.

### Provider quirks Cathedral handles for you

These are built into each provider's dialect; you only need them when
something looks odd:

- **`agy`**: ambient `GEMINI_API_KEY` / `GOOGLE_API_KEY` are scrubbed from
  the child environment, because their presence switches `agy` off its
  Google OAuth login and subscription models then fail with `401`. ACP
  `authenticate` is skipped (the login is a browser flow that would block
  stdio); an auth failure surfaces unchanged instead of being retried.
- **`codex-acp`**: a global `codex-acp` binary wins; otherwise the pinned
  `npx` package runs from a temp directory — never the project — so a
  project's `package.json` cannot hijack the launch. `CODEX_PATH` is set to
  your `codex` binary if you have not set it yourself.
- **`opencode-acp`**: child (subagent) sessions, background-start receipts,
  completion notifications, and compaction events are recognised and shown
  as child activity instead of leaking into the parent's text. See
  "Background subagents" below.

### What Cathedral lends ACP agents

Cathedral does **not** advertise ACP filesystem or terminal delegation
(both are answered as unsupported). Instead, the agent gets Cathedral's
tools over a local MCP bridge:

- One loopback HTTP MCP endpoint per daemon, authenticated by a
  per-session bearer token; agents without HTTP MCP support get a small
  stdio proxy (`cathedral mcp-bridge`) that forwards to the same endpoint.
- The tool list is session-scoped: the seven core tools (`read`, `write`,
  `edit`, `glob`, `grep`, `shell`, `web_fetch`), `use_skill`, the
  `subagent_*` tools, and any enabled plugin tools. Disabling
  `cathedral-core-tools` or `cathedral-skills` removes those tools from the
  bridge too; disabling `cathedral-subagents` removes the `subagent_*`
  tools; and disabling `cathedral-mcp` — the plugin that owns this bridge —
  makes it list and call nothing at all. Already-issued session tokens stay
  technically valid but discover no tools. (See
  [extensibility.md](extensibility.md).)
- Individual tool results are capped (about 60k characters, with a visible
  marker) so one huge file cannot flood the agent's context through the
  bridge.

The agent's **own internal tools** still run inside the agent process.
Cathedral cannot sandbox those beyond what the agent itself does — the
policy profile reaches them only when the agent asks for permission
(below). If that distinction matters for your threat model, prefer a
built-in provider, where every tool call passes through Cathedral first.

### Background subagents and held turns

ACP agents may start their own background subagents. When an agent answers
but blocking background work is still in flight, Cathedral **holds the turn
open** instead of finalising the reply: it waits for the children to report
completion, with a short settle window, a follow-up grace period for
continuations, and a hard cap (twenty minutes) after which it releases.
Detached background shell commands are the one exception — they outlive the
turn by design and do not hold it.

So a turn that stays "running" after the visible answer stopped is usually
a background child still working, not a hang. If it never completes, the
hold releases and the child is marked finished with an inactivity note.

### Questions from ACP agents

Some agents ask structured questions mid-turn (ACP elicitations). Cathedral
shows them in the chat and forwards your accept/decline/cancel. Declining
or cancelling is safe — it is a protocol-correct answer, not an error —
though the agent may then re-ask, guess, or stop. Requests Cathedral does
not serve (filesystem/terminal delegation) are refused explicitly.

## The policy profile

Every tool call with an **effect** is decided by one profile of
`allow` / `ask` / `deny` per effect, stored in SQLite and edited in
Settings → Policy:

| Effect | Tools |
| --- | --- |
| `fs_read` | `read`, `glob`, `grep`, `use_skill` |
| `fs_write` | `write`, `edit` |
| `shell` | `shell` |
| `net` | `web_fetch` |
| `mcp` | External MCP server tools |
| `subagent` | `subagent_spawn`, `subagent_wait`, `subagent_status`, `subagent_cancel` |

Presets:

| Preset | fs_read | fs_write | shell | net | mcp | subagent |
| --- | --- | --- | --- | --- | --- | --- |
| Safe (default) | allow | ask | ask | deny | ask | allow |
| Read-only | allow | deny | deny | deny | deny | allow |
| YOLO | allow | allow | allow | allow | allow | allow |

Notes:

- An unknown effect or rule string is **denied**, never silently allowed.
- Changing a level interactively marks the profile *custom*; presets only
  match when every effect matches.
- The profile applies to built-in tools directly. For ACP agents, Cathedral
  maps each permission request's tool kind to an effect (`read`/`search` →
  `fs_read`, `edit`/`write`/`delete` → `fs_write`, `execute`/`shell`/
  `bash`/`terminal` → `shell`, `fetch`/`web` → `net`, `mcp` → `mcp`,
  `agent`/`subagent`/`task` → `subagent`, thinking → always allowed) and
  **anything unrecognised is treated as `shell`**, the conservative choice.
- A plugin on the `policy` port can only **tighten** the built-in verdict
  (deny > ask > allow); it can never talk Cathedral into allowing something
  the profile denied, and a failing policy plugin fails closed to deny. See
  [extensibility.md](extensibility.md).

### Subagents get a stricter floor

Subagent runs never wait for a human: an `ask` decision becomes a **deny**
inside a subagent, and spawning or controlling other subagents is always
denied — no nested subagents, even if the profile allows the `subagent`
effect. A role may override the level for a specific effect (see
[extensibility.md](extensibility.md)); that override still passes through
the same ask→deny tightening for subagents, and the tools of an
overridden-to-deny (or `ask`) effect are not even offered to the
subagent's model.

## Approvals

When the decision is `ask`, the tool pauses and an approval card appears
(also listed in the approvals centre). The card shows the tool, its effect,
and the detail that matters — the full command for shell calls, the path,
the URL, the role name for subagents — labelled accordingly.

- **Allow** runs the tool and the turn continues; **Deny** returns a
  rejection *to the model*, so the turn continues with the knowledge that
  the action was refused. Denying is not cancelling the turn.
- Approvals expire after **five minutes**. An expired request cannot be
  revived by a late click, and cancelling the turn cancels its pending
  approvals.
- The timeline tracks each request through pending → submitting →
  approved/denied → executing → completed/failed, including requests made
  by subagents (shown against their parent chat) and ACP children.
- Reconnecting reconciles with the daemon's live queue: a request the
  daemon no longer has is shown as expired/stale rather than left dangling,
  and a request the daemon still holds becomes actionable again.

For ACP permission requests the same cards apply: `allow` answers with the
agent's allow option, `deny` with its reject/cancel outcome, and an
approval error or timeout answers *cancelled* — the agent sees a refusal,
not a hang.

## Workspace confinement

Built-in file tools resolve every path against the session workspace and
**reject anything that escapes it** (`path escapes workspace`), including
`..` traversal and absolute paths outside the root. An absolute path
*inside* the workspace is accepted. The same confinement applies to the
tools exposed to ACP agents over the MCP bridge.

This is a property of Cathedral's tools, not of the machine: an ACP agent's
own internal file access, or a shell command with the sandbox off (below),
is bounded only by the OS user running Cathedral.

## `bubblewrap` (`bwrap`) sandboxes

Two different sandboxes exist. They are easy to confuse; they do different
things.

### Shell tool sandbox

With **Use bwrap for shell** enabled (the default), each native `shell`
call runs a fresh `bash -c` inside `bwrap`. If `bwrap` is unavailable,
the call fails with `SANDBOX_UNAVAILABLE` rather than running unisolated.

- Only runtime directories and selected `/etc` paths are mounted read-only,
  not the host root or the user's entire home. PID, IPC and UTS namespaces
  are separate. Each call starts a new process; shell variables and changes
  to the current directory do not carry over.
- The workspace is mounted writable unless `fs_write` is `deny`. In that
  case it is read-only if reading is permitted, otherwise it is absent
  and the command starts in `/tmp`. A writable mount also permits reading.
  The shell approval gates the command, not each file it touches.
- Each chat gets its own writable `/tmp` and `HOME` (`/cathedral-home`)
  under the daemon's user cache. They survive between commands and daemon
  restarts. The idle sweep runs at startup and every 30 seconds. It removes
  them after 15 minutes from the last turn end (including turns without
  tools), skipping busy sessions. Deleting a chat requests cleanup as soon
  as its last running shell exits. Workspace files are not part of cleanup.
- Only `net: allow` shares the host network. Both `deny` and `ask` use
  a separate network namespace; shell cannot prompt for individual network
  operations. This is independent of the approval for running the command.
- **If the sandbox is explicitly switched off**, the tool runs a plain
  `bash -c` in the workspace directory: policy and approvals still apply,
  but there is no filesystem isolation, and a command can write outside the
  workspace as your OS user.

Shell output streams live into the tool row and is captured up to 8 MiB
(then marked truncated). The default timeout is **300 seconds**; the tool
accepts a per-call `timeout` (0 disables it). On timeout or cancel the
whole process group is killed, including background grandchildren.

### External plugin sandbox

Out-of-process plugins (`stdio-jsonrpc`) run under a stricter wrapper when
`bwrap` is available (disable with `CATHEDRAL_PLUGIN_BWRAP=0`):

- only runtime directories are mounted read-only (`/nix/store`, `/usr`,
  `/bin`, `/sbin`, `/lib`, `/lib64`, plus selected `/etc` files) — never
  your home, the daemon config, or sockets,
- the plugin's own directory is mounted read-only, on top of any workspace
  mount, so a nested plugin root cannot be remounted writable,
- the workspace is mounted writable only with the `fs_write` capability,
  read-only with only `fs_read`, and not at all otherwise,
- the network namespace is unshared **unless** the plugin declares the
  `net` capability,
- the process dies with its parent and gets its own PID namespace.

If `bwrap` is unavailable, plugin processes run unsandboxed as your OS
user. Built-in plugins run in-process and are not sandboxed at all — they
are part of Cathedral, covered by the same policy floor as core code.

## Picking a posture

- **Untrusted repository, local exploration:** Read-only preset, or Safe
  with `shell`/`fs_write` on `ask`. Remember ACP agents' internal tools
  are outside Cathedral's sandbox; for a hard boundary use a built-in
  provider with `bwrap` on.
- **Daily driving your own code:** Safe (default). You will approve writes
  and commands; reads and subagents flow.
- **CI-like unattended runs:** YOLO is all-allow by definition — there is
  no approval step left. Pair it with a worktree session and `bwrap` on,
  and treat the resulting diff as unreviewed input, not as trusted output.
