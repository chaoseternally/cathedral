# Workspace, files, terminals, and Git

Cathedral is a workspace you keep open next to a chat, not a chat window with
a file picker attached. This guide covers the parts of that workspace that
are not the conversation itself: the layout, the file tree and code viewer,
terminals, the Git panel, commentable diffs, and per-session Git worktrees.

For queueing, checkpoints, and conversation branches, see
[sessions-and-chat.md](sessions-and-chat.md).

## Projects and layout

Everything is scoped to a **project** — a folder on disk. Chats, the file
tree, Git status, terminals, and the pane layout all belong to the active
project. Switching projects switches all of it; switching back restores it.

The main area is a tree of split panes. Each pane holds tabs:

| Tab kind | What it shows |
| --- | --- |
| `chat` | A conversation |
| `context` | What will be sent to the model for a chat (inspector) |
| `diff` | Changed files in one scope (staged or unstaged), with comments |
| `full-diff` | Every changed file, staged and unstaged together |
| `code` | One file, read-only, with syntax highlighting |
| `terminal` | A PTY running in the project root |
| `acp-child` | A child session spawned by an ACP agent |

The layout — pane splits, open tabs, active tab, and the left sidebar's
width, open state, and selected tab — is stored per project in the database
and restored on reload and on project switch. If the stored layout is
malformed, Cathedral falls back to a single chat pane instead of failing to
start.

Two keyboard shortcuts are worth knowing:

- `Ctrl/Cmd+K` — command palette.
- `Alt+B` — the conversation branch tree for the active chat (see
  [sessions-and-chat.md](sessions-and-chat.md)).

### Left sidebar

The left sidebar has four built-in sections, plus any panels contributed by
UI plugins (see [extensibility.md](extensibility.md)):

- **Chats** — the project's conversations.
- **Files** — the project file tree.
- **Git** — index and working-tree status (below).
- **Jobs** — running subagents and cron jobs.

## Files

The file tree loads directories lazily, as you expand them. Ignored files
are shown dimmed. Practical points:

- **Filter** matches only what is already loaded. Expanding more folders
  makes more rows filterable; the filter does not walk the whole tree.
- Clicking a file opens it in a code tab. The code viewer is a viewer, not
  an editor: you cannot type in it. Editing happens through the agent's
  tools, and the viewer refreshes when the file changes on disk.
- A code tab can open aimed at a specific line — for example when you click
  a file citation in a message (`src/foo.ts:42`). Long lines are cut off in
  the viewer with a visible marker; binary files show metadata, not content.
- The **@** button on a row inserts `@<path>` into the active chat's
  composer. Dragging a file or folder onto the composer attaches it the
  same way. See [sessions-and-chat.md](sessions-and-chat.md) for how
  `@`-references are resolved and capped.
- Right-click a file for **Open** and **Copy path**; right-click empty space
  or a directory for **Expand all** / **Collapse all**.

Views update live. Cathedral watches the workspace and pushes changes over
the WebSocket: expanded tree folders reload, Git status refreshes, and open
code and diff tabs update in place. The same refresh runs when the browser
tab regains focus and on reconnect, so a file edited in your terminal does
not leave a stale view behind.

## Terminals

Open a terminal from the command palette or the layout controls. Each
terminal is a real PTY on the daemon, started in the project root; you
cannot open one without an active project. Closing the tab asks the daemon
to terminate the PTY — a refused close is reported, not hidden.

Terminals keep running across project switches within the session: switching
away and back re-opens tabs for terminals that are still alive. They do not
survive a daemon restart. Terminals are the `cathedral-terminal` built-in
plugin: disabling it in Settings → Plugins closes every running PTY and
refuses new terminals until re-enabled.

### Terminal appearance

Settings → Terminal lets you paste a Ghostty-style config
(`key = value` lines). Only appearance keys are honoured:

- `font-family` (repeatable), `font-size` (6–72)
- `cursor-style` (`block`, `bar`, `underline`), `cursor-style-blink`
- `background`, `foreground`, `cursor-color`, `cursor-text`,
  `selection-background`, `selection-foreground` (`#RRGGBB`)
- `palette = <0-15> = #RRGGBB` — indices above 15 are reported and ignored

Unknown keys produce a warning and are skipped. A malformed line (for
example an unclosed quote) is an error, and **any error discards the whole
appearance override** until the config parses cleanly again — the terminal
falls back to defaults rather than applying half a theme. The config is
capped at 64 KiB. An empty value (`key =`) resets that key.

## Git panel

The Git section (the `cathedral-git` plugin; disabling it removes the
sidebar entry, the diff surface, and — by cascade — the worktree controls
below) shows the index and the working tree separately:

- **Staged** files, with **Unstage all** and a per-file unstage.
- **Changes** (unstaged), with **Stage all** and a per-file stage.
- **Full diff (N)** — opens every change in one review tab.
- A commit box: type a message and commit. The button is enabled only when
  at least one file is staged and the message is non-empty; `Ctrl+Enter`
  commits from the message field.
- `HEAD` is shown at the bottom so you can see which commit you are on.

If a commit fails — a failing `pre-commit` hook is the usual case — the
error is shown and **your typed message is kept**. The panel never assumes
it is in a repository: with no project open, or a project that is not a Git
repo, it says so instead of showing an empty list. Renamed files show both
the new and old path.

Staging and committing act on the active project. For a session isolated in
a worktree (below), the Git panel still describes the main workspace — use
the worktree bar's merge/discard actions for that session's branch.

## Diff review and comments

Clicking a file in the Git panel opens its diff. In the full diff, each file
has a **Diff** button to open just that file, and an **Original** button to
open the file itself. Files can be collapsed and expanded; **Expand all**
appears when anything is collapsed.

Comments attach to **hunks**, not lines:

1. Click **+ comment** on a hunk header and write the comment.
2. Comments collect in a tray at the bottom of the diff. You can edit or
   delete them there.
3. Pick the destination chat, then **Send to agent**.

Sending is a freshness check first. Each comment remembers the hash of the
hunk it was written against; on send, Cathedral re-fetches the current diff
and compares. If a hunk changed since you wrote the comment, sending stops
and the tray marks it **hunk changed** — you can then send anyway with
**Send with original fragment**, which includes the hunk as it looked when
you commented and says so explicitly. Either way, the agent receives **one
message** containing every comment: file path, scope (staged/unstaged), hunk
number, the diff fragment, and your text.

Other limits worth knowing before you rely on a diff:

- Binary files are listed with their size; there is no content diff and
  nothing to comment on.
- A diff can be **truncated by a daemon limit**. The pane says so; the part
  you cannot see is not silently treated as reviewed.
- Comments are a drafting state kept only in the page's memory: they
  survive closing and reopening a diff tab in the same project, but a page
  reload loses unsent ones. Once sent, they leave the tray and live in the
  chat history as a normal user message.

## Per-session Git worktrees

A worktree gives one chat its own checkout and branch, so the agent's edits
do not touch your main workspace until you merge them.

Enable it from the **Isolate in worktree** toggle shown in a new chat. The
toggle and the worktree bar below are the `cathedral-worktree` plugin,
which requires `cathedral-git`: disabling git cascade-disables worktrees.
(That cannot orphan an existing worktree — session deletion still removes
the worktree via core code.) Two hard limits:

- The project must be a Git repository.
- It can only be enabled **before the first message** of the session. A
  chat that already has history keeps the workspace it started in — start a
  new chat to isolate it.

You pick a base branch (the current branch is listed first and preselected;
an empty selection falls back to the current branch, then `HEAD`). Cathedral
then runs the equivalent of `git worktree add -b`, creating:

- branch `cathedral/<short session id>`
- path `~/.cathedral/worktrees/<project id>/<session id>` (sanitised)

From then on the session's workspace **is** the worktree directory: file
tools, checkpoints, and `@`-references all resolve there. The main workspace
is untouched until you merge.

### Worktree bar: status, merge, discard

An isolated session shows a bar with the worktree branch name and live
counters: uncommitted ("dirty") files and commits ahead of the base branch.

**Merge** opens a dialog:

- Strategy is `merge` (keep commits) or `squash` (one commit). There is no
  rebase option.
- If the worktree has uncommitted changes, merging refuses until you either
  commit them yourself or tick **Auto-commit uncommitted changes** (which
  stages everything in the worktree and commits with your message, default
  `Cathedral: worktree changes`).
- The **main workspace must be clean** to merge. If it has uncommitted
  changes, the merge is refused with the file list — commit or stash them
  there first.
- On conflict, the merge is **aborted and the base branch restored**
  (`merge --abort`, then a hard reset to the pre-merge `HEAD`). The dialog
  lists the conflicting files. Resolve them inside the worktree, commit,
  and merge again.

Merging does not remove the worktree or the session's isolation. When the
work is safely on the base branch, **Discard** removes the worktree and its
branch; the session continues in the main workspace.

Discard without force is only offered when the worktree is clean **and**
has no commits ahead of the base. With uncommitted files or unmerged
commits, discard requires an explicit force confirmation that states the
counts — forcing deletes that work permanently.

### Forks and worktrees

Forking a chat (see [sessions-and-chat.md](sessions-and-chat.md)) does not
clone the isolation: a fork of a worktree-isolated session starts in the
**source workspace**, with no worktree of its own. If you fork to explore a
second direction, enable a worktree on the fork before its first message —
or accept that both chats then share the main checkout.
