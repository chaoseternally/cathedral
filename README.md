# Cathedral

A lightweight, local-first web workspace and harness for coding agents.

Cathedral pairs a [Flick](https://github.com/bondiano/flick-lang)/Go backend (`packages/core`) with a Vue 3 web UI (`packages/ui`) and SQLite persistence, packaged as a single local server binary.

## What it does

- **Multi-provider & ACP agents:** run OpenCode, Codex, `agy`, and other ACP-compatible agents from one interface with streaming output, tool approvals, and session checkpoints.
- **Subagents & extensibility:** spawn subagents with custom roles, and extend workflows with skills, hooks, and plugins.
- **Workspace tools in the browser:** browse files, manage Git branches and worktrees, open integrated terminals, and render interactive widgets inline.
- **Local-first by default:** everything stays in a local SQLite database, with an isolated sandbox mode if you just want to kick the tires without API keys.

## Quick start

The fastest way to get all dependencies (Flick, Go, Node.js 24, pnpm, `just`, SQLite, `hurl`, and `bubblewrap` on Linux) is with [Nix](https://nixos.org/) flakes:

```bash
nix develop        # or `direnv allow`
pnpm --dir packages/ui install --frozen-lockfile
just build
just run           # http://127.0.0.1:8787 (or `just run 9000`)
```

Want to try the UI first without configuring any real LLM providers? Run the isolated sandbox instead (temporary SQLite DB, fake LLM, random port):

```bash
just sandbox
```

Not using Nix? See the [manual setup guide](CONTRIBUTING.md#manual-setup-without-nix) (including a copy-paste prompt if you'd rather have your coding agent set up the toolchain).

## Developing

See [CONTRIBUTING.md](CONTRIBUTING.md) for the repo layout, dev server loop, environment variables, and test suite (`just fmt && just check`, `just smoke`).

## Inspiration

- [Projector](https://github.com/Sdju/projector): local agent workspace with a web UI, terminals, and multi-agent orchestration.
- [T3 Code](https://github.com/pingdotgg/t3code): open-source control plane for coding agents (Claude Code, Codex, OpenCode, ACP agents) across desktop, web, and phone.
