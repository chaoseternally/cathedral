# Cathedral

Lightweight AI agent harness: a Flick/Go core (`packages/core`) with a shared
Flick contract (`packages/contract`) and a Vue 3 web UI (`packages/ui`).

## Prerequisites

Recommended — [Nix](https://nixos.org/) with flakes enabled. The dev shell in
`flake.nix` provides everything else:

- Flick, Go, Node.js 24, pnpm, `just`
- SQLite, `jq`, `curl`, `hurl`, and `bubblewrap` (Linux)

```bash
nix develop        # or: direnv allow   (.envrc is already just `use flake`)
```

Flick itself comes from the [`bondiano/flick-lang`](https://github.com/bondiano/flick-lang)
flake input, pinned in `flake.lock` — run `nix flake update flick` to move it.

Without Nix you need the same tools installed by hand: Flick, Go (the
generated module targets Go ≥ 1.23), Node.js 24 + pnpm, and `just` — plus
`FLICK_STD_PATH` / `FLICK_BACKENDS_PATH` pointing at a
[`bondiano/flick-lang`](https://github.com/bondiano/flick-lang) checkout
(the same variables the Nix shell sets; see the prompt below for why).
No desire to read install docs? Paste this prompt to your coding agent:

```text
Set up the toolchain to build and run Cathedral in this repo without Nix:
1. Detect my OS and package manager. Install anything missing with it: git,
   curl, Go ≥ 1.23, Node.js ≥ 24.18, pnpm, just, SQLite, jq, and hurl —
   plus bubblewrap on Linux.
2. Install the Flick binary with the official installer
   `curl -fsSL https://flick-lang.dev/install.sh | sh`
   (Homebrew on macOS: `brew install bondiano/tap/flick`), then clone
   https://github.com/bondiano/flick-lang (branch `main`) next to this repo
   and export `FLICK_STD_PATH=<flick checkout>/packages/std` and
   `FLICK_BACKENDS_PATH=<flick checkout>/backends` for every shell that runs
   the commands below. Don't rely on `flick install` alone: it fetches the
   released std (`std-v0.3.0`), which lacks e.g.
   `Http.ServerResponse.websocket` that Cathedral uses — Cathedral tracks
   Flick `main` std, exactly like the Nix shell does via these variables.
   `git` on PATH and github.com reachable are required for the clone.
3. If a step needs sudo/admin rights, stop and give me the exact command
   instead of improvising.
4. Verify: `flick --version && go version && node --version && pnpm --version
   && just --version && hurl --version`.
5. In the repo root run `pnpm --dir packages/ui install --frozen-lockfile
   && just build`, then `just fmt && just check`. Report the versions and
   any failure verbatim; don't edit source code to make checks pass.
```

## Building

```bash
pnpm --dir packages/ui install --frozen-lockfile
just build   # Flick core -> Go binary, then the Vue SPA
just run     # http://127.0.0.1:8787  (real providers; port overridable: just run 9000)
```

Artifacts: `packages/core/dist/flick-main` (server binary) and
`packages/ui/dist/` (static UI served by the binary).

For a first look without real providers, use the isolated sandbox instead —
temporary SQLite database, fake LLM, random port:

```bash
just sandbox
```

## Developing

| Path               | What                                                           |
| ------------------ | -------------------------------------------------------------- |
| `packages/contract`| Shared Flick contract/types used by the core and the UI        |
| `packages/core`    | Flick app compiled to Go; SQLite-backed server + agent harness |
| `packages/ui`      | Vue 3 + Vite SPA; dev server on `:5173` proxies `/api` and `/ws` to `:8787` |
| `tests/`           | Invariant tests (`tests/invariants.test.mjs`) and HTTP/WS smoke tests |

Typical loop — backend in one terminal, UI dev server in another:

```bash
just build && just run                     # backend on :8787
pnpm --dir packages/ui dev                 # UI on http://127.0.0.1:5173
```

Runtime is configured by env vars (see `justfile`): `CATHEDRAL_PORT`,
`CATHEDRAL_DB`, `CATHEDRAL_FAKE_LLM`, `CATHEDRAL_STATIC_DIR`,
`CATHEDRAL_WORKSPACE`.

Checks before pushing:

```bash
just fmt && just check   # Flick fmt/check/test + Go tests + UI typecheck/tests + invariants
just smoke               # HTTP/WS E2E against an isolated daemon
```

Flick references: generate stdlib docs with
`flick doc --std --out-dir .flick/std-docs` and look up diagnostics with
`flick explain <CODE>`.

## References used

- [Projector](https://github.com/Sdju/projector) — local ADE / agent workspace
  with a web UI, terminals, and multi-agent orchestration.
- [T3 Code](https://github.com/pingdotgg/t3code) — open-source control plane
  for controlling coding agents (Claude Code, Codex, OpenCode, ACP agents…)
  from desktop, web, and phone.
