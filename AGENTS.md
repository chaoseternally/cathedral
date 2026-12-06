# Cathedral — Agent Instructions

Architecture and roadmap live in `docs/ARCHITECTURE.md`. Respond in the same language as the user's message.

## Environment

All tools (`flick`, `go`, `node` 24, `pnpm`, `sqlite`, `bubblewrap`, `just`, `hurl`, and `FLICK_STD_PATH`) are provided by `flake.nix`:

```sh
nix develop
```

- If `flick`, `just`, `go`, or `pnpm` are not in `PATH`, run commands via `nix develop -c ...`.
- **Always stop any background daemon** (`flick-main`, `just sandbox`, `just run`) started for testing before finishing your reply (use `trap 'kill $PID 2>/dev/null || true' EXIT`).
- In disposable test git repositories, never run `git config user.email/name`; pass `GIT_AUTHOR_NAME`/`GIT_AUTHOR_EMAIL`/`GIT_COMMITTER_*` via environment variables or use helpers from `tests/smoke`.
- When working with `flick`, refer to [flick-llms-txt](https://flick-lang.dev/llms.txt).

## Project Invariants

1. **Flick core (`flick/go`)** — business logic, effects, permission policies, and contracts are written in Flick; Go is only the compilation target and a thin FFI layer (SQLite, HTTP/WS, PTY, OAuth/HTTP client, `agy acp`). Target boundary: **Flick on top, Go underneath** (never build a Go orchestrator with dozens of callbacks into Flick).
2. **Shared contract** — request, response, and WS event types live in `packages/contract` and must not be manually duplicated in `packages/ui`.
3. **No hardcoded roles** — the default user roles list is empty. Starting a session snapshots the role into SQLite.
4. **Lightweight for ThinkPad T440** — avoid heavy dependencies in `packages/ui` (no Electron, no Monaco, no heavy CSS blurs/animations); heavy operations (search, git diff, indexing) run in the Go daemon.
5. **Pure tests via Flick Layers** — the agent loop, role routing, and `PolicyLayer` must be tested deterministically via `Layer.succeed` without real network calls.

## Definition of Done (Verification Loop)

A change is complete only after passing:

1. **Layer 1 (formatting, static checks, and unit tests):**
   ```sh
   just fmt && just check
   ```
   On Flick compiler errors, use `flick check --diagnostics json` and `flick explain <code>`.

2. **Layer 2 (end-to-end smoke checks):**
   ```sh
   just smoke
   ```
   To manually exercise API/WS/UI against an isolated temp DB with the deterministic `fake` provider (zero real tokens):
   ```sh
   just sandbox
   ```

3. **Avoid unnecessary churn:**
   - **Never run headless browser / Playwright / WebKit UI checks unless explicitly requested by the user** (Playwright Chromium fails on NixOS and WebKit frequently times out). For UI changes, `just check` / `just build` is sufficient; the user performs visual checks unless asked otherwise.
   - Do not write synthetic tests "just to have tests" for minor fixes or UI tweaks unless the task calls for them.

## Common Pitfalls & Self-Review Before Finishing

Check these before reporting done:

- **Flick linter limits (design for them upfront):** ≤ 5 parameters (`FLICK-T039` — group into a record), ≤ 4 nesting levels (`FLICK-T037`), ≤ 60 lines per function (`FLICK-T036`), cyclomatic complexity ≤ 10 (`FLICK-T038`). Never assemble JSON via string interpolation and do not push JSON field parsing into Go FFI — use `Json` / `Schema` in Flick.
- **Multi-project support:** never hardcode the default `CATHEDRAL_WORKSPACE`; propagate `project_id` to all project-scoped API/URL resources (hooks, plugins, files) and resolve the active session/project workspace.
- **Contract & UI:** do not duplicate types from `packages/contract` in `packages/ui/src/types.ts`; render dropdowns/popovers via `<Teleport to="body">`; set `min-height: 0` on scrollable flex containers; never emit `null` for API arrays (and safely normalize with `?? []`).
- **Logic & security:** watch list accumulation order (`List.append acc [x]` is already in forward order — `List.reverse` will invert it); when editing an entity in the UI, preserve non-form fields (e.g. `enabled`) and reset edit state when the edited item is deleted; in `wrap` chains, concatenate lists (`List.append`) rather than overwriting; keep `bwrap`/policies fail-closed with least privilege (do not bind-mount the workspace without `fs_read`/`fs_write`).

# Notes for coding agents

This project is written in Flick, a statically typed functional language
with effects that compiles to JavaScript or Go. It is young and changes
between releases, so your training data likely gets its syntax and APIs
wrong. Look them up for the compiler this project uses instead of
borrowing them from Elm, OCaml or F#.

## Look things up

- `flick doc --std --out-dir .flick/std-docs` writes the standard library
  of this compiler as one Markdown file per module, such as `List.md`;
  search it before using a function.
- `flick explain <CODE>` explains a diagnostic, such as `FLICK-E001`.
- The [documentation](https://bondiano.github.io/flick-lang/) has the
  language tour, the handbook, the CLI reference and the standard library
  API. It follows the latest release.

## Workflow

`flick.toml` names the steps as scripts, the same for you, hooks and CI:

```sh
flick run fix    # after editing .fl files: flick fmt
flick run lint   # before you finish: flick fmt --check, flick check --warnings-as-errors
flick run test   # before accepting a change: flick test
flick run ci     # what CI runs: lint, then test
```

Fix everything they report; a warning counts as a failure. `flick check
--fix` applies the fixes that keep the program's meaning.

## Function forms

`[lint] short-functions = "require"` asks for the shortest form of each
function: `flick check` reports a longer one (`FLICK-T097`) and `flick run
fix` rewrites it.

- `.name` reads a field: `List.map .name users`; `.address.?city` reads
  through an `Option`.
- `(+)`, `(* 2)` and `(10 /)` are operators as functions: `(* 2)` is
  `fun x -> x * 2`, `(10 /)` is `fun x -> 10 / x`.
- `(_.price * 0.9)` has one parameter, `_`, used once.
- `(_2 - _1)` numbers its parameters, `fun a b -> b - a`; a parameter used
  twice is one numbered placeholder, `(_1 * _1)`.
- A `_` outside parentheses and two `_` in one pair of parentheses are
  errors: number the parameters instead.
- A short form is the function it stands for: it runs nothing until called,
  each argument runs once, in call order, and it captures and owns what the
  `fun` would. Where a shorter form would change the order of evaluation, a
  capture or ownership, the check keeps the long one.

## Conventions

- `src/A/B.fl` holds `module A.B`; tests live under `test/`.
- A function's type lists the effects it performs, `->{Host.Console} Unit`.
  When the checker reports a missing effect, add it to the signature and
  provide it where the program starts, such as `main`.
- This project targets Go (`[build] target = "go"`), with `go` granted under
  `[tools]` (`"flick/go" = ["go"]`); `go` must be on `PATH` for `flick build`,
  `flick run` and `flick test`.
- `dist/` is build output; change the sources and rebuild.
