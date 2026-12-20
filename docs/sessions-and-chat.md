# Sessions and chat

A chat is a tree of messages, not a transcript. This guide covers the moves
that make long-running agent work manageable: sending while a turn is
running (queue and steer), the `/btw` side chat, `@`-references and other
composer inputs, the context each turn carries, checkpoints and rewind,
and branching the conversation itself.

## Turns run on the daemon

Sending a message starts a turn on the daemon, not in the browser. The
browser streams progress over a WebSocket, but the turn keeps running if
you close the tab or switch chats; reconnecting re-attaches you to the
active turn (or tells you it already settled). A settled turn's reply may
add a sibling to the message tree, and the branch view refreshes to show it.

While a turn streams, the composer stays usable. What happens to your next
message depends on how you send it.

## Sending while streaming: queue vs. steer

| Action | Effect |
| --- | --- |
| `Enter` | **Queue.** Saved on the server, sent after the current turn completes. |
| `Ctrl/Cmd+Enter` | **Steer.** Interrupts the current turn, then sends immediately. |
| Send button while streaming | Queue (labelled accordingly). |

### The queue

Queued messages are stored on the server (`/api/sessions/:id/queue`), with
their text, attachments, skills, and `@`-references — the same payload a
normal send would carry. The queue survives a browser reload and drains with
no browser attached: **the daemon launches the head item by itself, but
only after a turn completes successfully.** A turn you stop, cancel, or
that errors does not drain the queue; the items stay queued for you to
steer, edit, or delete.

Each queued row can be:

- **Send now** — promotes the item to a steer (below).
- **Edit** — puts the item back into the composer with its attachments,
  skills, and references restored, and deletes the server queue item.
- **Cancel** — deletes it.

Attachment-only messages (no text) queue the same way. Attachments are
uploaded before queueing, so only their ids travel in the queue.

Queueing validates before it stores: attachment ids must belong to this
session, and every named skill must currently resolve. A skill deleted
after queueing will fail when the item eventually launches rather than
silently sending without it.

If you queue a message in the gap after a turn finished but before the
client noticed, Cathedral launches it immediately instead of stranding it
in the queue.

### Steering

`Ctrl/Cmd+Enter` (or promoting a queued item) steers the running turn:

- For an **ACP agent**, the turn is cancelled at once; the agent is asked
  to stop and its final frames are drained, so the partial reply, thinking,
  and tool calls are preserved.
- For a **native provider**, the turn is cancelled at once only if no tool
  is currently running; otherwise it stops softly between steps, after the
  in-flight tool finishes.

Either way the steered-away turn settles (its partial reply is kept, with
no marker added — your steering message right after it explains why it
stopped), and your steering message launches as the next turn. There is
one pending-steer slot per session: steering again replaces the pending
message. A steer never enqueues, and with no turn running it is simply a
normal send.

### Drafts

Unsent composer text is a **browser-local draft** (per session, in
`localStorage`), not a server object. It survives reloads in the same
browser, and is cleared on successful send or session delete. Oversized
pasted-text drafts (over 512 KiB of content) are deliberately not persisted
— they stay in memory only, so a huge paste cannot fill the storage quota
and break the draft. The **queue**, by contrast, is server-side and is not
written to `localStorage`.

## `/btw` side questions

`/btw <question>` asks a short side question about the current chat
**without touching the main turn or the history**:

- It runs in parallel, including while the main turn is streaming.
- The answer streams into a one-shot overlay above the composer. Close it
  with `Esc` or the × button; **Copy** puts the answer on your clipboard if
  you want to paste it into the chat yourself. Nothing is persisted — the
  overlay is not part of the conversation, and re-running `/btw` replaces
  it wholesale.
- The side model sees the active branch plus the live partial text of a
  streaming main turn, with your question last. It is instructed to answer
  briefly and not continue the main task in your place.
- Only read-only tools may run (`read`, `grep`, `glob`), enforced again at
  dispatch: a hallucinated mutating call returns an error to the model
  instead of executing. No approval is ever requested for `/btw` tools.
- At most five provider steps per question; asking again cancels the
  previous `/btw` run.
- A bare `/btw` with no question keeps your draft and tells you to specify
  one. `/btwx` and mid-sentence mentions are ordinary text.

One constraint surprises people: `/btw` needs a **native** (non-ACP)
model. If the chat's provider is an ACP agent, `/btw` falls back to the
dedicated `btw_provider`/`btw_model` settings, then the default chat
model, then the default provider model — in that order, native pairs only.
If none is configured, `/btw` refuses with an explanation instead of
quietly answering through the wrong agent.

## `@`-references: files, folders, and other chats

Typing `@` at a word boundary (start of text, or after whitespace or an
opening bracket/quote) opens the reference picker. An `@` inside a word —
`mail@example.com` — never opens it. Targets come from the daemon's
workspace listing, so a mention is always a real path; folder targets are
derived from the file list.

| Reference | What the model receives |
| --- | --- |
| `@path/to/file` | The file's content, up to a 1 MiB cap, with an explicit truncation marker if cut. A binary file is named only, never inlined. |
| `@path/to/dir` | A bounded walk: depth 4 below the folder, at most 25 files, 64 KiB per file, 200 KiB total, 64 directories. Omitted, binary, symlink, and ignored entries are **counted in the block**, never silently dropped. |
| `@ses:<id>` | A lazy reference carrying the chat's metadata (id, title, workspace, message count, and whether a compaction summary exists). The agent reads messages or summary on demand via the `read_session` tool instead of inlining the transcript into every turn. |

Details that matter:

- **At most 32 references per turn**, deduplicated in first-mention order.
  The composer sends structured references (`kind` + `target`); the server
  never re-parses your typed text to find them, so renaming a file cannot
  turn one mention into a different file.
- References are **snapshotted on your user message** with their resolved
  content and status (`ok` / `truncated` / `missing`). Editing the file
  afterwards does not change what that turn saw, and regenerate, edit &
  resend, forks, and ACP re-syncs replay the snapshot as sent.
- A missing target resolves to a visible `status="missing"` placeholder,
  not an empty hole. The picker shows the same state forward: the daemon
  preflights candidates and marks them `ok`, `missing`, or `truncated`.
- A session reference only resolves if that chat's workspace is the
  daemon's workspace or a registered project. An inaccessible session
  reports as missing — the block never confirms that a chat with that id
  exists elsewhere.
- Your own chat is excluded from session targets; referencing yourself
  would only duplicate your own history.
- With an empty query the picker lists **Recent** first (the last five
  references used in this project, remembered in the browser), then files
  before folders, shortest paths first. Typing filters fuzzily: exact
  prefix, then substring, then subsequence.

Dragging a file from the tree (or from your OS) onto the composer attaches
it as a reference the same way as typing `@path`. Paths dropped from outside
the project are rejected unless they resolve inside the workspace or are an
unambiguous bare file name.

## Slash commands, skills, and attachments in the composer

A `/` at the start of a line opens one merged palette: skills, prompt
commands, plugin slash commands, and `/btw`. A `/` mid-sentence (a path, a
URL) never opens it.

- Picking a **skill** attaches it as a chip; the token is removed from the
  draft. The full `SKILL.md` is snapshotted onto the turn (see
  [extensibility.md](extensibility.md)).
- Picking a **prompt** or typing `/name args…` expands the template into
  the draft/send with `$1…$N` and `$@` substitution.
- A leading `/word` that matches nothing is sent as ordinary text.

Attachments: images and pasted/dropped text or files upload first, then
travel by id — including through the queue. If Cathedral knows the selected
model does not support images, image attachments block the send with a
reason; pick a vision-capable model or remove them. `Shift+Enter` inserts a
newline; `Enter` during IME composition confirms the candidate instead of
sending.

## What a turn carries: context snapshot and budget

Every user message stores a snapshot of what the turn sent with it:
attachments, skill names and bodies, and resolved `@`-references. Edit &
resend and regenerate replay that snapshot exactly, even if the skill file
or referenced file has changed since. The **Context** tab inspects the
active turn's assembled prompt and shows measured, estimated, and forecast
token counts. Before you send, the composer prices the pending turn the
same way — draft text, full skill bodies, resolved references, and uploaded
text attachments included — so a turn that would overflow is visible before
it launches, not discovered after.

Token counts are estimates (roughly four characters per token plus framing
overhead), not provider-exact metering.

### Auto-compaction, background compaction, and portable handoffs

- **Background (precomputed) compaction**: Once a native session crosses 65% of
  its auto-compact threshold (with at least `keep_recent + 2` uncompacted
  messages), Cathedral prepares a compaction summary in the background after
  the turn finishes so the next overflow compacts instantaneously. Disable with
  `CATHEDRAL_BACKGROUND_COMPACTION=0`.
- **Warm idle compaction**: Native sessions with at least 40,000 measured input
  tokens (`CATHEDRAL_IDLE_COMPACT_MIN_TOKENS`) that sit idle until shortly
  before their prompt cache expires (`CATHEDRAL_IDLE_COMPACT_TTL_SEC`, default
  `300`) are compacted automatically while the cache is still warm. Disable
  with `CATHEDRAL_IDLE_COMPACTION=0`.
- **Portable handoffs**: When transferring a session into a fresh ACP session
  (e.g. after switching providers or respawning an idle agent), Cathedral sends
  a budgeted handoff (`CATHEDRAL_CONTEXT_HANDOFF_TOKEN_CAP`, default `16000`,
  clamped `1024..64000`) prioritizing the compaction summary, the original user
  request, and the newest turns, with an explicit `read_session` pointer for
  any omitted middle turns.

Long branches are summarized instead of growing without bound:

- Trigger: at least 4 messages on the active branch and estimated tokens at
  or over the configured ratio of the limit (**80%** by default).
- Limit resolution: environment override (`CATHEDRAL_CONTEXT_LIMIT`) wins,
  then the model's own catalog window, then the fallback limit
  (**128,000** tokens by default; range 1,000–2,000,000).
- Defaults: keep the last **6** messages verbatim, reserve **1,024** tokens
  for the reply (plus a 480-token tools/system allowance in the forecast).
- Settings → Context stores these values in SQLite; the corresponding
  `CATHEDRAL_AUTOCOMPACT_*` / `CATHEDRAL_COMPACT_KEEP_MESSAGES` /
  `CATHEDRAL_COMPACTION_RESERVE` environment variables override them per
  launch. You can also compact manually from the Context tab.

Compaction covers a prefix of the active branch with a summary; the covered
messages stay in the tree (rewinding and branching still see them), they
just stop being sent verbatim.

## Checkpoints and rewind

While Git is available in the session workspace, Cathedral snapshots the
files **before each turn** and lets you roll back chat, files, or both to
any earlier turn.

### How a checkpoint works

- A `pre_turn` checkpoint is bound to the user message it preceded: the
  worktree as it was before that turn's agent started editing.
- It is stored as a hidden Git tree under
  `refs/cathedral/checkpoints/<session>/<checkpoint>`. Snapshots fill a
  throwaway index with the whole worktree (tracked and untracked,
  non-ignored files) — your real index, `HEAD`, branches, and reflog are
  never touched.
- Restoring writes the tree's files back to disk by hand and deletes files
  that exist now but not in the tree. **Ignored files are untouched** in
  both directions.
- Outside a Git work tree (including a plain folder project) there are no
  checkpoints and no rewind. Capture is a soft capability: a Git failure
  skips the checkpoint instead of failing the turn.

### Rewinding

Open rewind on a checkpointed message (not while a turn is streaming —
the daemon refuses with `409`). The dialog first shows a **preview**: every
file that would change, with `+additions −deletions` and what will happen
(`will return` for a file the checkpoint had and now is gone, `will be
deleted`, `will change`). If files already match the checkpoint, it says
so and the file side of the rewind is a no-op.

Then pick a mode:

| Mode | Chat head | Files on disk |
| --- | --- | --- |
| Chat + files | Moved | Restored |
| Chat only | Moved | Untouched |
| Files only | Untouched | Restored |

Moving the chat head to a **user** turn drops that turn itself (the head
becomes its parent); targeting an assistant reply keeps that reply as the
head. "Files only" never moves the head, so it is the safe way to undo an
edit spree without losing the conversation about it. For chat-moving
rewinds to a user turn you can also **put the prompt back into the
composer** — the original prompt text (not its attachments or skills)
returns as a draft for you to edit and resend.

Before any file restore, Cathedral takes a **safety checkpoint** of the
current files. The latest file rewind can therefore be undone from that
safety checkpoint, in files-only mode.

Regenerate and edit & resend offer the same file choice: their confirm
dialogs can restore files to the checkpoint of the turn being replayed
(for a regenerated reply, the checkpoint bound to its user parent) before
running again. Edit & resend otherwise replays the original turn's
snapshot — attachments, skills, and references as first sent.

## Branching the conversation

The message tree is the history. Editing a user message creates a sibling
next to the original; regenerating a reply creates a sibling next to the
previous reply. Siblings are **variants**: switch between them with the
`1 / N` control on the message, and only the active root-to-head path is
sent to the model. Switching to a variant lands on the last head you
visited under it if Cathedral remembers one, otherwise its newest leaf.
Error rows and live streaming drafts are progress, not variants, and never
count in `1 / N`.

Pressing `Alt+B` opens the **branch tree**: every fork point with its
sibling branches, the active root-to-head path highlighted, and long linear
runs collapsed to first + last (expandable; the active head is never
collapsed away). Clicking a branch header jumps to that branch's head.

### Fork

Fork (from a message's actions) creates a **new independent chat** whose
history is the root-to-that-message chain, cloned with fresh ids.
Attachments are copied to the fork's own storage, and a compaction summary
carries over if its covered-through message is inside the chain. Two
consequences:

- Forking does not fork the files. Both chats work in the same folder
  (a fork of a worktree-isolated chat lands back in the source workspace,
  not in the parent's worktree — see
  [workspace-and-git.md](workspace-and-git.md)).
- Nothing after the fork point comes along, and later edits in either chat
  do not affect the other chat's history.
