# Contributing to Cathedral

## Toolchain setup

### With Nix (recommended)

The dev shell in `flake.nix` provides everything needed: Flick, Go, Node.js 24, pnpm, `just`, SQLite, `jq`, `curl`, `hurl`, and `bubblewrap` (on Linux).

```bash
nix develop        # or `direnv allow` (.envrc uses `use flake`)
```

Flick is tracked via the [`bondiano/flick-lang`](https://github.com/bondiano/flick-lang) flake input pinned in `flake.lock`. To bump it:

```bash
nix flake update flick
```

### Manual setup without Nix

Install the same tools manually:

- [Flick](https://flick-lang.dev)
- Go >= 1.23
- Node.js 24 + pnpm
- `just`, SQLite, `jq`, `curl`, `hurl`
- `bubblewrap` (Linux)

You also need a local checkout of [`bondiano/flick-lang`](https://github.com/bondiano/flick-lang) (`main` branch) with `FLICK_STD_PATH` and `FLICK_BACKENDS_PATH` exported, because Cathedral tracks Flick `main` std (the Nix shell sets these automatically).

<details>
<summary>Copy-paste prompt to let a coding agent set up the toolchain without Nix</summary>

```text
Set up the toolchain to build and run Cathedral in this repo without Nix:
1. Detect my OS and package manager. Install anything missing with it: git,
   curl, Go >= 1.23, Node.js >= 24.18, pnpm, just, SQLite, jq, and hurl —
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

</details>

## Repository layout

| Path | Description |
| --- | --- |
| `packages/contract` | Shared Flick contract and types used by both core and UI |
| `packages/core` | Flick backend compiled to Go; SQLite-backed server and agent harness |
| `packages/ui` | Vue 3 + Vite SPA; dev server on `:5173` proxies `/api` and `/ws` to `:8787` |
| `tests/` | Invariant tests (`tests/invariants.test.mjs`) and HTTP/WS smoke tests |

Build outputs land in `packages/core/dist/flick-main` (server binary) and `packages/ui/dist/` (static UI bundle served by the binary).

## Development loop

Run the backend in one terminal and the Vite dev server in another:

```bash
just build && just run          # backend on http://127.0.0.1:8787
pnpm --dir packages/ui dev      # UI with HMR on http://127.0.0.1:5173
```

For testing against a clean temporary database with a fake LLM provider:

```bash
just sandbox
```

### Runtime environment variables

See `justfile` for defaults. Supported variables:

- `CATHEDRAL_PORT`
- `CATHEDRAL_DB`
- `CATHEDRAL_FAKE_LLM`
- `CATHEDRAL_STATIC_DIR`
- `CATHEDRAL_WORKSPACE`

## Checks and tests

Run formatting and the full validation suite before pushing:

```bash
just fmt && just check   # Flick fmt/check/test + Go tests + UI typecheck/tests + invariants
just smoke               # HTTP/WS E2E tests against an isolated daemon
```

## Flick references

- Generate stdlib docs locally: `flick doc --std --out-dir .flick/std-docs`
- Look up compiler diagnostics: `flick explain <CODE>`
